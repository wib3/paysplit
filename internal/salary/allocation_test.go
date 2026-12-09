package salary

import (
	"math"
	"testing"
	"time"
)

func TestAllocatePriorityAndRounding(t *testing.T) {
	created := time.Date(2026, time.December, 9, 10, 0, 0, 0, time.UTC)
	rules := []Rule{
		{ID: "one-kobo", DestinationKind: Beneficiary, DestinationID: "recipient", Priority: 3, CreatedAt: created, FixedKobo: 1},
		{ID: "percentage", DestinationKind: Wallet, DestinationID: "savings", Priority: 1, CreatedAt: created.Add(time.Second), BasisPoints: 5_000},
		{ID: "b-large", DestinationKind: Wallet, DestinationID: "large", Priority: 1, CreatedAt: created, FixedKobo: 100},
		{ID: "tiny", DestinationKind: Wallet, DestinationID: "tiny", Priority: 2, CreatedAt: created, BasisPoints: 1},
		{ID: "a-fixed", DestinationKind: Wallet, DestinationID: "fixed", Priority: 1, CreatedAt: created, FixedKobo: 20},
	}
	got, remaining, err := allocate(105, rules)
	if err != nil {
		t.Fatal(err)
	}
	if remaining != 32 || rules[0].ID != "one-kobo" {
		t.Fatalf("remaining = %d, first input rule = %s", remaining, rules[0].ID)
	}
	want := []struct {
		id                   string
		requested, available int64
		allocated            int64
		status               AllocationStatus
		skip                 SkipReason
	}{
		{"a-fixed", 20, 105, 20, WalletPosted, ""},
		{"b-large", 100, 85, 0, Skipped, InsufficientFunds},
		{"percentage", 52, 85, 52, WalletPosted, ""},
		{"tiny", 0, 33, 0, Skipped, RoundedToZero},
		{"one-kobo", 1, 33, 1, PayoutReserved, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("allocations = %d, want %d", len(got), len(want))
	}
	for i, a := range got {
		w := want[i]
		if a.Rule.ID != w.id || a.RequestedKobo != w.requested || a.AvailableKobo != w.available ||
			a.AllocatedKobo != w.allocated || a.Status != w.status || a.SkipReason != w.skip {
			t.Errorf("allocation %d = %+v, want %+v", i, a, w)
		}
	}
}

func TestAllocateMaxInt64AtFullPercentage(t *testing.T) {
	rules := []Rule{{ID: "full", DestinationKind: Wallet, DestinationID: "savings", Priority: 1, CreatedAt: time.Now(), BasisPoints: 10_000}}
	got, remaining, err := allocate(math.MaxInt64, rules)
	if err != nil || len(got) != 1 || got[0].AllocatedKobo != math.MaxInt64 || remaining != 0 {
		t.Fatalf("allocations = %+v, remaining = %d, error = %v", got, remaining, err)
	}
}
