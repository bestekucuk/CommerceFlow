//go:build e2e

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

var (
	pricingURL = env("E2E_PRICING_URL", "http://pricing-service:8086")
	orderURL   = env("E2E_ORDER_URL", "http://order-service:8082")
)

func call(t *testing.T, method, url string, body any, headers map[string]string) (int, http.Header, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, resp.Header, out
}

// stockedProduct creates a product with one SKU, counts onHand items and sets its price.
func stockedProduct(t *testing.T, onHand int, priceMinor int64) string {
	t.Helper()
	sku := "MVP-" + strings.ToUpper(randomHex(4))
	code, _, b := call(t, http.MethodPost, productURL+"/v1/products",
		map[string]any{"name": "MVP Shoe", "skus": []map[string]any{{"sku": sku, "name": "Size 42"}}}, staff(t, nil))
	if code != http.StatusCreated {
		t.Fatalf("create product: %d %v", code, b)
	}
	var etag string
	waitFor(t, 60*time.Second, "stock item for "+sku, func() bool {
		_, e, c := getStock(t, sku)
		etag = e
		return c == http.StatusOK
	})
	if code, _, b := call(t, http.MethodPut, inventoryURL+"/v1/stock/"+sku+"/on-hand", map[string]any{"onHand": onHand}, staff(t, map[string]string{"If-Match": etag})); code != http.StatusOK {
		t.Fatalf("set stock: %d %v", code, b)
	}
	if code, _, b := call(t, http.MethodPut, pricingURL+"/v1/prices/"+sku, map[string]any{"amountMinor": priceMinor, "currency": "TRY"}, staff(t, nil)); code != http.StatusCreated {
		t.Fatalf("set price: %d %v", code, b)
	}
	return sku
}

// checkout quotes the basket and places a guest order; returns the order id.
func checkout(t *testing.T, sku string, quantity int, traceparent string) string {
	t.Helper()
	headers := map[string]string{}
	if traceparent != "" {
		headers["traceparent"] = traceparent
	}
	return checkoutAs(t, sku, quantity, headers)
}

// checkoutAs is checkout with extra request headers, e.g. a customer's token.
func checkoutAs(t *testing.T, sku string, quantity int, headers map[string]string) string {
	t.Helper()
	code, _, q := call(t, http.MethodPost, pricingURL+"/v1/quotes", map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": quantity}}}, nil)
	if code != http.StatusCreated {
		t.Fatalf("quote: %d %v", code, q)
	}
	headers["Idempotency-Key"] = "e2e-" + randomHex(8)
	body := map[string]any{"quoteId": q["id"], "email": "ada@example.com",
		"shippingAddress": map[string]any{"name": "Ada Lovelace", "line1": "Istiklal Cad. 1", "city": "Istanbul", "postalCode": "34430", "country": "TR"}}
	code, _, o := call(t, http.MethodPost, orderURL+"/v1/orders", body, headers)
	if code != http.StatusAccepted || o["status"] != "PENDING" {
		t.Fatalf("place order: %d %v", code, o)
	}
	// a retry with the same key returns the same order
	if code, _, again := call(t, http.MethodPost, orderURL+"/v1/orders", body, headers); code != http.StatusAccepted || again["orderId"] != o["orderId"] {
		t.Fatalf("idempotent retry: %d %v", code, again)
	}
	return o["orderId"].(string)
}

func awaitOrder(t *testing.T, id string) map[string]any {
	t.Helper()
	var o map[string]any
	waitFor(t, 90*time.Second, "order "+id+" to finish", func() bool {
		_, _, o = call(t, http.MethodGet, orderURL+"/v1/orders/"+id, nil, nil)
		return o["status"] == "CONFIRMED" || o["status"] == "REJECTED"
	})
	return o
}

// TestOrderSaga_MVP runs the MVP sales flow on the Compose stack with every service real:
// product -> stock count -> price -> quote -> order -> saga (inventory reservation, payment
// authorization) -> CONFIRMED and stock committed; plus the declined-payment and
// out-of-stock paths with their compensation.
func TestOrderSaga_MVP(t *testing.T) {
	t.Run("confirmed", func(t *testing.T) {
		sku := stockedProduct(t, 3, 129_900)
		traceID := randomHex(16)
		id := checkout(t, sku, 2, "00-"+traceID+"-"+randomHex(8)+"-01")
		o := awaitOrder(t, id)
		if o["status"] != "CONFIRMED" {
			t.Fatalf("order: %v", o)
		}
		if total := o["total"].(map[string]any)["amountMinor"]; total != float64(259_800) {
			t.Fatalf("total = %v", total)
		}
		waitFor(t, 30*time.Second, "stock committed", func() bool { v, _, _ := getStock(t, sku); return v.OnHand == 1 && v.Reserved == 0 })
		t.Logf("order %s CONFIRMED, stock committed (onHand 3 -> 1), trace %s", id, traceID)

		// Fulfilment: shipping-service creates the shipment from OrderConfirmed and the fake
		// carrier (FAKE_CARRIER_STEP 10s in Compose, polled every quarter step) moves it
		// CREATED -> DISPATCHED -> DELIVERED, about 2 steps (~20-25s) plus CDC and consumer
		// latency. 90s is roughly three times that and still fails fast when nothing ships.
		var shipment map[string]any
		waitFor(t, 90*time.Second, "shipment of order "+id+" to be DELIVERED", func() bool {
			_, _, got := call(t, http.MethodGet, orderURL+"/v1/orders/"+id, nil, nil)
			shipment, _ = got["shipment"].(map[string]any)
			return shipment != nil && shipment["status"] == "DELIVERED"
		})
		if c, _ := shipment["carrier"].(string); c == "" {
			t.Fatalf("delivered shipment without carrier: %v", shipment)
		}
		if n, _ := shipment["trackingNumber"].(string); n == "" {
			t.Fatalf("delivered shipment without tracking number: %v", shipment)
		}
		t.Logf("order %s shipment %v", id, shipment)

		// one trace across the asynchronous hops
		if !tracing {
			t.Log("trace not checked: E2E_TRACING=off")
			return
		}
		var services []string
		waitFor(t, 60*time.Second, "trace in Tempo", func() bool {
			r, err := http.Get(tempoURL + "/api/traces/" + traceID)
			if err != nil || r.StatusCode != http.StatusOK {
				return false
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			services = services[:0]
			for _, s := range []string{"order-service", "inventory-service", "payment-service", "shipping-service"} {
				if bytes.Contains(b, []byte(fmt.Sprintf("%q", s))) {
					services = append(services, s)
				}
			}
			return len(services) == 4
		})
		t.Logf("trace %s spans %v", traceID, services)
	})

	t.Run("payment declined", func(t *testing.T) {
		sku := stockedProduct(t, 5, 600_000) // 2 x 6 000.00 > fake limit 10 000.00 (ADR-0013)
		o := awaitOrder(t, checkout(t, sku, 2, ""))
		if o["status"] != "REJECTED" || o["rejectionReason"] != "PAYMENT_FAILED" {
			t.Fatalf("order: %v", o)
		}
		if o["shipment"] != nil {
			t.Fatalf("rejected order has a shipment: %v", o)
		}
		waitFor(t, 30*time.Second, "stock released", func() bool { v, _, _ := getStock(t, sku); return v.OnHand == 5 && v.Reserved == 0 })
	})

	t.Run("out of stock", func(t *testing.T) {
		sku := stockedProduct(t, 1, 10_000)
		o := awaitOrder(t, checkout(t, sku, 2, ""))
		if o["status"] != "REJECTED" || o["rejectionReason"] != "OUT_OF_STOCK" {
			t.Fatalf("order: %v", o)
		}
		if o["shipment"] != nil {
			t.Fatalf("rejected order has a shipment: %v", o)
		}
		if v, _, _ := getStock(t, sku); v.OnHand != 1 || v.Reserved != 0 {
			t.Fatalf("stock changed: %+v", v)
		}
	})
}
