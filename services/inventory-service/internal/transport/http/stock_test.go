package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

type fakeAdmin struct {
	got      *int64
	onHand   int
	err      error
	returned domain.StockItem
}

func (f *fakeAdmin) SetOnHand(_ context.Context, sku string, onHand int, v *int64) (domain.StockItem, error) {
	f.got, f.onHand = v, onHand
	return f.returned, f.err
}

type fakeList struct{ items []domain.StockItem }

func (f fakeList) StockList(context.Context, []string, int) ([]domain.StockItem, error) {
	return f.items, nil
}

func put(t *testing.T, admin *fakeAdmin, body, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/v1/stock/SHOE-42/on-hand", strings.NewReader(body))
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	req.Header.Set("Authorization", "Bearer inventory-admin")
	rec := httptest.NewRecorder()
	NewRouter(fakeDB{}, Options{Admin: admin, Auth: fakeAuth{}}).ServeHTTP(rec, req)
	return rec
}

func TestSetOnHand_HTTP(t *testing.T) {
	admin := &fakeAdmin{returned: domain.StockItem{SKU: "SHOE-42", OnHand: 7, Version: 4}}
	rec := put(t, admin, `{"onHand":7}`, `"3"`)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"4"` || *admin.got != 3 || admin.onHand != 7 {
		t.Fatalf("code=%d etag=%s got=%v", rec.Code, rec.Header().Get("ETag"), admin.got)
	}
	if put(t, admin, `{"onHand":7}`, `*`); *admin.got != application.AnyVersion {
		t.Fatalf("* must mean any version, got %d", *admin.got)
	}
	if put(t, admin, `{"onHand":7}`, `W/"3"`); *admin.got >= 0 {
		t.Fatalf("weak tag must never match, got %d", *admin.got)
	}
	for _, body := range []string{`{"onHand":7.5}`, `{"onHand":"7"}`, `{}`, `{"onHand":1,"x":2}`, `nope`} {
		if rec := put(t, admin, body, `"3"`); rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: code %d, want 400", body, rec.Code)
		}
	}
	codes := map[error]int{
		application.ErrPreconditionRequired: http.StatusPreconditionRequired,
		application.ErrVersionConflict:      http.StatusPreconditionFailed,
		domain.ErrNotFound:                  http.StatusNotFound,
		domain.ErrBelowReserved:             http.StatusConflict,
	}
	for err, want := range codes {
		admin.err = err
		if rec := put(t, admin, `{"onHand":1}`, `"3"`); rec.Code != want || !strings.Contains(rec.Header().Get("Content-Type"), "problem+json") {
			t.Errorf("%v: code %d, want %d", err, rec.Code, want)
		}
	}
}

func TestListStock_HTTP(t *testing.T) {
	list := fakeList{items: []domain.StockItem{{SKU: "SHOE-42", OnHand: 5, Reserved: 2, Version: 3}}}
	rec := httptest.NewRecorder()
	NewRouter(fakeDB{}, Options{List: list}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/stock?sku=SHOE-42", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":3`) || !strings.Contains(rec.Body.String(), `"version":3`) {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	many := "/v1/stock?" + strings.Repeat("sku=A&", 101)
	rec = httptest.NewRecorder()
	NewRouter(fakeDB{}, Options{List: list}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, many, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("101 skus: code %d", rec.Code)
	}
}
