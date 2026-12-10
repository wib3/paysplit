package config

import (
	"strings"
	"testing"
)

func TestSquadCheckConfig(t *testing.T) {
	for _, tt := range []struct {
		name     string
		env      string
		operator string
		wantErr  bool
	}{
		{"configured in test", "test", strings.Repeat("a", 32), false},
		{"partial settings", "test", "", true},
		{"too short", "test", "short-token", true},
		{"production", "prod", strings.Repeat("a", 32), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			settings := map[string]string{
				"ENV": tt.env, "DATABASE_URL": "postgres://localhost/paysplit_test",
				"SQUAD_TEST_SECRET_KEY":    "provider-example",
				"SQUAD_TEST_CUSTOMER_ID":   "testcustomer",
				"SQUAD_PAY_IN_CHECK_TOKEN": tt.operator,
			}
			cfg, err := LoadFrom(func(key string) string { return settings[key] })
			if (err != nil) != tt.wantErr {
				t.Fatalf("unexpected config outcome: %v", err)
			}
			if !tt.wantErr && cfg.SquadTestCustomerID != "testcustomer" {
				t.Fatal("expected configured test customer binding")
			}
		})
	}
}
