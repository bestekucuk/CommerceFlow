package telemetry

import (
	"context"
	"testing"
)

// The exporter connects lazily, so no collector is needed.
func TestSetup_WithExporterConfigured(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4317")
	shutdown, err := Setup(context.Background(), "inventory-service")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
