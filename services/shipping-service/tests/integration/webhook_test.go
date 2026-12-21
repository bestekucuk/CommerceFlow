//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/carrier"
	transporthttp "github.com/commerceflow/commerceflow/services/shipping-service/internal/transport/http"
)

var webhookSecret = strings.Repeat("w", 40) // built, not written out

// newShipment confirms a new order and returns its id and tracking number.
func newShipment(t *testing.T, uc *application.Shipping) (orderID, tracking string) {
	t.Helper()
	orderID = uuid(next())
	if _, err := uc.CreateShipment(context.Background(), confirmed(uuid(next()), orderID, []domain.Line{{SKU: "SKU-A", Quantity: 1}})); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(context.Background(), `SELECT tracking_number FROM shipment WHERE order_id = $1`, orderID).Scan(&tracking); err != nil {
		t.Fatal(err)
	}
	return orderID, tracking
}

func post(t *testing.T, url, body, signature string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/v1/carrier-events", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if signature != "" {
		req.Header.Set("X-Carrier-Signature", signature)
	}
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func signed(t *testing.T, url, body string) int {
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write([]byte(body))
	return post(t, url, body, "sha256="+hex.EncodeToString(mac.Sum(nil)))
}

func carrierBody(eventID, tracking, status string) string {
	return fmt.Sprintf(`{"eventId":%q,"trackingNumber":%q,"status":%q,"occurredAt":%q}`,
		eventID, tracking, status, time.Now().UTC().Format(time.RFC3339))
}

// The same webhook eight times in parallel publishes ShipmentDispatched once. Then DELIVERED
// publishes ShipmentDelivered once, and a late DISPATCHED changes nothing.
func TestWebhookPublishesOnceAndOnlyForward(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	srv := httptest.NewServer(transporthttp.NewRouter(pool, transporthttp.Options{Tracker: uc, WebhookSecret: webhookSecret}))
	defer srv.Close()
	order, tracking := newShipment(t, uc)

	dispatched := carrierBody(uuid(next()), tracking, "DISPATCHED")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := signed(t, srv.URL, dispatched); code != http.StatusNoContent {
				t.Errorf("code = %d, want 204", code)
			}
		}()
	}
	wg.Wait()
	if n := outboxOf(t, order, "ShipmentDispatched"); n != 1 {
		t.Fatalf("ShipmentDispatched rows = %d, want 1", n)
	}

	if code := signed(t, srv.URL, carrierBody(uuid(next()), tracking, "DELIVERED")); code != http.StatusNoContent {
		t.Fatalf("delivered code = %d", code)
	}
	if code := signed(t, srv.URL, carrierBody(uuid(next()), tracking, "DISPATCHED")); code != http.StatusNoContent {
		t.Fatalf("late dispatched code = %d", code)
	}
	if outboxOf(t, order, "ShipmentDispatched") != 1 || outboxOf(t, order, "ShipmentDelivered") != 1 ||
		outboxOf(t, order, "ShipmentCreated") != 1 || statusOf(t, order) != "DELIVERED" {
		t.Fatalf("created=%d dispatched=%d delivered=%d status=%s", outboxOf(t, order, "ShipmentCreated"),
			outboxOf(t, order, "ShipmentDispatched"), outboxOf(t, order, "ShipmentDelivered"), statusOf(t, order))
	}
	// the webhook joined the caller's trace, and the events kept it
	for _, typ := range []string{"ShipmentDispatched", "ShipmentDelivered"} {
		if tp := traceParentOf(t, order, typ); !strings.HasPrefix(tp, "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
			t.Errorf("%s trace_parent = %q", typ, tp)
		}
	}
}

// An unsigned call is refused, and an unknown tracking number leaves no inbox row, so the
// carrier's resend works once the shipment exists.
func TestWebhookRefusesAndLeavesNoTraceForUnknownTracking(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	srv := httptest.NewServer(transporthttp.NewRouter(pool, transporthttp.Options{Tracker: uc, WebhookSecret: webhookSecret}))
	defer srv.Close()

	eventID := uuid(next())
	body := carrierBody(eventID, "NO-SUCH-NUMBER", "DISPATCHED")
	if code := post(t, srv.URL, body, ""); code != http.StatusUnauthorized {
		t.Fatalf("unsigned code = %d, want 401", code)
	}
	if code := signed(t, srv.URL, body); code != http.StatusNotFound {
		t.Fatalf("unknown number code = %d, want 404", code)
	}
	if n := count(t, `SELECT count(*) FROM inbox WHERE message_id = $1`, eventID); n != 0 {
		t.Fatalf("inbox rows = %d, want 0", n)
	}
}

// The simulator takes a shipment to DELIVERED, each event once, and stops with its context.
func TestSimulatorDeliversEachEventOnce(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	order, _ := newShipment(t, uc)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { carrier.Fake{}.Simulate(ctx, 200*time.Millisecond, store, uc); close(done) }()

	eventually(t, "delivery", func() bool { return statusOf(t, order) == "DELIVERED" })
	time.Sleep(time.Second) // further ticks must change nothing
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the simulator did not stop with its context")
	}
	if outboxOf(t, order, "ShipmentCreated") != 1 || outboxOf(t, order, "ShipmentDispatched") != 1 || outboxOf(t, order, "ShipmentDelivered") != 1 {
		t.Fatalf("created=%d dispatched=%d delivered=%d", outboxOf(t, order, "ShipmentCreated"),
			outboxOf(t, order, "ShipmentDispatched"), outboxOf(t, order, "ShipmentDelivered"))
	}
	// the simulator starts a span per update, so its events carry a trace
	for _, typ := range []string{"ShipmentDispatched", "ShipmentDelivered"} {
		if tp := traceParentOf(t, order, typ); !strings.HasPrefix(tp, "00-") {
			t.Errorf("%s trace_parent = %q, want a trace", typ, tp)
		}
	}
}

// The webhook and the simulator report the same parcel at the same time: whichever wins, each
// event is published once and the status ends DELIVERED.
func TestWebhookRacingTheSimulator(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	srv := httptest.NewServer(transporthttp.NewRouter(pool, transporthttp.Options{Tracker: uc, WebhookSecret: webhookSecret}))
	defer srv.Close()
	order, tracking := newShipment(t, uc)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { carrier.Fake{}.Simulate(ctx, 100*time.Millisecond, store, uc); close(done) }()
	var wg sync.WaitGroup
	for _, status := range []string{"DISPATCHED", "DELIVERED"} {
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(rand.Intn(300)) * time.Millisecond)
				if code := signed(t, srv.URL, carrierBody(uuid(next()), tracking, status)); code != http.StatusNoContent {
					t.Errorf("%s code = %d", status, code)
				}
			}()
		}
	}
	wg.Wait()
	eventually(t, "delivery", func() bool { return statusOf(t, order) == "DELIVERED" })
	cancel()
	<-done
	if outboxOf(t, order, "ShipmentCreated") != 1 || outboxOf(t, order, "ShipmentDispatched") != 1 || outboxOf(t, order, "ShipmentDelivered") != 1 {
		t.Fatalf("created=%d dispatched=%d delivered=%d", outboxOf(t, order, "ShipmentCreated"),
			outboxOf(t, order, "ShipmentDispatched"), outboxOf(t, order, "ShipmentDelivered"))
	}
}
