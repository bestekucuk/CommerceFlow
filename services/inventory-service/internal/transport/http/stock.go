package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

// StockLister lists stock items (given SKUs, or the first `limit` by SKU).
type StockLister interface {
	StockList(ctx context.Context, skus []string, limit int) ([]domain.StockItem, error)
}

// StockAdmin changes the counted stock with optimistic concurrency.
type StockAdmin interface {
	SetOnHand(ctx context.Context, sku string, onHand int, expectedVersion *int64) (domain.StockItem, error)
}

const maxListedSKUs = 100

func stockJSON(it domain.StockItem) map[string]any {
	return map[string]any{
		"sku": it.SKU, "productId": it.ProductID, "onHand": it.OnHand, "reserved": it.Reserved,
		"available": it.Available(), "version": it.Version,
	}
}

func etag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

func listStock(l StockLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		skus := r.URL.Query()["sku"]
		if len(skus) > maxListedSKUs {
			writeProblem(w, http.StatusBadRequest, "invalid-request", "At most 100 sku parameters")
			return
		}
		for _, s := range skus {
			if _, err := domain.ParseSKU(s); err != nil {
				writeProblem(w, http.StatusBadRequest, "invalid-request", "Invalid SKU code")
				return
			}
		}
		items, err := l.StockList(r.Context(), skus, 200)
		if err != nil {
			slog.ErrorContext(r.Context(), "list stock failed", "err", err)
			writeProblem(w, http.StatusInternalServerError, "internal", "Internal error")
			return
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, stockJSON(it))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
	}
}

// parseIfMatch accepts `*` or a list of strong ETags; nil when the header is absent.
// Weak or malformed tags give a version that never matches.
func parseIfMatch(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if raw == "*" {
		v := application.AnyVersion
		return &v
	}
	for _, tag := range strings.Split(raw, ",") {
		tag = strings.TrimSpace(tag)
		if len(tag) > 2 && strings.HasPrefix(tag, `"`) && strings.HasSuffix(tag, `"`) {
			if v, err := strconv.ParseInt(tag[1:len(tag)-1], 10, 64); err == nil && v >= 0 {
				return &v // the first parsable strong tag (clients send the one they read)
			}
		}
	}
	never := int64(-2)
	return &never
}

func setOnHand(a StockAdmin) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OnHand *int `json:"onHand"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || body.OnHand == nil || dec.More() {
			writeProblem(w, http.StatusBadRequest, "invalid-request", "Body must be {\"onHand\": <integer>}")
			return
		}
		item, err := a.SetOnHand(r.Context(), r.PathValue("sku"), *body.OnHand, parseIfMatch(r.Header.Get("If-Match")))
		switch {
		case errors.Is(err, application.ErrPreconditionRequired):
			writeProblem(w, http.StatusPreconditionRequired, "precondition-required", "If-Match with the stock ETag is required")
		case errors.Is(err, application.ErrVersionConflict):
			writeProblem(w, http.StatusPreconditionFailed, "precondition-failed", "Stock was changed; read it again and retry")
		case errors.Is(err, domain.ErrNotFound):
			writeProblem(w, http.StatusNotFound, "not-found", "SKU not found")
		case errors.Is(err, domain.ErrBelowReserved):
			writeProblem(w, http.StatusConflict, "stock-below-reserved", "On-hand cannot be lower than the reserved quantity")
		case errors.Is(err, domain.ErrInvalid):
			writeProblem(w, http.StatusBadRequest, "invalid-request", "Invalid SKU or quantity")
		case err != nil:
			slog.ErrorContext(r.Context(), "set on-hand failed", "err", err)
			writeProblem(w, http.StatusInternalServerError, "internal", "Internal error")
		default:
			slog.InfoContext(r.Context(), "stock counted", "sku", item.SKU, "on_hand", item.OnHand, "version", item.Version)
			w.Header().Set("ETag", etag(item.Version))
			writeJSON(w, http.StatusOK, stockJSON(item))
		}
	}
}
