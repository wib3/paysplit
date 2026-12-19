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

func TestLoadFromReadsSandboxKYCSessionSettings(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":     "postgres://localhost/db",
		"SUPABASE_URL":     "https://example.supabase.co",
		"DOJAH_APP_ID":     "public-app-id",
		"DOJAH_PUBLIC_KEY": "public-widget-key",
		"DOJAH_WIDGET_ID":  "published-widget-id",
	}
	cfg, err := LoadFrom(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SupabaseURL != values["SUPABASE_URL"] || cfg.DojahAppID != values["DOJAH_APP_ID"] ||
		cfg.DojahPublicKey != values["DOJAH_PUBLIC_KEY"] || cfg.DojahWidgetID != values["DOJAH_WIDGET_ID"] {
		t.Fatalf("KYC session settings were not loaded")
	}
}

func TestLoadFromRequiresCompleteSandboxSessionConfiguration(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL": "postgres://localhost/db",
		"SUPABASE_URL": "https://example.supabase.co",
	}
	_, err := LoadFrom(func(key string) string { return values[key] })
	if err == nil || !strings.Contains(err.Error(), "DOJAH_WIDGET_ID") {
		t.Fatalf("error = %v, want complete KYC configuration requirement", err)
	}
}

func TestLoadFromDisablesLiveKYCSessionConfiguration(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":      "postgres://localhost/db",
		"DOJAH_ENVIRONMENT": "live",
		"SUPABASE_URL":      "https://example.supabase.co",
		"DOJAH_APP_ID":      "public-app-id",
		"DOJAH_PUBLIC_KEY":  "public-widget-key",
		"DOJAH_WIDGET_ID":   "published-widget-id",
	}
	_, err := LoadFrom(func(key string) string { return values[key] })
	if err == nil || !strings.Contains(err.Error(), "sandbox-only") {
		t.Fatalf("error = %v, want production launch disabled", err)
	}
}

func TestLoadFromRejectsNonHTTPSSupabaseURL(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":     "postgres://localhost/db",
		"SUPABASE_URL":     "http://example.supabase.co",
		"DOJAH_APP_ID":     "public-app-id",
		"DOJAH_PUBLIC_KEY": "public-widget-key",
		"DOJAH_WIDGET_ID":  "published-widget-id",
	}
	_, err := LoadFrom(func(key string) string { return values[key] })
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("error = %v, want HTTPS URL requirement", err)
	}
}

func TestPayoutConfiguration(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://localhost/db"}
	with := func(extra map[string]string) func(string) string {
		values := map[string]string{}
		for k, v := range base {
			values[k] = v
		}
		for k, v := range extra {
			values[k] = v
		}
		return func(key string) string { return values[key] }
	}

	cfg, err := LoadFrom(with(map[string]string{
		"PAYOUT_PROVIDER":          "payaza",
		"PAYAZA_PUBLIC_KEY":        "test-public-key",
		"PAYAZA_ACCOUNT_REFERENCE": "account-ref",
		"PAYAZA_TRANSACTION_PIN":   "123456",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PayoutProvider != "payaza" || cfg.PayazaEnvironment != "sandbox" {
		t.Fatalf("payout config = %+v", cfg)
	}

	cfg, err = LoadFrom(with(map[string]string{
		"PAYOUT_PROVIDER":        "flutterwave",
		"FLUTTERWAVE_SECRET_KEY": "FLWSECK_TEST-key",
	}))
	if err != nil || cfg.FlutterwaveSecretKey == "" {
		t.Fatalf("flutterwave config = %+v, %v", cfg, err)
	}

	tests := []struct {
		name   string
		values map[string]string
	}{
		{"unknown provider", map[string]string{"PAYOUT_PROVIDER": "stripe"}},
		{"flutterwave without key", map[string]string{"PAYOUT_PROVIDER": "flutterwave"}},
		{"flutterwave key without provider", map[string]string{"FLUTTERWAVE_SECRET_KEY": "k"}},
		{"squad without keys", map[string]string{"PAYOUT_PROVIDER": "squad"}},
		{"payaza without key", map[string]string{"PAYOUT_PROVIDER": "payaza", "PAYAZA_ACCOUNT_REFERENCE": "a", "PAYAZA_TRANSACTION_PIN": "123456"}},
		{"invalid pin", map[string]string{"PAYOUT_PROVIDER": "payaza", "PAYAZA_PUBLIC_KEY": "k", "PAYAZA_ACCOUNT_REFERENCE": "a", "PAYAZA_TRANSACTION_PIN": "12ab"}},
		{"payaza settings without provider", map[string]string{"PAYAZA_PUBLIC_KEY": "k"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := LoadFrom(with(tt.values)); err == nil {
				t.Fatalf("configuration %v was accepted", tt.values)
			}
		})
	}
}
