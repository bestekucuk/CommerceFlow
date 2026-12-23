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
	// ConsumerHealthy is false once the Kafka consumer has been failing for a while.
	ConsumerHealthy func() bool
	Metrics         http.Handler
}

// NewRouter returns the HTTP handler: /healthz (liveness), /readyz (database and consumer)
// and /metrics. An SMTP outage does not make the service unready: consuming still works and
// the backlog gauges show it.
func NewRouter(db ReadinessChecker, opts ...Options) http.Handler {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "UP"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			slog.WarnContext(ctx, "readiness check failed", "dependency", "postgres", "err", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "DOWN"})
			return
		}
		if o.ConsumerHealthy != nil && !o.ConsumerHealthy() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "DOWN", "reason": "consumer retrying"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "UP"})
	})
	if o.Metrics != nil {
		mux.Handle("GET /metrics", o.Metrics)
	}
	return mux
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
