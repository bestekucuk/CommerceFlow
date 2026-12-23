package config

import (
	"log/slog"
	"maps"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://localhost/db", "KAFKA_BROKERS": "a:1, b:2",
		"SCHEMA_REGISTRY_URL": "http://r", "SMTP_ADDR": "mail:25"}
	with := func(kv ...string) map[string]string {
		m := maps.Clone(base)
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	tests := []struct {
		name      string
		env       map[string]string
		wantErr   bool
		plaintext bool
	}{
		{name: "no environment: TLS", env: base},
		{name: "production: TLS", env: with("APP_ENV", "production")},
		{name: "local: plaintext", env: with("APP_ENV", "local"), plaintext: true},
		{name: "test: plaintext", env: with("APP_ENV", "test", "SMTP_TLS", "none"), plaintext: true},
		{name: "local with TLS", env: with("APP_ENV", "local", "SMTP_TLS", "starttls")},
		{name: "plaintext without environment", env: with("SMTP_TLS", "none"), wantErr: true},
		{name: "plaintext in production", env: with("APP_ENV", "production", "SMTP_TLS", "none"), wantErr: true},
		{name: "plaintext in Local", env: with("APP_ENV", "Local", "SMTP_TLS", "none"), wantErr: true},
		{name: "unknown TLS mode", env: with("SMTP_TLS", "maybe"), wantErr: true},
		{name: "no database", env: with("DATABASE_URL", ""), wantErr: true},
		{name: "no brokers", env: with("KAFKA_BROKERS", " , "), wantErr: true},
		{name: "no registry", env: with("SCHEMA_REGISTRY_URL", ""), wantErr: true},
		{name: "no smtp", env: with("SMTP_ADDR", ""), wantErr: true},
		{name: "smtp without port", env: with("SMTP_ADDR", "mail"), wantErr: true},
		{name: "bad sender", env: with("SMTP_FROM", "a@b.c, d@e.f"), wantErr: true},
		{name: "invalid timeout", env: with("SHUTDOWN_TIMEOUT", "soon"), wantErr: true},
		{name: "invalid log level", env: with("LOG_LEVEL", "loud"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Load(func(k string) string { return tt.env[k] }, ":9999")
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if c.SMTPPlaintext != tt.plaintext || c.HTTPAddr != ":9999" || c.ShutdownTimeout != 20*time.Second ||
				c.LogLevel != slog.LevelInfo || len(c.KafkaBrokers) != 2 || c.SMTPFrom.Address != "no-reply@commerceflow.local" {
				t.Fatalf("%+v", c)
			}
		})
	}
}
