// Package http exposes the service's HTTP endpoints.
package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// ReadinessChecker reports whether a dependency needed to serve traffic is reachable.
type ReadinessChecker interface {
	Ping(ctx context.Context) error
}

// Options are the optional parts of the router.
type Options struct {
	// ConsumerHealthy is false once the Kafka consumer has been failing for 30 seconds
	// (a record it cannot handle, or no broker); a single retry does not count.
	ConsumerHealthy func() bool
	Metrics         http.Handler
	// Tracker and WebhookSecret serve the carrier webhook (contracts/openapi/shipping-service.v1.yaml).
	// Without a secret there is no route.
	Tracker        Tracker
	WebhookSecret  string
	WebhookMetrics *WebhookMetrics // optional
}

// NewRouter returns the HTTP handler: /healthz (liveness), /readyz (database and consumer),
// /metrics (Prometheus) and the carrier webhook.
func NewRouter(db ReadinessChecker, opts ...Options) http.Handler {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, "UP")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			slog.WarnContext(ctx, "readiness check failed", "dependency", "postgres", "err", err)
			writeStatus(w, http.StatusServiceUnavailable, "DOWN")
			return
		}
		if o.ConsumerHealthy != nil && !o.ConsumerHealthy() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "DOWN", "reason": "consumer retrying"})
			return
		}
		writeStatus(w, http.StatusOK, "UP")
	})
	if o.Metrics != nil {
		mux.Handle("GET /metrics", o.Metrics)
	}
	if o.WebhookSecret != "" && o.Tracker != nil {
		mux.HandleFunc("POST /v1/carrier-events", carrierEvents(o.Tracker, []byte(o.WebhookSecret), o.WebhookMetrics))
	}
	return mux
}

func writeStatus(w http.ResponseWriter, code int, status string) {
	writeJSON(w, code, map[string]string{"status": status})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeProblem(w http.ResponseWriter, code int, kind, title string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "https://commerceflow.dev/problems/" + kind, "title": title, "status": code,
	})
}
