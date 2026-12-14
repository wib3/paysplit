package salary

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalidReceipt  = errors.New("invalid confirmed salary receipt")
	ErrReceiptConflict = errors.New("receipt reference already has different confirmation details")
)

type Environment string

const (
	Sandbox Environment = "sandbox"
	Live    Environment = "live"
)

type Trigger string

const (
	Automatic Trigger = "automatic"
	Manual    Trigger = "manual"
)

type Receipt struct {
	// ID is populated when the receipt is loaded from storage.
	ID          int64
	Provider    string
	Environment Environment
	Reference   string
	UserID      string
	Currency    string
	AmountKobo  int64
	ConfirmedAt time.Time
}

type DeferredReason string

const (
	NoActiveRules       DeferredReason = "no_active_rules"
	CycleAlreadyClaimed DeferredReason = "cycle_already_claimed"
)

type ReceiptResult struct {
	ReceiptID      int64
	Cycle          string
	Execution      *Execution
	DeferredReason DeferredReason
}

type Execution struct {
	Trigger Trigger
	// RemainderKobo is the unallocated part of this receipt at execution time.
	RemainderKobo int64
	Allocations   []Allocation
}

type Store struct {
	pool  *pgxpool.Pool
	lagos *time.Location
}

func NewStore(pool *pgxpool.Pool) (*Store, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	lagos, err := time.LoadLocation("Africa/Lagos")
	if err != nil {
		return nil, fmt.Errorf("load salary cycle timezone: %w", err)
	}
	return &Store{pool: pool, lagos: lagos}, nil
}

// ProcessConfirmedSalary takes an authenticated, available receipt and an
// authorized snapshot of the user's active rules. The caller verifies the
// provider result, salary classification, ownership and eligibility first.
func (s *Store) ProcessConfirmedSalary(ctx context.Context, receipt Receipt, trigger Trigger, activeRules []Rule) (ReceiptResult, error) {
	if strings.TrimSpace(receipt.Provider) == "" || strings.TrimSpace(receipt.Reference) == "" || strings.TrimSpace(receipt.UserID) == "" ||
		(receipt.Environment != Sandbox && receipt.Environment != Live) || receipt.Currency != "NGN" ||
		receipt.AmountKobo <= 0 || receipt.ConfirmedAt.IsZero() {
		return ReceiptResult{}, ErrInvalidReceipt
	}
	if trigger != Automatic && trigger != Manual {
		return ReceiptResult{}, errors.New("trigger must be automatic or manual")
	}
	receipt.ConfirmedAt = receipt.ConfirmedAt.UTC().Truncate(time.Microsecond)
	cycle := receipt.ConfirmedAt.In(s.lagos).Format("2006-01")

	var result ReceiptResult
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var err error
		result, err = processReceipt(ctx, tx, receipt, cycle, trigger, activeRules)
		return err
	})
	if err != nil {
		return ReceiptResult{}, fmt.Errorf("process confirmed salary: %w", err)
	}
	return result, nil
}

func processReceipt(ctx context.Context, tx pgx.Tx, receipt Receipt, cycle string, trigger Trigger, rules []Rule) (ReceiptResult, error) {
	salaryID, err := lockSalaryAccount(ctx, tx, receipt.Environment, receipt.UserID)
	if err != nil {
		return ReceiptResult{}, err
	}
	receiptID, inserted, err := recordReceipt(ctx, tx, receipt)
	if err != nil {
		return ReceiptResult{}, err
	}
	if inserted {
		providerID, err := ensureAccount(ctx, tx, Account{Environment: receipt.Environment, Kind: ProviderFunds, OwnerID: receipt.Provider})
		if err != nil {
			return ReceiptResult{}, err
		}
		if err := postJournal(ctx, tx, receiptID, nil, "salary_received", providerID, salaryID, receipt.AmountKobo); err != nil {
			return ReceiptResult{}, err
		}
	}

	result := ReceiptResult{ReceiptID: receiptID, Cycle: cycle}
	execution, err := loadExecution(ctx, tx, receiptID)
	if err != nil {
		return ReceiptResult{}, err
	}
	if execution != nil {
		result.Execution = execution
		return result, nil
	}
	if len(rules) == 0 {
		result.DeferredReason = NoActiveRules
		return result, nil
	}

	// A later receipt in the same cycle keeps its salary credit and stays unclaimed.
	claim, err := tx.Exec(ctx, `
		INSERT INTO split_executions (receipt_id, environment, user_id, cycle_key, trigger_kind, remainder_kobo)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (environment, user_id, cycle_key) DO NOTHING`,
		receiptID, receipt.Environment, receipt.UserID, cycle, trigger, receipt.AmountKobo)
	if err != nil {
		return ReceiptResult{}, fmt.Errorf("claim salary cycle: %w", err)
	}
	if claim.RowsAffected() == 0 {
		result.DeferredReason = CycleAlreadyClaimed
		return result, nil
	}

	allocations, remainder, err := allocate(receipt.AmountKobo, rules)
	if err != nil {
		return ReceiptResult{}, err
	}
	for position, allocation := range allocations {
		if err := saveAllocation(ctx, tx, receipt, receiptID, salaryID, position+1, allocation); err != nil {
			return ReceiptResult{}, err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE split_executions SET remainder_kobo = $2 WHERE receipt_id = $1", receiptID, remainder); err != nil {
		return ReceiptResult{}, fmt.Errorf("store split remainder: %w", err)
	}
	result.Execution, err = loadExecution(ctx, tx, receiptID)
	return result, err
}

func recordReceipt(ctx context.Context, tx pgx.Tx, receipt Receipt) (id int64, inserted bool, err error) {
	err = tx.QueryRow(ctx, `
		INSERT INTO salary_receipts (provider, environment, provider_reference, user_id, currency, amount_kobo, confirmed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (provider, environment, provider_reference) DO NOTHING
		RETURNING id`,
		receipt.Provider, receipt.Environment, receipt.Reference, receipt.UserID, receipt.Currency,
		receipt.AmountKobo, receipt.ConfirmedAt).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, fmt.Errorf("insert salary receipt: %w", err)
	}

	var stored Receipt
	err = tx.QueryRow(ctx, `
		SELECT id, user_id, currency, amount_kobo, confirmed_at
		FROM salary_receipts WHERE provider = $1 AND environment = $2 AND provider_reference = $3`,
		receipt.Provider, receipt.Environment, receipt.Reference).
		Scan(&id, &stored.UserID, &stored.Currency, &stored.AmountKobo, &stored.ConfirmedAt)
	if err != nil {
		return 0, false, fmt.Errorf("read existing salary receipt: %w", err)
	}
	if stored.UserID != receipt.UserID || stored.Currency != receipt.Currency ||
		stored.AmountKobo != receipt.AmountKobo || !stored.ConfirmedAt.Equal(receipt.ConfirmedAt) {
		return 0, false, ErrReceiptConflict
	}
	return id, false, nil
}

func saveAllocation(ctx context.Context, tx pgx.Tx, receipt Receipt, receiptID, salaryID int64, position int, a Allocation) error {
	var allocationID int64
	err := tx.QueryRow(ctx, `
		INSERT INTO split_allocations (
			receipt_id, position, rule_id, destination_kind, destination_id, priority, rule_created_at,
			fixed_kobo, basis_points, requested_kobo, available_kobo, allocated_kobo, status, skip_reason
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, ''))
		RETURNING id`,
		receiptID, position, a.Rule.ID, a.Rule.DestinationKind, a.Rule.DestinationID, a.Rule.Priority, a.Rule.CreatedAt,
		a.Rule.FixedKobo, a.Rule.BasisPoints, a.RequestedKobo, a.AvailableKobo, a.AllocatedKobo, a.Status, a.SkipReason).Scan(&allocationID)
	if err != nil {
		return fmt.Errorf("store allocation: %w", err)
	}
	if a.Status == Skipped {
		return nil
	}

	target := Account{Environment: receipt.Environment, Kind: WalletAvailable, OwnerID: receipt.UserID, Reference: a.Rule.DestinationID}
	phase := "wallet_allocation"
	if a.Status == PayoutReserved {
		target = payoutAccount(receipt.Environment, receipt.UserID, allocationID)
		phase = "payout_reserved"
	}
	targetID, err := ensureAccount(ctx, tx, target)
	if err != nil {
		return err
	}
	return postJournal(ctx, tx, receiptID, &allocationID, phase, salaryID, targetID, a.AllocatedKobo)
}

// querier is satisfied by both pgxpool.Pool and pgx.Tx.
type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadExecution(ctx context.Context, q querier, receiptID int64) (*Execution, error) {
	var execution Execution
	err := q.QueryRow(ctx, "SELECT trigger_kind, remainder_kobo FROM split_executions WHERE receipt_id = $1", receiptID).
		Scan(&execution.Trigger, &execution.RemainderKobo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read split execution: %w", err)
	}

	rows, err := q.Query(ctx, `
		SELECT id, rule_id, destination_kind, destination_id, priority, rule_created_at,
		       fixed_kobo, basis_points, requested_kobo, available_kobo, allocated_kobo, status, COALESCE(skip_reason, '')
		FROM split_allocations WHERE receipt_id = $1 ORDER BY position`, receiptID)
	if err != nil {
		return nil, fmt.Errorf("read split allocations: %w", err)
	}
	execution.Allocations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Allocation, error) {
		var a Allocation
		err := row.Scan(&a.ID, &a.Rule.ID, &a.Rule.DestinationKind, &a.Rule.DestinationID, &a.Rule.Priority, &a.Rule.CreatedAt,
			&a.Rule.FixedKobo, &a.Rule.BasisPoints, &a.RequestedKobo, &a.AvailableKobo, &a.AllocatedKobo, &a.Status, &a.SkipReason)
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("collect split allocations: %w", err)
	}
	return &execution, nil
}
