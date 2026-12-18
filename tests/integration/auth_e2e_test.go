//go:build e2e

package integration

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
)

var tokenURL = env("E2E_TOKEN_URL", "http://keycloak:8080/realms/commerceflow/protocol/openid-connect/token")

var (
	tokenMu sync.Mutex
	tokens  = map[string]string{}
)

// staffToken returns an access token with every staff role.
func staffToken(t *testing.T) string { return clientToken(t, "") }

// clientToken returns a token of one of the temporary clients that run-e2e.ps1 creates
// (client credentials): "" is staff, "-a" and "-b" are two customers. One token (5 min) each
// covers a whole run.
func clientToken(t *testing.T, suffix string) string {
	t.Helper()
	tokenMu.Lock()
	defer tokenMu.Unlock()
	if tokens[suffix] != "" {
		return tokens[suffix]
	}
	resp, err := http.PostForm(tokenURL, url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {os.Getenv("E2E_CLIENT_ID") + suffix},
		"client_secret": {os.Getenv("E2E_CLIENT_SECRET")},
	})
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	defer resp.Body.Close()
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.AccessToken == "" {
		t.Fatalf("no token (status %d): start the tests with run-e2e.ps1", resp.StatusCode)
	}
	tokens[suffix] = body.AccessToken
	return body.AccessToken
}

// staff returns request headers with the staff token plus the given ones.
func staff(t *testing.T, extra map[string]string) map[string]string {
	t.Helper()
	h := map[string]string{"Authorization": "Bearer " + staffToken(t)}
	for k, v := range extra {
		h[k] = v
	}
	return h
}

// TestAccessControl checks on the running stack, with tokens of the real Keycloak, that no
// service changes data or lists orders for an anonymous caller, and that a customer's order
// is invisible to others.
func TestAccessControl(t *testing.T) {
	writes := []struct {
		method, url string
		body        any
	}{
		{http.MethodPost, productURL + "/v1/products", map[string]any{"name": "x", "skus": []map[string]any{{"sku": "NOPE-1", "name": "x"}}}},
		{http.MethodPut, pricingURL + "/v1/prices/NOPE-1", map[string]any{"amountMinor": 1, "currency": "TRY"}},
		{http.MethodPut, inventoryURL + "/v1/stock/NOPE-1/on-hand", map[string]any{"onHand": 1}},
		{http.MethodGet, orderURL + "/v1/orders", nil},
	}
	tampered := staffToken(t)
	tampered = tampered[:len(tampered)-8] + "AAAAAAAA"
	for _, w := range writes {
		if code, _, b := call(t, w.method, w.url, w.body, nil); code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: %d %v", w.method, w.url, code, b)
		}
		if code, _, b := call(t, w.method, w.url, w.body, map[string]string{"Authorization": "Bearer " + tampered}); code != http.StatusUnauthorized {
			t.Errorf("%s %s with a tampered token: %d %v", w.method, w.url, code, b)
		}
	}

	customer := func(suffix string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + clientToken(t, suffix)}
	}
	for _, w := range writes[:3] {
		if code, _, b := call(t, w.method, w.url, w.body, customer("-a")); code != http.StatusForbidden {
			t.Errorf("%s %s as a customer: %d %v", w.method, w.url, code, b)
		}
	}

	id := checkoutAs(t, stockedProduct(t, 1, 10_000), 1, customer("-a"))
	one := orderURL + "/v1/orders/" + id
	for _, r := range []struct {
		who     string
		headers map[string]string
		want    int
	}{
		{"owner", customer("-a"), http.StatusOK},
		{"another customer", customer("-b"), http.StatusNotFound},
		{"nobody signed in", nil, http.StatusNotFound},
		{"order-admin", staff(t, nil), http.StatusOK},
	} {
		if code, _, b := call(t, http.MethodGet, one, nil, r.headers); code != r.want {
			t.Errorf("order read by %s: %d %v, want %d", r.who, code, b, r.want)
		}
	}
	for suffix, want := range map[string]int{"-a": 1, "-b": 0} {
		code, _, b := call(t, http.MethodGet, orderURL+"/v1/orders", nil, customer(suffix))
		if items, _ := b["items"].([]any); code != http.StatusOK || len(items) != want {
			t.Errorf("own orders of customer %s: %d %v, want %d", suffix, code, b, want)
		}
	}
}
