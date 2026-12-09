package salary

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type AccountKind string

const (
	ProviderFunds   AccountKind = "provider_funds"
	SalaryAvailable AccountKind = "salary_available"
	WalletAvailable AccountKind = "wallet_available"
	PayoutHold      AccountKind = "payout_reserved"
)

type Account struct {
	Environment Environment
	Kind        AccountKind
	OwnerID     string
	Reference   string
}

// Balance returns the posted balance in kobo. ProviderFunds uses the provider
// as OwnerID. WalletAvailable and PayoutHold use the destination or allocation
// ID as Reference.
func (s *Store) Balance(ctx context.Context, account Account) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(
		    CASE WHEN e.side = CASE WHEN a.kind = 'provider_funds' THEN 'debit' ELSE 'credit' END
		         THEN e.amount_kobo ELSE -e.amount_kobo END
		), 0)
		FROM ledger_entries AS e
		JOIN ledger_accounts AS a ON a.id = e.account_id
		WHERE a.environment = $1 AND a.kind = $2 AND a.owner_id = $3 AND a.reference = $4`,
		account.Environment, account.Kind, account.OwnerID, account.Reference).Scan(&balance)
	if err != nil {
		return 0, fmt.Errorf("read ledger balance: %w", err)
	}
	return balance, nil
}

func ensureAccount(ctx context.Context, tx pgx.Tx, account Account) (int64, error) {
	_, err := tx.Exec(ctx, `
		INSERT INTO ledger_accounts (environment, kind, owner_id, reference) VALUES ($1, $2, $3, $4)
		ON CONFLICT (environment, kind, owner_id, reference) DO NOTHING`,
		account.Environment, account.Kind, account.OwnerID, account.Reference)
	if err != nil {
		return 0, fmt.Errorf("create ledger account: %w", err)
	}
	var id int64
	err = tx.QueryRow(ctx, `
		SELECT id FROM ledger_accounts WHERE environment = $1 AND kind = $2 AND owner_id = $3 AND reference = $4`,
		account.Environment, account.Kind, account.OwnerID, account.Reference).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("read ledger account: %w", err)
	}
	return id, nil
}

func lockSalaryAccount(ctx context.Context, tx pgx.Tx, environment Environment, userID string) (int64, error) {
	id, err := ensureAccount(ctx, tx, Account{Environment: environment, Kind: SalaryAvailable, OwnerID: userID})
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, "SELECT id FROM ledger_accounts WHERE id = $1 FOR UPDATE", id); err != nil {
		return 0, fmt.Errorf("lock salary account: %w", err)
	}
	return id, nil
}

func payoutAccount(environment Environment, userID string, allocationID int64) Account {
	return Account{Environment: environment, Kind: PayoutHold, OwnerID: userID, Reference: strconv.FormatInt(allocationID, 10)}
}

func postJournal(ctx context.Context, tx pgx.Tx, receiptID int64, allocationID *int64, phase string, debitID, creditID, amountKobo int64) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO ledger_journals (receipt_id, allocation_id, phase, currency, debit_account_id, credit_account_id, amount_kobo)
		VALUES ($1, $2, $3, 'NGN', $4, $5, $6)`, receiptID, allocationID, phase, debitID, creditID, amountKobo)
	if err != nil {
		return fmt.Errorf("post %s journal: %w", phase, err)
	}
	return nil
}
