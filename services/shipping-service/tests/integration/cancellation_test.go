//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/carrier"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/testsupport"
	transporthttp "github.com/commerceflow/commerceflow/services/shipping-service/internal/transport/http"
)

func cancelRequest(t *testing.T, eventID, orderID string) []byte {
	t.Helper()
	v, err := testsupport.EncodeRecord(cancelSchema, cancelSchemaID, testsupport.OrderCancellationRequested(eventID, orderID))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func cancelEvent(eventID, orderID string) application.OrderCancellationRequested {
	return application.OrderCancellationRequested{
		Meta:    application.Meta{EventID: eventID, EventType: "OrderCancellationRequested", AggregateID: orderID, CorrelationID: orderID, SchemaVersion: 1},
		OrderID: orderID,
	}
}

func produceCancel(t *testing.T, orderID, eventID string) {
	t.Helper()
	produce(t, orderID, cancelRequest(t, eventID, orderID), "OrderCancellationRequested", eventID)
}

// shipmentCancelled decodes the ShipmentCancelled rows of an order with the contract.
func shipmentCancelled(t *testing.T, orderID string) []map[string]any {
	t.Helper()
	schema, err := testsupport.Contract("shipment/ShipmentCancelled.v1.avsc")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(context.Background(), "SELECT payload FROM outbox WHERE aggregate_id = $1 AND type = 'ShipmentCancelled' ORDER BY occurred_at, id", orderID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			t.Fatal(err)
		}
		rec, _, err := testsupport.DecodeRecord(schema, payload)
		if err != nil {
			t.Fatalf("ShipmentCancelled does not decode with the contract: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

// Cancelled before dispatch: the shipment is CANCELLED, ShipmentCancelled names it, nothing is
// dispatched, and a carrier message for it afterwards changes nothing (204).
func TestCancelBeforeDispatch(t *testing.T) {
	rc := startConsumer(t, carrier.Fake{})
	order, confirmID, cancelID := uuid(next()), uuid(next()), uuid(next())
	produce(t, order, orderConfirmed(t, confirmID, order), "OrderConfirmed", confirmID)
	produceCancel(t, order, cancelID)
	eventually(t, "both records handled", func() bool { return rc.count("processed") == 2 })

	if statusOf(t, order) != "CANCELLED" || outboxOf(t, order, "ShipmentCreated") != 1 || outboxOf(t, order, "ShipmentDispatched") != 0 {
		t.Fatalf("status=%s created=%d dispatched=%d", statusOf(t, order), outboxOf(t, order, "ShipmentCreated"), outboxOf(t, order, "ShipmentDispatched"))
	}
	events := shipmentCancelled(t, order)
	if len(events) != 1 {
		t.Fatalf("ShipmentCancelled rows = %d, want 1", len(events))
	}
	body, meta := events[0]["payload"].(map[string]any), events[0]["metadata"].(map[string]any)
	if body["orderId"] != order || body["shipmentId"] != application.DerivedID("shipment:"+order) ||
		meta["aggregateId"] != order || meta["causationId"] != cancelID || meta["producer"] != "shipping-service" {
		t.Fatalf("event = %v", events[0])
	}

	// the carrier reports a dispatch of the cancelled shipment: accepted, without effect
	uc := application.New(store, carrier.Fake{}, time.Now)
	srv := httptest.NewServer(transporthttp.NewRouter(pool, transporthttp.Options{Tracker: uc, WebhookSecret: webhookSecret}))
	defer srv.Close()
	var tracking string
	if err := pool.QueryRow(context.Background(), "SELECT tracking_number FROM shipment WHERE order_id = $1", order).Scan(&tracking); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"DISPATCHED", "DELIVERED"} {
		eventID := uuid(next())
		if code := signed(t, srv.URL, carrierBody(eventID, tracking, status)); code != http.StatusNoContent {
			t.Fatalf("%s code = %d, want 204", status, code)
		}
		if count(t, "SELECT count(*) FROM inbox WHERE message_id = $1", eventID) != 0 {
			t.Fatal("a message for a cancelled shipment must leave no inbox row")
		}
	}
	if statusOf(t, order) != "CANCELLED" || outboxOf(t, order, "ShipmentDispatched") != 0 || outboxOf(t, order, "ShipmentDelivered") != 0 {
		t.Fatal("a cancelled shipment must stay cancelled and publish nothing more")
	}
}

// Too late: once the parcel left, the request changes nothing and sends nothing.
func TestCancelAfterDispatch(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	order, tracking := newShipment(t, uc)
	if _, err := uc.Track(context.Background(), application.CarrierUpdate{EventID: uuid(next()), TrackingNumber: tracking, Status: domain.Dispatched, OccurredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rc := startConsumer(t, carrier.Fake{})
	produceCancel(t, order, uuid(next()))
	eventually(t, "the request handled", func() bool { return rc.count("too_late") == 1 })

	if statusOf(t, order) != "DISPATCHED" || outboxOf(t, order, "ShipmentCancelled") != 0 || outboxOf(t, order, "ShipmentDispatched") != 1 {
		t.Fatalf("status=%s cancelled=%d dispatched=%d", statusOf(t, order), outboxOf(t, order, "ShipmentCancelled"), outboxOf(t, order, "ShipmentDispatched"))
	}
	if n := count(t, "SELECT count(*) FROM cancelled_order WHERE order_id = $1", order); n != 0 {
		t.Fatalf("a request that came too late left %d marker rows, want none", n)
	}
}

// The request comes before OrderConfirmed was handled: it is remembered, ShipmentCancelled has
// no shipment id, and the OrderConfirmed that follows ships nothing.
func TestCancellationBeforeOrderConfirmed(t *testing.T) {
	booker := &countingCarrier{}
	rc := startConsumer(t, booker)
	order, cancelID, confirmID := uuid(next()), uuid(next()), uuid(next())
	produceCancel(t, order, cancelID)
	produce(t, order, orderConfirmed(t, confirmID, order), "OrderConfirmed", confirmID)
	eventually(t, "both records handled", func() bool { return rc.count("processed") == 1 && rc.count("cancelled") == 1 })

	if shipmentsOf(t, order) != 0 || outboxOf(t, order, "ShipmentCreated") != 0 {
		t.Fatal("a cancelled order must not get a shipment")
	}
	if n := booker.books.Load(); n != 0 {
		t.Fatalf("the carrier was booked %d times for a cancelled order", n)
	}
	events := shipmentCancelled(t, order)
	if len(events) != 1 || events[0]["payload"].(map[string]any)["shipmentId"] != nil {
		t.Fatalf("events = %v, want one ShipmentCancelled without a shipment id", events)
	}
}

// The same request three times, then once more under a new event id: one shipment, CANCELLED.
// The same id is a duplicate; a new id repeats the answer (two ShipmentCancelled in all, both
// naming the same shipment).
func TestRepeatedCancellationRequests(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	order, _ := newShipment(t, uc)
	rc := startConsumer(t, carrier.Fake{})
	first, second := uuid(next()), uuid(next())
	for range 3 {
		produceCancel(t, order, first)
	}
	produceCancel(t, order, second)
	eventually(t, "all four handled", func() bool { return rc.count("processed")+rc.count("duplicate") == 4 })

	if rc.count("processed") != 2 || rc.count("duplicate") != 2 {
		t.Fatalf("processed=%v duplicate=%v, want 2 and 2", rc.count("processed"), rc.count("duplicate"))
	}
	events := shipmentCancelled(t, order)
	if len(events) != 2 || shipmentsOf(t, order) != 1 || statusOf(t, order) != "CANCELLED" ||
		events[0]["payload"].(map[string]any)["shipmentId"] != events[1]["payload"].(map[string]any)["shipmentId"] {
		t.Fatalf("events=%v shipments=%d status=%s", events, shipmentsOf(t, order), statusOf(t, order))
	}
}

// Cancelling and dispatching at the same moment: whichever takes the shipment row first wins,
// and exactly one of ShipmentCancelled and ShipmentDispatched exists afterwards.
func TestCancelAndDispatchInParallel(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	// Without a pause the dispatch usually wins (cancelling does more work first). Pausing one
	// side by 3 ms in turns lets each side win in some rounds.
	pause := func(round, side int) {
		if round%3 == side {
			time.Sleep(3 * time.Millisecond)
		}
	}
	cancelledWins, dispatchedWins := 0, 0
	for round := range 45 {
		order, tracking := newShipment(t, uc)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			pause(round, 1)
			if _, err := uc.CancelShipment(context.Background(), cancelEvent(uuid(next()), order)); err != nil {
				t.Errorf("round %d cancel: %v", round, err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			pause(round, 2)
			if _, err := uc.Track(context.Background(), application.CarrierUpdate{EventID: uuid(next()), TrackingNumber: tracking, Status: domain.Dispatched, OccurredAt: time.Now()}); err != nil {
				t.Errorf("round %d track: %v", round, err)
			}
		}()
		close(start)
		wg.Wait()

		cancelled, dispatched := outboxOf(t, order, "ShipmentCancelled"), outboxOf(t, order, "ShipmentDispatched")
		status := statusOf(t, order)
		switch {
		case cancelled == 1 && dispatched == 0 && status == "CANCELLED":
			cancelledWins++
		case cancelled == 0 && dispatched == 1 && status == "DISPATCHED":
			dispatchedWins++
		default:
			t.Fatalf("round %d: cancelled=%d dispatched=%d status=%s, want exactly one of the two", round, cancelled, dispatched, status)
		}
	}
	// Only the invariant is asserted. Who wins depends on the machine; the deterministic
	// lock tests below force the waiting.
	t.Logf("cancellation won %d of 45 rounds, dispatch %d", cancelledWins, dispatchedWins)
}

// OrderConfirmed and the cancellation request handled at the same moment (a rebalance overlap):
// never a live shipment for a cancelled order, and exactly one ShipmentCancelled.
func TestCreateAndCancelInParallel(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	for round := range 40 {
		order := uuid(next())
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if _, err := uc.CreateShipment(context.Background(), confirmed(uuid(next()), order, []domain.Line{{SKU: "SKU-A", Quantity: 1}})); err != nil {
				t.Errorf("round %d create: %v", round, err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if _, err := uc.CancelShipment(context.Background(), cancelEvent(uuid(next()), order)); err != nil {
				t.Errorf("round %d cancel: %v", round, err)
			}
		}()
		close(start)
		wg.Wait()

		checkCreateCancelState(t, order)
	}
}

// checkCreateCancelState: after OrderConfirmed and the cancellation request were both handled,
// exactly one ShipmentCancelled exists, and the order has either no shipment at all or one that
// is CANCELLED, never a live one.
func checkCreateCancelState(t *testing.T, order string) {
	t.Helper()
	if outboxOf(t, order, "ShipmentCancelled") != 1 {
		t.Fatalf("ShipmentCancelled rows = %d, want 1", outboxOf(t, order, "ShipmentCancelled"))
	}
	switch shipments := shipmentsOf(t, order); {
	case shipments == 0 && outboxOf(t, order, "ShipmentCreated") == 0:
	case shipments == 1 && outboxOf(t, order, "ShipmentCreated") == 1 && statusOf(t, order) == "CANCELLED":
	default:
		t.Fatalf("shipments=%d created=%d", shipments, outboxOf(t, order, "ShipmentCreated"))
	}
}

// waitForWaiters waits until n sessions wait for a lock of one of the kinds, or fails.
func waitForWaiters(t *testing.T, n int, locktypes ...string) {
	t.Helper()
	eventually(t, "sessions waiting for a lock", func() bool {
		return count(t, "SELECT count(*) FROM pg_locks WHERE NOT granted AND locktype = ANY($1)", locktypes) == n
	})
}

// finished collects what the goroutines report, failing if one is still running after the
// limit. started is how many there are.
func finished(t *testing.T, done <-chan error, started int) {
	t.Helper()
	for range started {
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a use case did not finish after the lock was released")
		}
	}
}

// Creating and cancelling both wait for the advisory lock of the order. With it held in another
// transaction, both are seen waiting, and neither has finished; after the release the end state
// is consistent whichever of them goes first.
func TestCreateAndCancelWaitForTheOrderLock(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	ctx := context.Background()
	order := uuid(next())
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", order); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)
	go func() {
		_, err := uc.CreateShipment(ctx, confirmed(uuid(next()), order, []domain.Line{{SKU: "SKU-A", Quantity: 1}}))
		done <- err
	}()
	go func() {
		_, err := uc.CancelShipment(ctx, cancelEvent(uuid(next()), order))
		done <- err
	}()
	waitForWaiters(t, 2, "advisory")
	select {
	case err := <-done:
		t.Fatalf("a use case finished while the order lock was held (err %v)", err)
	default:
	}
	if shipmentsOf(t, order) != 0 || outboxOf(t, order, "ShipmentCancelled") != 0 {
		t.Fatal("nothing may be written while the order lock is held")
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	finished(t, done, 2)
	checkCreateCancelState(t, order)
}

// Cancelling and dispatching both wait for the shipment row. With it held in another
// transaction, both are seen waiting; after the release exactly one of the two events exists.
func TestCancelAndDispatchWaitForTheShipmentRow(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	ctx := context.Background()
	order, tracking := newShipment(t, uc)
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, "SELECT id FROM shipment WHERE order_id = $1 FOR UPDATE", order); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)
	go func() {
		_, err := uc.CancelShipment(ctx, cancelEvent(uuid(next()), order))
		done <- err
	}()
	go func() {
		_, err := uc.Track(ctx, application.CarrierUpdate{EventID: uuid(next()), TrackingNumber: tracking, Status: domain.Dispatched, OccurredAt: time.Now()})
		done <- err
	}()
	// the first waits for the row's transaction, the second for the row's tuple lock
	waitForWaiters(t, 2, "transactionid", "tuple")
	select {
	case err := <-done:
		t.Fatalf("a use case finished while the row was locked (err %v)", err)
	default:
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	finished(t, done, 2)

	cancelled, dispatched, status := outboxOf(t, order, "ShipmentCancelled"), outboxOf(t, order, "ShipmentDispatched"), statusOf(t, order)
	if !(cancelled == 1 && dispatched == 0 && status == "CANCELLED") && !(cancelled == 0 && dispatched == 1 && status == "DISPATCHED") {
		t.Fatalf("cancelled=%d dispatched=%d status=%s, want exactly one of the two", cancelled, dispatched, status)
	}
}

// countingCarrier counts bookings.
type countingCarrier struct{ books atomic.Int32 }

func (c *countingCarrier) Book(ctx context.Context, id string) (domain.Booking, error) {
	c.books.Add(1)
	return carrier.Fake{}.Book(ctx, id)
}

func (*countingCarrier) CancelBooking(context.Context, string) error { return nil }

// More cancelled shipments than one batch of the simulator (100) must not stop it for others.
func TestCancelledShipmentsDoNotBlockTheSimulator(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	for range 105 {
		order := uuid(next())
		if _, err := uc.CreateShipment(context.Background(), confirmed(uuid(next()), order, []domain.Line{{SKU: "SKU-A", Quantity: 1}})); err != nil {
			t.Fatal(err)
		}
		if _, err := uc.CancelShipment(context.Background(), cancelEvent(uuid(next()), order)); err != nil {
			t.Fatal(err)
		}
	}
	open, err := store.OpenShipments(context.Background(), time.Now().Add(time.Hour), 100_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range open {
		if s.Status == domain.Cancelled {
			t.Fatalf("shipment %s is cancelled and listed as open", s.ID)
		}
	}
	order, _ := newShipment(t, uc) // created after all the cancelled ones

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { carrier.Fake{}.Simulate(ctx, 100*time.Millisecond, store, uc); close(done) }()
	eventually(t, "the new shipment delivered", func() bool { return statusOf(t, order) == "DELIVERED" })
	cancel()
	<-done
}
