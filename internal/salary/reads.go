package salary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrExecutionNotFound = errors.New("split execution not found")

// ExecutionRecord is a split execution with the salary receipt it consumed.
type ExecutionRecord struct {
	ReceiptID     int64
	Cycle         string
	Trigger       Trigger
	RemainderKobo int64
	SalaryKobo    int64
	ConfirmedAt   time.Time
	CreatedAt     time.Time
	Allocations   []Allocation
}

type WalletBalance struct {
	WalletID    string
	BalanceKobo int64
}

type Balances struct {
	SalaryAvailableKobo int64
	PayoutReservedKobo  int64
	Wallets             []WalletBalance
}

type Transaction struct {
	JournalID  int64
	Phase      string
	AmountKobo int64
	Currency   string
	PostedAt   time.Time
}

// UnclaimedReceipt returns the oldest confirmed receipt that has no split
// execution yet, for a manual Run Now. The caller must hold the user's
// eligibility checks.
func (s *Store) UnclaimedReceipt(ctx context.Context, environment Environment, userID string) (*Receipt, bool, error) {
	var receipt Receipt
	var id int64
	err := s.pool.QueryRow(ctx, `
		SELECT r.id, r.provider, r.environment, r.provider_reference, r.user_id,
		       r.currency, r.amount_kobo, r.confirmed_at
		FROM salary_receipts AS r
		LEFT JOIN split_executions AS e ON e.receipt_id = r.id
		WHERE r.user_id = $1 AND r.environment = $2 AND e.receipt_id IS NULL
		ORDER BY r.confirmed_at, r.id
		LIMIT 1`, userID, environment).
		Scan(&id, &receipt.Provider, &receipt.Environment, &receipt.Reference, &receipt.UserID,
			&receipt.Currency, &receipt.AmountKobo, &receipt.ConfirmedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read unclaimed salary receipt: %w", err)
	}
	receipt.ID = id
	return &receipt, true, nil
}

// ExecutionForReference returns an existing execution for a provider receipt,
// so a replayed pay-in does not create a conflicting receipt.
func (s *Store) ExecutionForReference(ctx context.Context, environment Environment, provider, reference string) (*ExecutionRecord, bool, error) {
	var receiptID int64
	err := s.pool.QueryRow(ctx, `
		SELECT e.receipt_id
		FROM split_executions AS e
		JOIN salary_receipts AS r ON r.id = e.receipt_id
		WHERE r.environment = $1 AND r.provider = $2 AND r.provider_reference = $3`,
		environment, provider, reference).Scan(&receiptID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read execution for reference: %w", err)
	}
	record, err := s.GetExecutionByReceipt(ctx, receiptID)
	if err != nil {
		return nil, false, err
	}
	return record, true, nil
}

// ReceiptByReference reports whether a provider receipt was already recorded,
// even if no execution has consumed it yet.
func (s *Store) ReceiptByReference(ctx context.Context, environment Environment, provider, reference string) (*Receipt, bool, error) {
	var receipt Receipt
	err := s.pool.QueryRow(ctx, `
		SELECT id, provider, environment, provider_reference, user_id, currency, amount_kobo, confirmed_at
		FROM salary_receipts
		WHERE environment = $1 AND provider = $2 AND provider_reference = $3`,
		environment, provider, reference).
		Scan(&receipt.ID, &receipt.Provider, &receipt.Environment, &receipt.Reference,
			&receipt.UserID, &receipt.Currency, &receipt.AmountKobo, &receipt.ConfirmedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read salary receipt: %w", err)
	}
	return &receipt, true, nil
}

// GetExecutionByReceipt loads one execution without user scoping. Callers that
// serve a customer must use GetExecution.
func (s *Store) GetExecutionByReceipt(ctx context.Context, receiptID int64) (*ExecutionRecord, error) {
	return s.getExecution(ctx, "", receiptID)
}

func (s *Store) GetExecution(ctx context.Context, userID string, receiptID int64) (*ExecutionRecord, error) {
	return s.getExecution(ctx, userID, receiptID)
}

func (s *Store) getExecution(ctx context.Context, userID string, receiptID int64) (*ExecutionRecord, error) {
	query := `
		SELECT e.receipt_id, e.cycle_key, e.trigger_kind, e.remainder_kobo, e.created_at,
		       r.amount_kobo, r.confirmed_at
		FROM split_executions AS e
		JOIN salary_receipts AS r ON r.id = e.receipt_id
		WHERE e.receipt_id = $1`
	args := []any{receiptID}
	if userID != "" {
		query += " AND e.user_id = $2"
		args = append(args, userID)
	}
	var record ExecutionRecord
	err := s.pool.QueryRow(ctx, query, args...).
		Scan(&record.ReceiptID, &record.Cycle, &record.Trigger, &record.RemainderKobo,
			&record.CreatedAt, &record.SalaryKobo, &record.ConfirmedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrExecutionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read split execution: %w", err)
	}
	execution, err := loadExecution(ctx, s.pool, receiptID)
	if err != nil {
		return nil, err
	}
	record.Allocations = execution.Allocations
	return &record, nil
}

func (s *Store) ListExecutions(ctx context.Context, userID string, limit int) ([]ExecutionRecord, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT e.receipt_id, e.cycle_key, e.trigger_kind, e.remainder_kobo, e.created_at,
		       r.amount_kobo, r.confirmed_at
		FROM split_executions AS e
		JOIN salary_receipts AS r ON r.id = e.receipt_id
		WHERE e.user_id = $1
		ORDER BY e.created_at DESC, e.receipt_id DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list split executions: %w", err)
	}
	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ExecutionRecord, error) {
		var record ExecutionRecord
		err := row.Scan(&record.ReceiptID, &record.Cycle, &record.Trigger, &record.RemainderKobo,
			&record.CreatedAt, &record.SalaryKobo, &record.ConfirmedAt)
		return record, err
	})
	if err != nil {
		return nil, fmt.Errorf("collect split executions: %w", err)
	}
	for i := range records {
		execution, err := loadExecution(ctx, s.pool, records[i].ReceiptID)
		if err != nil {
			return nil, err
		}
		records[i].Allocations = execution.Allocations
	}
	return records, nil
}

// Balances reads every customer liability for a user from posted ledger lines.
func (s *Store) Balances(ctx context.Context, environment Environment, userID string) (Balances, error) {
	var balances Balances
	var err error
	balances.SalaryAvailableKobo, err = s.Balance(ctx, Account{
		Environment: environment, Kind: SalaryAvailable, OwnerID: userID,
	})
	if err != nil {
		return Balances{}, err
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(CASE WHEN e.side = 'credit' THEN e.amount_kobo ELSE -e.amount_kobo END), 0)
		FROM ledger_entries AS e
		JOIN ledger_accounts AS a ON a.id = e.account_id
		WHERE a.environment = $1 AND a.kind = 'payout_reserved' AND a.owner_id = $2`,
		environment, userID).Scan(&balances.PayoutReservedKobo); err != nil {
		return Balances{}, fmt.Errorf("read reserved payouts: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT a.reference,
		       COALESCE(SUM(CASE WHEN e.side = 'credit' THEN e.amount_kobo ELSE -e.amount_kobo END), 0)
		FROM ledger_accounts AS a
		JOIN ledger_entries AS e ON e.account_id = a.id
		WHERE a.environment = $1 AND a.kind = 'wallet_available' AND a.owner_id = $2
		GROUP BY a.reference
		ORDER BY a.reference`, environment, userID)
	if err != nil {
		return Balances{}, fmt.Errorf("read Wallet balances: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item WalletBalance
		if err := rows.Scan(&item.WalletID, &item.BalanceKobo); err != nil {
			return Balances{}, fmt.Errorf("read Wallet balance: %w", err)
		}
		balances.Wallets = append(balances.Wallets, item)
	}
	if err := rows.Err(); err != nil {
		return Balances{}, fmt.Errorf("read Wallet balances: %w", err)
	}
	return balances, nil
}

// RecentTransactions lists posted journals that touch a customer account.
func (s *Store) RecentTransactions(ctx context.Context, environment Environment, userID string, limit int) ([]Transaction, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT j.id, j.phase, j.amount_kobo, j.currency, j.posted_at
		FROM ledger_journals AS j
		WHERE j.debit_account_id IN (
		        SELECT id FROM ledger_accounts WHERE environment = $1 AND owner_id = $2
		      )
		   OR j.credit_account_id IN (
		        SELECT id FROM ledger_accounts WHERE environment = $1 AND owner_id = $2
		      )
		ORDER BY j.posted_at DESC, j.id DESC
		LIMIT $3`, environment, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list transactions: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Transaction, error) {
		var t Transaction
		err := row.Scan(&t.JournalID, &t.Phase, &t.AmountKobo, &t.Currency, &t.PostedAt)
		return t, err
	})
}
