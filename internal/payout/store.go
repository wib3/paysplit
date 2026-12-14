package payout

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const attemptColumns = `
	id, allocation_id, environment, provider, provider_reference,
	recipient_name, recipient_bank_code, recipient_account_number, recipient_account_name,
	amount_kobo, currency, status, provider_status, provider_transaction_id,
	attempts, last_error, created_at, updated_at`

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) Get(ctx context.Context, allocationID int64) (*Attempt, error) {
	return scanAttempt(s.pool.QueryRow(ctx,
		"SELECT "+attemptColumns+" FROM payout_attempts WHERE allocation_id = $1", allocationID))
}

// Ensure returns the single instruction for an allocation, creating it from the
// immutable allocation and Beneficiary snapshot when absent.
func (s *Store) Ensure(ctx context.Context, allocationID int64, environment, provider, reference string) (*Attempt, bool, error) {
	attempt, err := s.Get(ctx, allocationID)
	if err == nil {
		return attempt, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}

	var snapshot Attempt
	var receiptEnvironment string
	err = s.pool.QueryRow(ctx, `
		SELECT r.environment, a.allocated_kobo,
		       b.name, b.bank_code, b.account_number, b.account_name
		FROM split_allocations AS a
		JOIN salary_receipts AS r ON r.id = a.receipt_id
		JOIN beneficiaries AS b ON b.id = a.destination_id AND b.user_id = r.user_id
		WHERE a.id = $1 AND a.destination_kind = 'beneficiary'
		  AND a.allocated_kobo > 0 AND a.status = 'payout_reserved'`,
		allocationID).
		Scan(&receiptEnvironment, &snapshot.AmountKobo,
			&snapshot.RecipientName, &snapshot.BankCode, &snapshot.AccountNumber, &snapshot.AccountName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, ErrNotEligible
	}
	if err != nil {
		return nil, false, fmt.Errorf("read payout reservation: %w", err)
	}
	if receiptEnvironment != environment {
		return nil, false, ErrNotEligible
	}
	snapshot.AllocationID = allocationID
	snapshot.Environment = environment
	snapshot.Provider = provider
	snapshot.Reference = reference
	snapshot.Currency = "NGN"
	snapshot.Status = StatusCreated
	if snapshot.RecipientName == "" || snapshot.BankCode == "" || snapshot.AccountNumber == "" || snapshot.AccountName == "" || snapshot.AmountKobo <= 0 {
		return nil, false, ErrNotEligible
	}

	created, err := scanAttempt(s.pool.QueryRow(ctx, `
		INSERT INTO payout_attempts (
			allocation_id, environment, provider, provider_reference,
			recipient_name, recipient_bank_code, recipient_account_number, recipient_account_name,
			amount_kobo, currency, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'NGN', 'created')
		ON CONFLICT (allocation_id) DO NOTHING
		RETURNING `+attemptColumns,
		snapshot.AllocationID, snapshot.Environment, snapshot.Provider, snapshot.Reference,
		snapshot.RecipientName, snapshot.BankCode, snapshot.AccountNumber, snapshot.AccountName,
		snapshot.AmountKobo))
	if errors.Is(err, pgx.ErrNoRows) {
		attempt, getErr := s.Get(ctx, allocationID)
		return attempt, false, getErr
	}
	if err != nil {
		return nil, false, fmt.Errorf("store payout attempt: %w", err)
	}
	return created, true, nil
}

func (s *Store) Update(ctx context.Context, attempt *Attempt) error {
	if attempt == nil || attempt.ID == 0 {
		return ErrInvalidAttempt
	}
	err := s.pool.QueryRow(ctx, `
		UPDATE payout_attempts
		SET status = $2, provider_status = $3, provider_transaction_id = $4,
		    attempts = $5, last_error = $6, updated_at = now()
		WHERE id = $1
		RETURNING updated_at`,
		attempt.ID, attempt.Status, attempt.ProviderStatus, attempt.ProviderTransactionID,
		attempt.Attempts, attempt.LastError).Scan(&attempt.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update payout attempt: %w", err)
	}
	return nil
}

func scanAttempt(row pgx.Row) (*Attempt, error) {
	var attempt Attempt
	err := row.Scan(&attempt.ID, &attempt.AllocationID, &attempt.Environment, &attempt.Provider,
		&attempt.Reference, &attempt.RecipientName, &attempt.BankCode, &attempt.AccountNumber,
		&attempt.AccountName, &attempt.AmountKobo, &attempt.Currency, &attempt.Status,
		&attempt.ProviderStatus, &attempt.ProviderTransactionID, &attempt.Attempts,
		&attempt.LastError, &attempt.CreatedAt, &attempt.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read payout attempt: %w", err)
	}
	return &attempt, nil
}
