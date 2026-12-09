package salary

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var (
	ErrPayoutNotFound  = errors.New("payout reservation not found")
	ErrPayoutFinalized = errors.New("payout already has a different final outcome")
)

type PayoutOutcome string

const (
	Paid                 PayoutOutcome = "paid"
	FailedFundsAvailable PayoutOutcome = "failed_funds_available"
)

// ResolvePayout records a reconciled zero-fee final outcome for a reservation.
// Paid includes the confirmed provider debit. FailedFundsAvailable requires a
// final failure with the principal confirmed available for release.
func (s *Store) ResolvePayout(ctx context.Context, allocationID int64, outcome PayoutOutcome) (AllocationStatus, error) {
	var final AllocationStatus
	switch outcome {
	case Paid:
		final = PayoutSettled
	case FailedFundsAvailable:
		final = PayoutReleased
	default:
		return "", errors.New("a confirmed final payout outcome is required")
	}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var receipt Receipt
		var receiptID int64
		err := tx.QueryRow(ctx, `
			SELECT r.id, r.environment, r.user_id, r.provider
			FROM split_allocations AS a JOIN salary_receipts AS r ON r.id = a.receipt_id
			WHERE a.id = $1 AND a.destination_kind = 'beneficiary' AND a.allocated_kobo > 0`, allocationID).
			Scan(&receiptID, &receipt.Environment, &receipt.UserID, &receipt.Provider)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPayoutNotFound
		}
		if err != nil {
			return fmt.Errorf("find payout reservation: %w", err)
		}
		salaryID, err := lockSalaryAccount(ctx, tx, receipt.Environment, receipt.UserID)
		if err != nil {
			return err
		}

		var current AllocationStatus
		var amount int64
		err = tx.QueryRow(ctx, "SELECT status, allocated_kobo FROM split_allocations WHERE id = $1 FOR UPDATE", allocationID).
			Scan(&current, &amount)
		if err != nil {
			return fmt.Errorf("lock payout reservation: %w", err)
		}
		if current == final {
			return nil
		}
		if current != PayoutReserved {
			return ErrPayoutFinalized
		}
		holdID, err := ensureAccount(ctx, tx, payoutAccount(receipt.Environment, receipt.UserID, allocationID))
		if err != nil {
			return err
		}
		creditID := salaryID
		if outcome == Paid {
			creditID, err = ensureAccount(ctx, tx, Account{Environment: receipt.Environment, Kind: ProviderFunds, OwnerID: receipt.Provider})
			if err != nil {
				return err
			}
		}
		if err := postJournal(ctx, tx, receiptID, &allocationID, string(final), holdID, creditID, amount); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE split_allocations SET status = $2 WHERE id = $1", allocationID, final); err != nil {
			return fmt.Errorf("store payout outcome: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("resolve payout: %w", err)
	}
	return final, nil
}
