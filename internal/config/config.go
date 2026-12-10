package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config contains non-secret application settings. Secrets and connection strings
// are never included in String output or startup logs.
type Config struct {
	Port               string
	DatabaseURL        string
	Environment        string
	DojahWebhookSecret string
	DojahEnvironment   string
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
		Port:               strings.TrimSpace(getenv("PORT")),
		DatabaseURL:        strings.TrimSpace(getenv("DATABASE_URL")),
		Environment:        strings.TrimSpace(getenv("ENV")),
		DojahWebhookSecret: strings.TrimSpace(getenv("DOJAH_WEBHOOK_SECRET")),
		DojahEnvironment:   strings.TrimSpace(getenv("DOJAH_ENVIRONMENT")),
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
	return cfg, nil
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
