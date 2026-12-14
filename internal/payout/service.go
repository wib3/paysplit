package payout

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/wib3/paysplit/internal/salary"
)

// Service submits and reconciles provider transfers against the ledger
// reservation for a beneficiary allocation.
type Service struct {
	store           *Store
	salary          *salary.Store
	client          TransferClient
	provider        string
	environment     string
	referencePrefix string
}

func NewService(store *Store, salaryStore *salary.Store, client TransferClient, provider, environment, referencePrefix string) *Service {
	return &Service{
		store: store, salary: salaryStore, client: client,
		provider: provider, environment: environment, referencePrefix: referencePrefix,
	}
}

func (s *Service) Get(ctx context.Context, allocationID int64) (*Attempt, error) {
	return s.store.Get(ctx, allocationID)
}

// Submit records the instruction before calling the provider. A repeat call for
// a pending or unknown attempt re-queries instead of submitting again, because
// a captured reference must never create a second payment.
func (s *Service) Submit(ctx context.Context, allocationID int64) (*Attempt, error) {
	if s.client == nil {
		return nil, ErrProvider
	}
	reference, err := s.newReference(allocationID)
	if err != nil {
		return nil, fmt.Errorf("generate payout reference")
	}
	attempt, _, err := s.store.Ensure(ctx, allocationID, s.environment, s.provider, reference)
	if err != nil {
		return nil, err
	}
	switch {
	case attempt.Status.Final():
		return attempt, nil
	case attempt.Status == StatusPending || attempt.Status == StatusUnknown:
		return s.reconcileAttempt(ctx, attempt)
	}

	result, err := s.client.Submit(ctx, requestFor(attempt))
	if err != nil {
		attempt.Status = StatusUnknown
		attempt.LastError = "provider unavailable"
		_ = s.store.Update(ctx, attempt)
		return attempt, nil
	}
	return s.apply(ctx, attempt, result)
}

// Reconcile asks the provider for the authoritative status of the stored
// reference. It never creates a transfer.
func (s *Service) Reconcile(ctx context.Context, allocationID int64) (*Attempt, error) {
	attempt, err := s.store.Get(ctx, allocationID)
	if err != nil {
		return nil, err
	}
	if attempt.Status.Final() {
		return attempt, nil
	}
	return s.reconcileAttempt(ctx, attempt)
}

func (s *Service) reconcileAttempt(ctx context.Context, attempt *Attempt) (*Attempt, error) {
	if s.client == nil {
		return nil, ErrProvider
	}
	result, err := s.client.Lookup(ctx, attempt.Reference)
	if err != nil {
		attempt.Status = StatusUnknown
		attempt.LastError = "provider unavailable"
		_ = s.store.Update(ctx, attempt)
		return attempt, nil
	}
	return s.apply(ctx, attempt, result)
}

func (s *Service) apply(ctx context.Context, attempt *Attempt, result TransferResult) (*Attempt, error) {
	attempt.Attempts++
	attempt.ProviderStatus = truncate(result.Description, 200)
	if result.ProviderTransactionID != "" {
		attempt.ProviderTransactionID = truncate(result.ProviderTransactionID, 200)
	}

	switch {
	case result.Final && result.Success:
		attempt.Status = StatusSettled
		s.resolve(ctx, attempt, salary.Paid)
	case result.Reversed:
		attempt.Status = StatusReversed
		s.resolve(ctx, attempt, salary.FailedFundsAvailable)
	case result.Final && !result.Success:
		attempt.Status = StatusFailed
		s.resolve(ctx, attempt, salary.FailedFundsAvailable)
	default:
		attempt.Status = StatusPending
	}
	if err := s.store.Update(ctx, attempt); err != nil {
		return attempt, err
	}
	return attempt, nil
}

// resolve posts the ledger outcome. A reservation that an operator already
// finalized is not an error: the provider result is still recorded.
func (s *Service) resolve(ctx context.Context, attempt *Attempt, outcome salary.PayoutOutcome) {
	if _, err := s.salary.ResolvePayout(ctx, attempt.AllocationID, outcome); err != nil {
		if errors.Is(err, salary.ErrPayoutFinalized) {
			return
		}
		attempt.Status = StatusUnknown
		attempt.LastError = "ledger settlement failed"
	}
}

func (s *Service) newReference(allocationID int64) (string, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%sps%d_%s", s.referencePrefix, allocationID, hex.EncodeToString(raw[:])), nil
}

func requestFor(attempt *Attempt) TransferRequest {
	return TransferRequest{
		Reference:     attempt.Reference,
		AmountKobo:    attempt.AmountKobo,
		BankCode:      attempt.BankCode,
		AccountNumber: attempt.AccountNumber,
		AccountName:   attempt.AccountName,
		Remark:        "PaySplit " + attempt.Reference,
	}
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
