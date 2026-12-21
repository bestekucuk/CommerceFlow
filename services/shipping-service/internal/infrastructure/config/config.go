// Package config loads service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// minWebhookSecret is the shortest accepted secret for signing carrier webhooks.
const minWebhookSecret = 32

// Config is the validated runtime configuration. It holds a secret: never log it.
type Config struct {
	HTTPAddr          string
	DatabaseURL       string
	KafkaBrokers      []string
	SchemaRegistryURL string
	// ContractsDir holds contracts/events (copied into the image) for pinned writer schemas.
	ContractsDir string
	// Carrier names the carrier adapter. Only "fake" exists, and it is refused outside
	// APP_ENV local or test, so no shared environment can pretend to ship.
	Carrier string
	// FakeCarrierStep is the pause between simulated carrier updates; zero turns the
	// simulator off.
	FakeCarrierStep time.Duration
	// WebhookSecret signs carrier webhooks. Empty: the webhook is not served.
	WebhookSecret   string
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
}

// Load reads configuration through getenv (os.Getenv in production) and validates it.
func Load(getenv func(string) string, defaultAddr string) (Config, error) {
	cfg := Config{HTTPAddr: defaultAddr, ShutdownTimeout: 20 * time.Second, LogLevel: slog.LevelInfo,
		ContractsDir: "/contracts/events"}
	var errs []error

	if v := getenv("HTTP_ADDR"); v != "" {
		cfg.HTTPAddr = v
	}
	cfg.DatabaseURL = getenv("DATABASE_URL")
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	for _, b := range strings.Split(getenv("KAFKA_BROKERS"), ",") {
		if b = strings.TrimSpace(b); b != "" {
			cfg.KafkaBrokers = append(cfg.KafkaBrokers, b)
		}
	}
	if len(cfg.KafkaBrokers) == 0 {
		errs = append(errs, errors.New("KAFKA_BROKERS is required (comma-separated host:port)"))
	}
	cfg.SchemaRegistryURL = getenv("SCHEMA_REGISTRY_URL")
	if cfg.SchemaRegistryURL == "" {
		errs = append(errs, errors.New("SCHEMA_REGISTRY_URL is required"))
	}
	if v := getenv("CONTRACTS_DIR"); v != "" {
		cfg.ContractsDir = v
	}

	cfg.Carrier = getenv("CARRIER")
	switch env := getenv("APP_ENV"); {
	case cfg.Carrier == "":
		errs = append(errs, errors.New("CARRIER is required (only \"fake\" exists)"))
	case cfg.Carrier != "fake":
		errs = append(errs, fmt.Errorf("CARRIER %q is not supported (only \"fake\" exists)", cfg.Carrier))
	case env != "local" && env != "test":
		errs = append(errs, errors.New("CARRIER=fake is allowed only with APP_ENV=local or APP_ENV=test"))
	}
	if v := getenv("FAKE_CARRIER_STEP"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("FAKE_CARRIER_STEP must be a duration of zero or more, got %q", v))
		} else {
			cfg.FakeCarrierStep = d
		}
	}
	if cfg.WebhookSecret = getenv("CARRIER_WEBHOOK_SECRET"); cfg.WebhookSecret != "" && len(cfg.WebhookSecret) < minWebhookSecret {
		errs = append(errs, fmt.Errorf("CARRIER_WEBHOOK_SECRET must be at least %d characters", minWebhookSecret))
	}

	if v := getenv("SHUTDOWN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("SHUTDOWN_TIMEOUT must be a positive duration, got %q", v))
		} else {
			cfg.ShutdownTimeout = d
		}
	}
	if v := getenv("LOG_LEVEL"); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
		}
	}
	return cfg, errors.Join(errs...)
}
