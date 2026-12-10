package config

import (
	"strings"
	"testing"
)

func TestLoadFromDefaultsAndValidatesDatabaseURL(t *testing.T) {
	values := map[string]string{"DATABASE_URL": "postgres://user:pass@localhost:5432/paysplit"}
	cfg, err := LoadFrom(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "8080" || cfg.Environment != "dev" || cfg.DatabaseURL != values["DATABASE_URL"] ||
		cfg.DojahWebhookSecret != "" || cfg.DojahEnvironment != "sandbox" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestLoadFromReadsDojahSettings(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":         "postgres://localhost/db",
		"DOJAH_WEBHOOK_SECRET": "test-only-secret",
		"DOJAH_ENVIRONMENT":    "live",
	}
	cfg, err := LoadFrom(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DojahWebhookSecret != values["DOJAH_WEBHOOK_SECRET"] || cfg.DojahEnvironment != "live" {
		t.Fatalf("Dojah config was not loaded correctly")
	}
}

func TestLoadFromListsMissingRequiredValues(t *testing.T) {
	_, err := LoadFrom(func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("error = %v, want missing DATABASE_URL", err)
	}
}

func TestLoadFromRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{"invalid port", map[string]string{"DATABASE_URL": "postgres://localhost/db", "PORT": "70000"}, "PORT"},
		{"invalid environment", map[string]string{"DATABASE_URL": "postgres://localhost/db", "ENV": "staging"}, "ENV"},
		{"invalid Dojah environment", map[string]string{"DATABASE_URL": "postgres://localhost/db", "DOJAH_ENVIRONMENT": "production"}, "DOJAH_ENVIRONMENT"},
		{"invalid database scheme", map[string]string{"DATABASE_URL": "https://localhost/db"}, "DATABASE_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFrom(func(key string) string { return tt.values[key] })
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}
