package salary

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"
)

const fullBasisPoints = 10_000

var ErrInvalidRule = errors.New("invalid split rule")

type DestinationKind string

const (
	Wallet      DestinationKind = "wallet"
	Beneficiary DestinationKind = "beneficiary"
)

// Rule is the snapshot of an active rule and its destination supplied for a run.
// DestinationID identifies the authorized Wallet or Beneficiary version.
type Rule struct {
	ID              string
	DestinationKind DestinationKind
	DestinationID   string
	Priority        int
	CreatedAt       time.Time
	FixedKobo       int64
	BasisPoints     int64
}

type AllocationStatus string

const (
	Skipped        AllocationStatus = "skipped"
	WalletPosted   AllocationStatus = "wallet_posted"
	PayoutReserved AllocationStatus = "payout_reserved"
	PayoutSettled  AllocationStatus = "payout_settled"
	PayoutReleased AllocationStatus = "payout_released"
)

type SkipReason string

const (
	RoundedToZero     SkipReason = "rounded_to_zero"
	InsufficientFunds SkipReason = "insufficient_funds"
)

type Allocation struct {
	ID            int64
	Rule          Rule
	RequestedKobo int64
	AvailableKobo int64
	AllocatedKobo int64
	Status        AllocationStatus
	SkipReason    SkipReason
}

func allocate(salaryKobo int64, activeRules []Rule) ([]Allocation, int64, error) {
	if err := validateRules(activeRules); err != nil {
		return nil, 0, err
	}
	rules := slices.Clone(activeRules)
	slices.SortFunc(rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})

	remaining := salaryKobo
	allocations := make([]Allocation, 0, len(rules))
	for _, rule := range rules {
		requested := rule.FixedKobo
		if rule.BasisPoints > 0 {
			// Divide first to keep intermediate products within int64.
			requested = (salaryKobo/fullBasisPoints)*rule.BasisPoints +
				(salaryKobo%fullBasisPoints)*rule.BasisPoints/fullBasisPoints
		}
		allocation := Allocation{Rule: rule, RequestedKobo: requested, AvailableKobo: remaining}
		switch {
		case requested == 0:
			allocation.Status, allocation.SkipReason = Skipped, RoundedToZero
		case requested > remaining:
			allocation.Status, allocation.SkipReason = Skipped, InsufficientFunds
		default:
			allocation.AllocatedKobo = requested
			allocation.Status = WalletPosted
			if rule.DestinationKind == Beneficiary {
				allocation.Status = PayoutReserved
			}
			remaining -= requested
		}
		allocations = append(allocations, allocation)
	}
	return allocations, remaining, nil
}

func validateRules(rules []Rule) error {
	type destination struct {
		kind DestinationKind
		id   string
	}
	ids := make(map[string]bool, len(rules))
	destinations := make(map[destination]bool, len(rules))
	var totalBasisPoints int64
	for _, rule := range rules {
		if rule.ID == "" || rule.DestinationID == "" || rule.CreatedAt.IsZero() || rule.Priority < 1 || rule.Priority > 10 {
			return fmt.Errorf("%w: rule ID, destination, creation time and priority 1–10 are required", ErrInvalidRule)
		}
		if rule.DestinationKind != Wallet && rule.DestinationKind != Beneficiary {
			return fmt.Errorf("%w: unsupported destination kind", ErrInvalidRule)
		}
		if rule.FixedKobo < 0 || rule.BasisPoints < 0 || rule.BasisPoints > fullBasisPoints ||
			(rule.FixedKobo == 0) == (rule.BasisPoints == 0) {
			return fmt.Errorf("%w: use either a positive fixed amount or 1–10,000 basis points", ErrInvalidRule)
		}
		target := destination{kind: rule.DestinationKind, id: rule.DestinationID}
		if ids[rule.ID] || destinations[target] {
			return fmt.Errorf("%w: rule IDs and destinations must be unique", ErrInvalidRule)
		}
		ids[rule.ID], destinations[target] = true, true
		totalBasisPoints += rule.BasisPoints
		if totalBasisPoints > fullBasisPoints {
			return fmt.Errorf("%w: active percentage rules exceed 100%%", ErrInvalidRule)
		}
	}
	return nil
}
