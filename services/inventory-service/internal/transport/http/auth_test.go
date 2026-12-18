package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeAuth accepts every token except "bad"; the token text is the caller's only role.
type fakeAuth struct{}

func (fakeAuth) Roles(_ context.Context, token string) ([]string, error) {
	if token == "bad" {
		return nil, errors.New("invalid")
	}
	return []string{token}, nil
}

func TestSetOnHand_Authorization(t *testing.T) {
	tests := []struct {
		name, header string
		auth         TokenVerifier
		want         int
	}{
		{"no token", "", fakeAuth{}, http.StatusUnauthorized},
		{"other scheme", "Basic inventory-admin", fakeAuth{}, http.StatusUnauthorized},
		{"empty token", "Bearer ", fakeAuth{}, http.StatusUnauthorized},
		{"invalid token", "Bearer bad", fakeAuth{}, http.StatusUnauthorized},
		{"customer", "Bearer customer", fakeAuth{}, http.StatusForbidden},
		{"other staff role", "Bearer catalog-admin", fakeAuth{}, http.StatusForbidden},
		{"no verifier configured", "Bearer inventory-admin", nil, http.StatusUnauthorized},
		{"inventory admin", "Bearer inventory-admin", fakeAuth{}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			admin := &fakeAdmin{}
			req := httptest.NewRequest(http.MethodPut, "/v1/stock/SHOE-42/on-hand", strings.NewReader(`{"onHand":7}`))
			req.Header.Set("If-Match", `"3"`)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			NewRouter(fakeDB{}, Options{Admin: admin, Auth: tt.auth}).ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("code = %d, want %d", rec.Code, tt.want)
			}
			if reached := admin.got != nil; reached != (tt.want == http.StatusOK) {
				t.Fatalf("use case reached = %v", reached)
			}
			if tt.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
				t.Fatal("WWW-Authenticate is missing")
			}
		})
	}
}

func TestCheckToken(t *testing.T) {
	for header, want := range map[string]int{
		"": http.StatusOK, "Bearer customer": http.StatusOK, "Bearer bad": http.StatusUnauthorized, "bearer bad": http.StatusUnauthorized,
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/stock", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		checkToken(fakeAuth{}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })(rec, req)
		if rec.Code != want {
			t.Errorf("%q: code = %d, want %d", header, rec.Code, want)
		}
	}
}
