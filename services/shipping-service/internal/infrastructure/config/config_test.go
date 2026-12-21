package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// valid returns a complete environment, changed by edit.
func valid(edit map[string]string) map[string]string {
	m := map[string]string{"DATABASE_URL": "postgres://localhost/db", "KAFKA_BROKERS": "kafka:9092",
		"SCHEMA_REGISTRY_URL": "http://registry:8081", "CARRIER": "fake", "APP_ENV": "local"}
	for k, v := range edit {
		m[k] = v
	}
	return m
}

func TestLoad(t *testing.T) {
	secret := strings.Repeat("s", 32)
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
		check   func(t *testing.T, c Config)
	}{
		{
			name: "defaults",
			env:  valid(nil),
			check: func(t *testing.T, c Config) {
				if c.HTTPAddr != ":9999" || c.ShutdownTimeout != 20*time.Second || c.LogLevel != slog.LevelInfo ||
					c.FakeCarrierStep != 0 || c.WebhookSecret != "" || c.ContractsDir != "/contracts/events" {
					t.Fatalf("unexpected defaults: %+v", c)
				}
			},
		},
		{
			name: "overrides",
			env: valid(map[string]string{"HTTP_ADDR": ":1", "SHUTDOWN_TIMEOUT": "5s", "LOG_LEVEL": "debug", "KAFKA_BROKERS": "a:1, b:2",
				"FAKE_CARRIER_STEP": "10s", "CARRIER_WEBHOOK_SECRET": secret, "APP_ENV": "test", "CONTRACTS_DIR": "/c"}),
			check: func(t *testing.T, c Config) {
				if c.HTTPAddr != ":1" || c.ShutdownTimeout != 5*time.Second || c.LogLevel != slog.LevelDebug ||
					len(c.KafkaBrokers) != 2 || c.FakeCarrierStep != 10*time.Second || c.WebhookSecret != secret || c.ContractsDir != "/c" {
					t.Fatalf("overrides not applied: %+v", c)
				}
			},
		},
		{name: "missing everything", env: map[string]string{}, wantErr: "DATABASE_URL is required"},
		{name: "missing brokers", env: valid(map[string]string{"KAFKA_BROKERS": ""}), wantErr: "KAFKA_BROKERS"},
		{name: "missing registry", env: valid(map[string]string{"SCHEMA_REGISTRY_URL": ""}), wantErr: "SCHEMA_REGISTRY_URL"},
		{name: "carrier required", env: valid(map[string]string{"CARRIER": ""}), wantErr: "CARRIER is required"},
		{name: "unknown carrier", env: valid(map[string]string{"CARRIER": "dhl"}), wantErr: "not supported"},
		{name: "fake refused without env", env: valid(map[string]string{"APP_ENV": ""}), wantErr: "APP_ENV"},
		{name: "fake refused in production", env: valid(map[string]string{"APP_ENV": "production"}), wantErr: "APP_ENV"},
		{name: "negative step", env: valid(map[string]string{"FAKE_CARRIER_STEP": "-1s"}), wantErr: "FAKE_CARRIER_STEP"},
		{name: "step not a duration", env: valid(map[string]string{"FAKE_CARRIER_STEP": "soon"}), wantErr: "FAKE_CARRIER_STEP"},
		{name: "short secret", env: valid(map[string]string{"CARRIER_WEBHOOK_SECRET": "short"}), wantErr: "CARRIER_WEBHOOK_SECRET"},
		{name: "invalid timeout", env: valid(map[string]string{"SHUTDOWN_TIMEOUT": "soon"}), wantErr: "SHUTDOWN_TIMEOUT"},
		{name: "invalid log level", env: valid(map[string]string{"LOG_LEVEL": "loud"}), wantErr: "LOG_LEVEL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Load(env(tt.env), ":9999")
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Load() err = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Load() err = %v, want it to contain %q", err, tt.wantErr)
			}
			if tt.check != nil {
				tt.check(t, c)
			}
		})
	}
}
