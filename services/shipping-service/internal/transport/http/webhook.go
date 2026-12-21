package http

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

// maxWebhookBody is the largest accepted webhook body.
const maxWebhookBody = 16 << 10

// signaturePrefix starts the X-Carrier-Signature header: "sha256=" and the hex HMAC.
const signaturePrefix = "sha256="

// Webhook outcomes, the fixed values of the metric label.
const (
	outcomeProcessed    = "processed"
	outcomeDuplicate    = "duplicate"
	outcomeInvalid      = "invalid"
	outcomeUnknown      = "unknown"
	outcomeCancelled    = "cancelled"
	outcomeBadSignature = "bad_signature"
	outcomeTooLarge     = "too_large"
	outcomeError        = "error"
)

// WebhookMetrics counts what became of each carrier webhook call.
type WebhookMetrics struct{ calls *prometheus.CounterVec }

// NewWebhookMetrics registers the webhook counter.
func NewWebhookMetrics(reg prometheus.Registerer) *WebhookMetrics {
	m := &WebhookMetrics{calls: prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "commerceflow_carrier_webhook_total",
		Help: "Carrier webhook calls by outcome: processed, duplicate, cancelled, invalid, unknown, bad_signature, too_large, error.",
	}, []string{"outcome"})}
	reg.MustRegister(m.calls)
	return m
}

func (m *WebhookMetrics) count(outcome string) {
	if m != nil {
		m.calls.WithLabelValues(outcome).Inc()
	}
}

// Tracker applies a carrier update.
type Tracker interface {
	Track(ctx context.Context, u application.CarrierUpdate) (application.Outcome, error)
}

type carrierEvent struct {
	EventID        string    `json:"eventId"`
	TrackingNumber string    `json:"trackingNumber"`
	Status         string    `json:"status"`
	OccurredAt     time.Time `json:"occurredAt"`
}

// carrierEvents serves POST /v1/carrier-events. The signature is an HMAC-SHA256 over the raw
// body and is checked before the body is parsed. A repeated event answers 204 like the first
// one. Nothing from the request (secret, signature, body) is logged.
func carrierEvents(tracker Tracker, secret []byte, metrics *WebhookMetrics) http.HandlerFunc {
	tracer := otel.Tracer("shipping-service/http")
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			metrics.count(outcomeTooLarge)
			writeProblem(w, http.StatusRequestEntityTooLarge, "payload-too-large", "Body larger than 16 KB")
			return
		}
		if err != nil {
			metrics.count(outcomeInvalid)
			writeProblem(w, http.StatusBadRequest, "invalid-request", "Body could not be read")
			return
		}
		if !validSignature(secret, body, r.Header.Get("X-Carrier-Signature")) {
			metrics.count(outcomeBadSignature)
			slog.WarnContext(r.Context(), "carrier webhook rejected", "outcome", outcomeBadSignature)
			writeProblem(w, http.StatusUnauthorized, "unauthorized", "Missing or invalid signature")
			return
		}
		// Only a signed call joins the caller's trace; its events then continue that trace.
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, "POST /v1/carrier-events", trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		var e carrierEvent
		if err := json.Unmarshal(body, &e); err != nil { // unknown fields are tolerated
			metrics.count(outcomeInvalid)
			slog.InfoContext(ctx, "carrier webhook rejected", "outcome", outcomeInvalid)
			writeProblem(w, http.StatusBadRequest, "invalid-request", "Body is not a valid carrier event")
			return
		}
		outcome, err := tracker.Track(ctx, application.CarrierUpdate{
			EventID: e.EventID, TrackingNumber: e.TrackingNumber, Status: domain.Status(e.Status), OccurredAt: e.OccurredAt})
		switch {
		case errors.Is(err, application.ErrInvalid):
			metrics.count(outcomeInvalid)
			slog.InfoContext(ctx, "carrier webhook rejected", "outcome", outcomeInvalid)
			writeProblem(w, http.StatusBadRequest, "invalid-request", "Not a valid carrier event")
		case errors.Is(err, application.ErrNotFound):
			metrics.count(outcomeUnknown)
			slog.InfoContext(ctx, "carrier webhook for an unknown tracking number", "outcome", outcomeUnknown)
			writeProblem(w, http.StatusNotFound, "not-found", "Unknown tracking number")
		case err != nil:
			metrics.count(outcomeError)
			span.RecordError(err)
			span.SetStatus(codes.Error, "carrier webhook failed")
			slog.ErrorContext(ctx, "carrier webhook failed", "outcome", outcomeError, "err", err)
			writeProblem(w, http.StatusInternalServerError, "internal", "Internal error")
		case outcome == application.Cancelled:
			// The shipment was cancelled: the message changes nothing. The carrier gets 204 so
			// that it does not send it again, and we want to know it happened.
			metrics.count(outcomeCancelled)
			slog.WarnContext(ctx, "carrier webhook for a cancelled shipment ignored", "outcome", outcomeCancelled)
			w.WriteHeader(http.StatusNoContent)
		default:
			metrics.count(string(outcome))
			slog.InfoContext(ctx, "carrier webhook handled", "outcome", outcome)
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func validSignature(secret, body []byte, header string) bool {
	hexSum, ok := strings.CutPrefix(header, signaturePrefix)
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSum)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
