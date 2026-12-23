//go:build e2e

package integration

import (
	"net/http"
	"testing"

	"github.com/twmb/franz-go/pkg/sr"
)

var customerURL = env("E2E_CUSTOMER_URL", "http://customer-service:8085")

// TestCustomerRegistersOnFirstSignIn: Keycloak token → customer-service (profile + outbox) →
// Debezium → CustomerRegistered on cf.customer.events.v1, carrying the id and the e-mail only.
func TestCustomerRegistersOnFirstSignIn(t *testing.T) {
	me := customerURL + "/v1/customers/me"
	as := func(suffix string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + clientToken(t, suffix)}
	}
	if code, _, b := call(t, http.MethodPost, me, nil, nil); code != http.StatusUnauthorized {
		t.Errorf("register without a token: %d %v", code, b)
	}

	code, _, profile := call(t, http.MethodPost, me, nil, as("-a"))
	id, _ := profile["id"].(string)
	email, _ := profile["email"].(string)
	if code != http.StatusCreated || id == "" || email == "" {
		t.Fatalf("first sign-in: %d %v", code, profile)
	}
	if code, _, b := call(t, http.MethodPost, me, nil, as("-a")); code != http.StatusOK || b["id"] != id {
		t.Errorf("second sign-in: %d %v", code, b)
	}
	address := map[string]any{"name": "E2E", "line1": "Street 1", "postalCode": "34000", "city": "Istanbul", "country": "TR"}
	if code, _, b := call(t, http.MethodPost, me+"/addresses", address, as("-a")); code != http.StatusCreated {
		t.Errorf("save an address: %d %v", code, b)
	}
	if _, _, b := call(t, http.MethodGet, me, nil, as("-a")); len(b["addresses"].([]any)) != 1 {
		t.Errorf("address book: %v", b)
	}
	if code, _, b := call(t, http.MethodGet, me, nil, as("-b")); code != http.StatusNotFound {
		t.Errorf("another customer: %d %v", code, b)
	}

	reg, err := sr.NewClient(sr.URLs(registryURL))
	if err != nil {
		t.Fatal(err)
	}
	event, _ := awaitReply(t, reg, "cf.customer.events.v1", id, "CustomerRegistered")
	payload, _ := event["payload"].(map[string]any)
	if payload["email"] != email || len(payload) != 2 {
		t.Errorf("event payload has %d fields or another e-mail", len(payload))
	}
}
