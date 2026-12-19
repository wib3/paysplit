package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
)

// Config holds runtime settings. Startup logs select only non-secret fields.
type Config struct {
	Port                 string
	DatabaseURL          string
	Environment          string
	DojahWebhookSecret   string
	DojahEnvironment     string
	SupabaseURL          string
	DojahAppID           string
	DojahPublicKey       string
	DojahWidgetID        string
	SquadTestSecretKey   string
	SquadTestCustomerID  string
	SquadPayInCheckToken string
	PayoutProvider       string
	PayazaPublicKey      string
	PayazaTenantID       string
	PayazaAuthScheme     string
	PayazaAccountRef     string
	PayazaTransactionPIN string
	PayazaEnvironment    string
	PayazaSenderName     string
	PayazaSenderPhone    string
	PayazaSenderAddress  string
	FlutterwaveSecretKey string
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom parses settings from getenv. PORT defaults to 8080 and ENV defaults
// to dev; DATABASE_URL is required.
func LoadFrom(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, fmt.Errorf("read config: getenv function is required")
	}

	cfg := Config{
		Port:                 strings.TrimSpace(getenv("PORT")),
		DatabaseURL:          strings.TrimSpace(getenv("DATABASE_URL")),
		Environment:          strings.TrimSpace(getenv("ENV")),
		DojahWebhookSecret:   strings.TrimSpace(getenv("DOJAH_WEBHOOK_SECRET")),
		DojahEnvironment:     strings.TrimSpace(getenv("DOJAH_ENVIRONMENT")),
		SupabaseURL:          strings.TrimSpace(getenv("SUPABASE_URL")),
		DojahAppID:           strings.TrimSpace(getenv("DOJAH_APP_ID")),
		DojahPublicKey:       strings.TrimSpace(getenv("DOJAH_PUBLIC_KEY")),
		DojahWidgetID:        strings.TrimSpace(getenv("DOJAH_WIDGET_ID")),
		SquadTestSecretKey:   strings.TrimSpace(getenv("SQUAD_TEST_SECRET_KEY")),
		SquadTestCustomerID:  strings.TrimSpace(getenv("SQUAD_TEST_CUSTOMER_ID")),
		SquadPayInCheckToken: strings.TrimSpace(getenv("SQUAD_PAY_IN_CHECK_TOKEN")),
		PayoutProvider:       strings.ToLower(strings.TrimSpace(getenv("PAYOUT_PROVIDER"))),
		PayazaPublicKey:      strings.TrimSpace(getenv("PAYAZA_PUBLIC_KEY")),
		PayazaTenantID:       strings.TrimSpace(getenv("PAYAZA_TENANT_ID")),
		PayazaAuthScheme:     strings.ToLower(strings.TrimSpace(getenv("PAYAZA_AUTH_SCHEME"))),
		PayazaAccountRef:     strings.TrimSpace(getenv("PAYAZA_ACCOUNT_REFERENCE")),
		PayazaTransactionPIN: strings.TrimSpace(getenv("PAYAZA_TRANSACTION_PIN")),
		PayazaEnvironment:    strings.ToLower(strings.TrimSpace(getenv("PAYAZA_ENVIRONMENT"))),
		PayazaSenderName:     strings.TrimSpace(getenv("PAYAZA_SENDER_NAME")),
		PayazaSenderPhone:    strings.TrimSpace(getenv("PAYAZA_SENDER_PHONE")),
		PayazaSenderAddress:  strings.TrimSpace(getenv("PAYAZA_SENDER_ADDRESS")),
		FlutterwaveSecretKey: strings.TrimSpace(getenv("FLUTTERWAVE_SECRET_KEY")),
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}
	if cfg.Environment == "" {
		cfg.Environment = "dev"
	}
	if cfg.DojahEnvironment == "" {
		cfg.DojahEnvironment = "sandbox"
	}
	if cfg.PayazaEnvironment == "" {
		cfg.PayazaEnvironment = "sandbox"
	}
	if cfg.PayazaAuthScheme == "" {
		cfg.PayazaAuthScheme = "raw"
	}

	var missing []string
	if cfg.DatabaseURL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	if err := validatePort(cfg.Port); err != nil {
		return Config{}, err
	}
	if cfg.Environment != "dev" && cfg.Environment != "test" && cfg.Environment != "prod" {
		return Config{}, fmt.Errorf("ENV must be one of dev, test, or prod")
	}
	if cfg.DojahEnvironment != "sandbox" && cfg.DojahEnvironment != "live" {
		return Config{}, fmt.Errorf("DOJAH_ENVIRONMENT must be sandbox or live")
	}
	if err := validateDatabaseURL(cfg.DatabaseURL); err != nil {
		return Config{}, err
	}
	if err := validateKYCSessionSettings(cfg); err != nil {
		return Config{}, err
	}
	if err := validateSquadCheck(cfg); err != nil {
		return Config{}, err
	}
	if err := validatePayout(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validatePayout(cfg Config) error {
	switch cfg.PayoutProvider {
	case "":
		if cfg.PayazaPublicKey != "" || cfg.PayazaAccountRef != "" || cfg.PayazaTransactionPIN != "" {
			return fmt.Errorf("set PAYOUT_PROVIDER=payaza to use the Payaza settings")
		}
		if cfg.FlutterwaveSecretKey != "" {
			return fmt.Errorf("set PAYOUT_PROVIDER=flutterwave to use the Flutterwave key")
		}
		return nil
	case "squad":
		if cfg.SquadTestSecretKey == "" || cfg.SquadTestCustomerID == "" {
			return fmt.Errorf("PAYOUT_PROVIDER=squad requires SQUAD_TEST_SECRET_KEY and SQUAD_TEST_CUSTOMER_ID")
		}
	case "payaza":
		if cfg.PayazaPublicKey == "" || cfg.PayazaAccountRef == "" {
			return fmt.Errorf("PAYOUT_PROVIDER=payaza requires PAYAZA_PUBLIC_KEY and PAYAZA_ACCOUNT_REFERENCE")
		}
		if cfg.PayazaEnvironment != "sandbox" && cfg.PayazaEnvironment != "live" {
			return fmt.Errorf("PAYAZA_ENVIRONMENT must be sandbox or live")
		}
		if cfg.PayazaAuthScheme != "raw" && cfg.PayazaAuthScheme != "payaza" {
			return fmt.Errorf("PAYAZA_AUTH_SCHEME must be raw or payaza")
		}
		if pin, err := strconv.Atoi(cfg.PayazaTransactionPIN); err != nil || pin <= 0 ||
			len(cfg.PayazaTransactionPIN) < 4 || len(cfg.PayazaTransactionPIN) > 6 {
			return fmt.Errorf("PAYAZA_TRANSACTION_PIN must be a 4-6 digit number")
		}
	case "flutterwave":
		if cfg.FlutterwaveSecretKey == "" {
			return fmt.Errorf("PAYOUT_PROVIDER=flutterwave requires FLUTTERWAVE_SECRET_KEY")
		}
	default:
		return fmt.Errorf("PAYOUT_PROVIDER must be squad, payaza or flutterwave")
	}
	return nil
}

func validateKYCSessionSettings(cfg Config) error {
	values := []string{cfg.SupabaseURL, cfg.DojahAppID, cfg.DojahPublicKey, cfg.DojahWidgetID}
	configured := 0
	for _, value := range values {
		if value != "" {
			configured++
		}
	}
	if configured == 0 {
		return nil
	}
	if configured != len(values) {
		return fmt.Errorf("SUPABASE_URL, DOJAH_APP_ID, DOJAH_PUBLIC_KEY, and DOJAH_WIDGET_ID must be configured together")
	}
	parsed, err := url.Parse(cfg.SupabaseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return fmt.Errorf("SUPABASE_URL must be an HTTPS project origin")
	}
	if cfg.DojahEnvironment != "sandbox" {
		return fmt.Errorf("authenticated Dojah KYC sessions are sandbox-only until production access and pricing are confirmed")
	}
	return nil
}

func validateSquadCheck(cfg Config) error {
	if cfg.SquadTestSecretKey == "" && cfg.SquadTestCustomerID == "" && cfg.SquadPayInCheckToken == "" {
		return nil
	}
	if cfg.Environment != "test" {
		return fmt.Errorf("Squad pay-in check requires ENV=test")
	}
	if cfg.SquadTestSecretKey == "" || cfg.SquadTestCustomerID == "" || cfg.SquadPayInCheckToken == "" {
		return fmt.Errorf("set SQUAD_TEST_SECRET_KEY, SQUAD_TEST_CUSTOMER_ID and SQUAD_PAY_IN_CHECK_TOKEN together")
	}
	if strings.ContainsFunc(cfg.SquadTestCustomerID, func(ch rune) bool {
		return !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9')
	}) {
		return fmt.Errorf("SQUAD_TEST_CUSTOMER_ID must be alphanumeric")
	}
	invalidTokenChar := func(ch rune) bool { return unicode.IsSpace(ch) || unicode.IsControl(ch) }
	if strings.ContainsFunc(cfg.SquadTestSecretKey, invalidTokenChar) {
		return fmt.Errorf("SQUAD_TEST_SECRET_KEY contains invalid characters")
	}
	if len(cfg.SquadPayInCheckToken) < 32 || cfg.SquadPayInCheckToken == cfg.SquadTestSecretKey ||
		strings.ContainsFunc(cfg.SquadPayInCheckToken, invalidTokenChar) {
		return fmt.Errorf("SQUAD_PAY_IN_CHECK_TOKEN must be a separate token of at least 32 characters without spaces")
	}
	return nil
}

func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("PORT must be an integer between 1 and 65535")
	}
	return nil
}

func validateDatabaseURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return fmt.Errorf("DATABASE_URL must be a valid postgres or postgresql URL")
	}
	return nil
}
