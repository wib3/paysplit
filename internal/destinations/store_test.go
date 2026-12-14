package destinations

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestValidateRule(t *testing.T) {
	valid := Rule{DestinationKind: "wallet", DestinationID: "wal_1", Priority: 1, FixedKobo: 100}
	if err := validateRule(&valid); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}
	percentage := Rule{DestinationKind: "beneficiary", DestinationID: "ben_1", Priority: 10, BasisPoints: 10_000}
	if err := validateRule(&percentage); err != nil {
		t.Fatalf("valid percentage rule rejected: %v", err)
	}
	tests := []struct {
		name string
		rule Rule
	}{
		{"unknown kind", Rule{DestinationKind: "bank", DestinationID: "x", Priority: 1, FixedKobo: 1}},
		{"missing destination", Rule{DestinationKind: "wallet", Priority: 1, FixedKobo: 1}},
		{"priority too low", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 0, FixedKobo: 1}},
		{"priority too high", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 11, FixedKobo: 1}},
		{"neither amount", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 1}},
		{"both amounts", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 1, FixedKobo: 1, BasisPoints: 1}},
		{"negative fixed", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 1, FixedKobo: -1}},
		{"basis points too high", Rule{DestinationKind: "wallet", DestinationID: "x", Priority: 1, BasisPoints: 10_001}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateRule(&tt.rule); err == nil {
				t.Fatalf("rule %+v was accepted", tt.rule)
			}
		})
	}
}

func TestValidateNameAndDigits(t *testing.T) {
	if err := validateName(strings.Repeat("a", 120)); err != nil {
		t.Fatalf("120-character name rejected: %v", err)
	}
	for _, name := range []string{"", strings.Repeat("a", 121), "   "} {
		if err := validateName(name); err == nil {
			t.Fatalf("name %q was accepted", name)
		}
	}
	if !isDigits("0123456789", 10) {
		t.Fatal("valid account number rejected")
	}
	for _, value := range []string{"012345678", "01234567890", "01234a6789", ""} {
		if isDigits(value, 10) {
			t.Fatalf("account number %q was accepted", value)
		}
	}
}

func TestInt8Pointer(t *testing.T) {
	if got := int8Pointer(pgtype.Int8{}); got != nil {
		t.Fatalf("invalid value produced %v", *got)
	}
	value := int8Pointer(pgtype.Int8{Int64: 42, Valid: true})
	if value == nil || *value != 42 {
		t.Fatalf("valid value produced %v", value)
	}
}

func TestNewID(t *testing.T) {
	seen := make(map[string]bool)
	for range 100 {
		id, err := NewID("wal_")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(id, "wal_") || len(id) != len("wal_")+32 {
			t.Fatalf("unexpected ID %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ID %q", id)
		}
		seen[id] = true
	}
}
