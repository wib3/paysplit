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
	SquadTestSecretKey   string
	SquadTestCustomerID  string
	SquadPayInCheckToken string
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
		SquadTestSecretKey:   strings.TrimSpace(getenv("SQUAD_TEST_SECRET_KEY")),
		SquadTestCustomerID:  strings.TrimSpace(getenv("SQUAD_TEST_CUSTOMER_ID")),
		SquadPayInCheckToken: strings.TrimSpace(getenv("SQUAD_PAY_IN_CHECK_TOKEN")),
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}
	if cfg.Environment == "" {
		cfg.Environment = "dev"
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
	if err := validateDatabaseURL(cfg.DatabaseURL); err != nil {
		return Config{}, err
	}
	if err := validateSquadCheck(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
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
