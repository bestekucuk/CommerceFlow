// Package config loads service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"strings"
	"time"
)

// DefaultFrom is the sender when SMTP_FROM is not set.
const DefaultFrom = "CommerceFlow <no-reply@commerceflow.local>"

// Config is the validated runtime configuration.
type Config struct {
	HTTPAddr          string
	DatabaseURL       string
	KafkaBrokers      []string
	SchemaRegistryURL string
	SMTPAddr          string
	SMTPFrom          mail.Address
	// SMTPPlaintext turns TLS off. Only true with APP_ENV local or test.
	SMTPPlaintext   bool
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
}

// Load reads configuration through getenv (os.Getenv in production) and validates it.
func Load(getenv func(string) string, defaultAddr string) (Config, error) {
	cfg := Config{HTTPAddr: defaultAddr, ShutdownTimeout: 20 * time.Second, LogLevel: slog.LevelInfo}
	var errs []error
	required := func(name string) string {
		v := getenv(name)
		if v == "" {
			errs = append(errs, errors.New(name+" is required"))
		}
		return v
	}

	if v := getenv("HTTP_ADDR"); v != "" {
		cfg.HTTPAddr = v
	}
	cfg.DatabaseURL = required("DATABASE_URL")
	for _, b := range strings.Split(getenv("KAFKA_BROKERS"), ",") {
		if b = strings.TrimSpace(b); b != "" {
			cfg.KafkaBrokers = append(cfg.KafkaBrokers, b)
		}
	}
	if len(cfg.KafkaBrokers) == 0 {
		errs = append(errs, errors.New("KAFKA_BROKERS is required (comma-separated host:port)"))
	}
	cfg.SchemaRegistryURL = required("SCHEMA_REGISTRY_URL")

	if cfg.SMTPAddr = required("SMTP_ADDR"); cfg.SMTPAddr != "" {
		if host, port, err := net.SplitHostPort(cfg.SMTPAddr); err != nil || host == "" || port == "" {
			errs = append(errs, errors.New("SMTP_ADDR must be host:port"))
		}
	}
	from := getenv("SMTP_FROM")
	if from == "" {
		from = DefaultFrom
	}
	if a, err := mail.ParseAddress(from); err != nil || !strings.Contains(a.Address, "@") {
		errs = append(errs, errors.New("SMTP_FROM must be one mail address"))
	} else {
		cfg.SMTPFrom = *a
	}
	// SMTP_TLS: "starttls" (mandatory) or "none". The default is none only where a local
	// mail catcher is expected.
	local := getenv("APP_ENV") == "local" || getenv("APP_ENV") == "test"
	switch v := getenv("SMTP_TLS"); v {
	case "":
		cfg.SMTPPlaintext = local
	case "starttls":
	case "none":
		if !local {
			errs = append(errs, errors.New("SMTP_TLS=none (plaintext SMTP) is allowed only with APP_ENV=local or APP_ENV=test"))
		}
		cfg.SMTPPlaintext = local
	default:
		errs = append(errs, fmt.Errorf("SMTP_TLS must be starttls or none, got %q", v))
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
