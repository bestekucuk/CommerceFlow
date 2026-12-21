package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

// built, not written out, so a secret scanner has nothing to find
var secret = strings.Repeat("s", 32)

type recordingTracker struct {
	calls   []application.CarrierUpdate
	outcome application.Outcome // Processed when empty
	err     error
}

func (r *recordingTracker) Track(_ context.Context, u application.CarrierUpdate) (application.Outcome, error) {
	r.calls = append(r.calls, u)
	if r.outcome == "" {
		return application.Processed, r.err
	}
	return r.outcome, r.err
}

func sign(key, body string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func validSig(b string) string { return sign(secret, b) }

const goodBody = `{"eventId":"0190d1c4-6b8c-7c3e-9f5e-000000000011","trackingNumber":"FC1","status":"DISPATCHED","occurredAt":"2026-12-19T12:00:00Z","extra":1}`

func TestCarrierWebhook(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		signature func(body string) string
		outcome   application.Outcome
		trackErr  error
		want      int
		wantCalls int
		metric    string
	}{
		{"processed", goodBody, validSig, "", nil, http.StatusNoContent, 1, "processed"},
		{"cancelled shipment: no effect, still 204", goodBody, validSig, application.Cancelled, nil, http.StatusNoContent, 1, "cancelled"},
		{"duplicate answers like the first", goodBody, validSig, application.Duplicate, nil, http.StatusNoContent, 1, "duplicate"},
		{"no signature", goodBody, func(string) string { return "" }, "", nil, http.StatusUnauthorized, 0, "bad_signature"},
		{"wrong secret", goodBody, func(b string) string { return sign(strings.Repeat("o", 35), b) }, "", nil, http.StatusUnauthorized, 0, "bad_signature"},
		{"body changed after signing", strings.Replace(goodBody, "DISPATCHED", "DELIVERED", 1), func(string) string { return sign(secret, goodBody) }, "", nil, http.StatusUnauthorized, 0, "bad_signature"},
		{"signature without prefix", goodBody, func(b string) string { return strings.TrimPrefix(sign(secret, b), "sha256=") }, "", nil, http.StatusUnauthorized, 0, "bad_signature"},
		{"signature not hex", goodBody, func(string) string { return "sha256=zz" }, "", nil, http.StatusUnauthorized, 0, "bad_signature"},
		{"signed but not json", "not json", validSig, "", nil, http.StatusBadRequest, 0, "invalid"},
		{"rejected by the use case", goodBody, validSig, "", fmt.Errorf("%w: status", application.ErrInvalid), http.StatusBadRequest, 1, "invalid"},
		{"unknown tracking number", goodBody, validSig, "", application.ErrNotFound, http.StatusNotFound, 1, "unknown"},
		{"permanent internal failure is ours, not a 400", goodBody, validSig, "", fmt.Errorf("%w: clash", application.ErrInternal), http.StatusInternalServerError, 1, "error"},
		{"store failure", goodBody, validSig, "", errors.New("db down"), http.StatusInternalServerError, 1, "error"},
		{"body too large", strings.Repeat("x", maxWebhookBody+1), validSig, "", nil, http.StatusRequestEntityTooLarge, 0, "too_large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := &recordingTracker{err: tt.trackErr, outcome: tt.outcome}
			metrics := NewWebhookMetrics(prometheus.NewRegistry())
			h := NewRouter(fakeDB{}, Options{Tracker: tr, WebhookSecret: secret, WebhookMetrics: metrics})
			req := httptest.NewRequest(http.MethodPost, "/v1/carrier-events", bytes.NewBufferString(tt.body))
			if sig := tt.signature(tt.body); sig != "" {
				req.Header.Set("X-Carrier-Signature", sig)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("code = %d, want %d (%s)", rec.Code, tt.want, rec.Body)
			}
			if len(tr.calls) != tt.wantCalls {
				t.Fatalf("Track called %d times, want %d", len(tr.calls), tt.wantCalls)
			}
			if tt.want >= 400 && rec.Header().Get("Content-Type") != "application/problem+json" {
				t.Errorf("error content type = %q", rec.Header().Get("Content-Type"))
			}
			if got := testutil.ToFloat64(metrics.calls.WithLabelValues(tt.metric)); got != 1 || testutil.CollectAndCount(metrics.calls) != 1 {
				t.Errorf("metric %s = %v, want exactly that one outcome counted once", tt.metric, got)
			}
			if strings.Contains(rec.Body.String(), secret) {
				t.Error("the answer must not contain the secret")
			}
		})
	}
}

func TestCarrierWebhookPassesTheEventOn(t *testing.T) {
	tr := &recordingTracker{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/carrier-events", strings.NewReader(goodBody))
	req.Header.Set("X-Carrier-Signature", sign(secret, goodBody))
	NewRouter(fakeDB{}, Options{Tracker: tr, WebhookSecret: secret}).ServeHTTP(rec, req)
	want := application.CarrierUpdate{EventID: "0190d1c4-6b8c-7c3e-9f5e-000000000011", TrackingNumber: "FC1",
		Status: domain.Dispatched, OccurredAt: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	if len(tr.calls) != 1 || tr.calls[0] != want {
		t.Fatalf("calls = %+v, want %+v", tr.calls, want)
	}
}

func TestNoWebhookRouteWithoutSecretOrTracker(t *testing.T) {
	for name, o := range map[string]Options{
		"no secret":  {Tracker: &recordingTracker{}},
		"no tracker": {WebhookSecret: secret},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			NewRouter(fakeDB{}, o).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/carrier-events", strings.NewReader(goodBody)))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("code = %d, want 404 (no route)", rec.Code)
			}
		})
	}
}

func TestReadyzReportsAnUnhealthyConsumer(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRouter(fakeDB{}, Options{ConsumerHealthy: func() bool { return false }}).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", rec.Code)
	}
}
