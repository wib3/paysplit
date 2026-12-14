// Package payout records one immutable payout instruction per beneficiary
// allocation and reconciles the provider outcome with the ledger reservation.
package payout

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound       = errors.New("payout attempt not found")
	ErrNotEligible    = errors.New("allocation is not an open beneficiary reservation")
	ErrProvider       = errors.New("payout provider unavailable")
	ErrInvalidAttempt = errors.New("invalid payout attempt")
)

type Status string

const (
	StatusCreated  Status = "created"
	StatusPending  Status = "pending"
	StatusSettled  Status = "settled"
	StatusFailed   Status = "failed"
	StatusReversed Status = "reversed"
	StatusUnknown  Status = "unknown"
)

func (s Status) Final() bool {
	return s == StatusSettled || s == StatusFailed || s == StatusReversed
}

// Attempt is the persisted instruction. Recipient and amount fields are copied
// from the allocation snapshot and never change after creation.
type Attempt struct {
	ID                    int64
	AllocationID          int64
	Environment           string
	Provider              string
	Reference             string
	RecipientName         string
	BankCode              string
	AccountNumber         string
	AccountName           string
	AmountKobo            int64
	Currency              string
	Status                Status
	ProviderStatus        string
	ProviderTransactionID string
	Attempts              int
	LastError             string
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// TransferRequest is what an adapter sends to a provider.
type TransferRequest struct {
	Reference     string
	AmountKobo    int64
	BankCode      string
	AccountNumber string
	AccountName   string
	Remark        string
}

// TransferResult is the normalized provider outcome. Final reports whether the
// outcome is authoritative; Pending/unknown outcomes must keep the reservation.
type TransferResult struct {
	Final                 bool
	Success               bool
	Reversed              bool
	ProviderTransactionID string
	Description           string
}

// TransferClient is the provider port. Lookup must query by the original
// reference; it must never create a new transfer.
type TransferClient interface {
	Submit(context.Context, TransferRequest) (TransferResult, error)
	Lookup(context.Context, string) (TransferResult, error)
}
