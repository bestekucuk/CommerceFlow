//go:build integration

package integration

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/testsupport"
)

// confirmedOrder reserves qty of sku for a new order and commits it (OrderConfirmed handled).
func (f *sagaFixture) confirmedOrder(t *testing.T, n int, sku string, qty int) string {
	t.Helper()
	order := f.reservedOrder(t, n, sku, qty)
	if _, err := f.reservations.Commit(context.Background(), confirmedEvent(n+2, order)); err != nil {
		t.Fatal(err)
	}
	return order
}

// reservedOrder reserves qty of sku for a new order (reservation ACTIVE).
func (f *sagaFixture) reservedOrder(t *testing.T, n int, sku string, qty int) string {
	t.Helper()
	order := uuid(n)
	if _, err := f.reservations.Reserve(context.Background(), application.ReserveInventory{
		MessageMeta: application.MessageMeta{EventID: uuid(n + 1), EventType: "ReserveInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
		OrderID:     order, Lines: []domain.Line{{SKU: domain.SKU(sku), Quantity: qty}},
	}); err != nil {
		t.Fatal(err)
	}
	return order
}

func confirmedEvent(eventN int, order string) application.OrderConfirmed {
	return application.OrderConfirmed{MessageMeta: application.MessageMeta{EventID: uuid(eventN), EventType: "OrderConfirmed", AggregateID: order, SchemaVersion: 1, CorrelationID: order}, OrderID: order}
}

func cancelledEvent(eventN int, order string) application.OrderCancelled {
	return application.OrderCancelled{MessageMeta: application.MessageMeta{EventID: uuid(eventN), EventType: "OrderCancelled", AggregateID: order, SchemaVersion: 1, CorrelationID: order}, OrderID: order}
}

func (f *sagaFixture) sendCancelled(t *testing.T, eventN int, order string) {
	t.Helper()
	f.send(t, kafka.OrderTopic, "OrderCancelled", cancelID, uuid(eventN), order, map[string]any{"reason": "CUSTOMER_REQUEST", "cancelledBy": "CUSTOMER"})
}

// waitHandled waits until the inbox holds the event for the consumer. Records with one key
// stay in order on one partition, so everything sent before it was handled as well.
func waitHandled(t *testing.T, consumer string, eventN int) {
	t.Helper()
	eventually(t, "inbox row of "+uuid(eventN), func() bool {
		return scalar(t, `SELECT count(*) FROM inbox WHERE message_id = $1 AND consumer = $2`, uuid(eventN), consumer) == 1
	})
}

func reservationStatus(t *testing.T, order string) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM reservation WHERE order_id = $1`, order).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func releasedReplies(t *testing.T, order string) int {
	return scalar(t, `SELECT count(*) FROM outbox WHERE aggregate_id = $1 AND type = 'StockReleased'`, order)
}

// Through Kafka: the same event three times, then a second event id for the same order.
// Stock comes back once; the duplicate answers nothing, the new id repeats the answer.
func TestCancel_KafkaDuplicatesReturnStockOnce(t *testing.T) {
	f := newSaga(t)
	rc := f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 3, sku)
	order := f.confirmedOrder(t, n+10, sku, 2)
	if on, res := stock(t, sku); on != 1 || res != 0 || reservationStatus(t, order) != "COMMITTED" {
		t.Fatalf("setup: onHand=%d reserved=%d", on, res)
	}

	for i := 0; i < 3; i++ {
		f.sendCancelled(t, n+20, order)
	}
	f.sendCancelled(t, n+21, order) // same order, new event id
	waitHandled(t, application.ConsumerCancel, n+21)

	if on, res := stock(t, sku); on != 3 || res != 0 {
		t.Fatalf("after cancellation: onHand=%d reserved=%d, want 3/0", on, res)
	}
	if got := reservationStatus(t, order); got != "RELEASED" {
		t.Fatalf("reservation = %s", got)
	}
	if got := scalar(t, `SELECT count(*) FROM inbox WHERE message_id = $1 AND consumer = $2`, uuid(n+20), application.ConsumerCancel); got != 1 {
		t.Fatalf("inbox rows = %d", got)
	}
	if got := releasedReplies(t, order); got != 2 { // first id, then second id; the duplicates answer nothing
		t.Fatalf("StockReleased replies = %d, want 2", got)
	}
	rec := f.reply(t, order, "StockReleased")
	payload := rec["payload"].(map[string]any)
	meta := rec["metadata"].(map[string]any)
	if payload["reason"] != "ORDER_CANCELLED" || payload["reservationId"] == nil || payload["orderId"] != order ||
		meta["causationId"] != uuid(n+21) || meta["correlationId"] != order || meta["producer"] != "inventory-service" {
		t.Fatalf("reply: %+v %+v", payload, meta)
	}
	if got := rc.metrics.Processed.WithLabelValues(kafka.OrderTopic, "dlt"); testutil.ToFloat64(got) != 0 {
		t.Fatal("nothing should be dead-lettered")
	}
}

// Parallel deliveries of the cancellation (same and different event ids): one return.
func TestCancel_ParallelDeliveriesReturnStockOnce(t *testing.T) {
	f := newSaga(t)
	f.start(t) // creates the stock items from ProductCreated
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 5, sku)
	order := f.confirmedOrder(t, n+10, sku, 4)

	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			// four distinct event ids, each delivered by three workers
			if err := retryConnect(func() error {
				_, err := f.reservations.ReturnStock(context.Background(), cancelledEvent(n+20+i%4, order))
				return err
			}); err != nil {
				t.Errorf("worker %d: %v", i, err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if on, res := stock(t, sku); on != 5 || res != 0 {
		t.Fatalf("onHand=%d reserved=%d, want 5/0", on, res)
	}
	if got := reservationStatus(t, order); got != "RELEASED" {
		t.Fatalf("reservation = %s", got)
	}
	if got := releasedReplies(t, order); got != 4 {
		t.Fatalf("replies = %d, want one per distinct event id (4)", got)
	}
}

// OrderCancelled and OrderConfirmed race for an ACTIVE reservation (the confirmation was
// not handled yet): whichever wins, the stock ends up fully available and never twice.
func TestCancel_RacingTheConfirmationNeverLosesOrDoublesStock(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 10, sku)

	var commitWon, cancelWon atomic.Int64 // informational only: who got the lock first is not asserted
	defer func() { t.Logf("commit first: %d, cancellation first: %d", commitWon.Load(), cancelWon.Load()) }()
	for i := 0; i < 10; i++ {
		base := n + 1000*(i+1)
		order := f.reservedOrder(t, base, sku, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if err := retryConnect(func() error {
				out, err := f.reservations.Commit(context.Background(), confirmedEvent(base+2, order))
				if out == application.OutcomeInconsistent {
					cancelWon.Add(1)
				} else if err == nil {
					commitWon.Add(1)
				}
				return err
			}); err != nil {
				t.Errorf("commit: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := retryConnect(func() error {
				_, err := f.reservations.ReturnStock(context.Background(), cancelledEvent(base+3, order))
				return err
			}); err != nil {
				t.Errorf("return: %v", err)
			}
		}()
		close(start)
		wg.Wait()
		if on, res := stock(t, sku); on != 10 || res != 0 {
			t.Fatalf("round %d: onHand=%d reserved=%d, want 10/0", i, on, res)
		}
		if got := reservationStatus(t, order); got != "RELEASED" {
			t.Fatalf("round %d: reservation = %s", i, got)
		}
	}
}

// Through Kafka, cancellation first: the reservation is released and the late OrderConfirmed
// (same topic and key, so after it) takes nothing.
func TestCancel_BeforeConfirmationThenLateConfirmationTakesNothing(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 4, sku)
	order := f.reservedOrder(t, n+10, sku, 3)

	f.sendCancelled(t, n+20, order)
	f.send(t, kafka.OrderTopic, "OrderConfirmed", confirmID, uuid(n+21), order, map[string]any{
		"customerId": nil, "reservationId": uuid(n + 22), "paymentId": uuid(n + 23),
		"lines": []map[string]any{{"sku": sku, "quantity": 3, "unitPrice": map[string]any{"amountMinor": int64(100), "currency": "TRY"}}},
		"total": map[string]any{"amountMinor": int64(300), "currency": "TRY"},
	})
	waitHandled(t, application.ConsumerCommit, n+21)

	if on, res := stock(t, sku); on != 4 || res != 0 {
		t.Fatalf("onHand=%d reserved=%d, want 4/0", on, res)
	}
	if got := reservationStatus(t, order); got != "RELEASED" {
		t.Fatalf("reservation = %s", got)
	}
	if payload := f.reply(t, order, "StockReleased")["payload"].(map[string]any); payload["reason"] != "ORDER_CANCELLED" || payload["reservationId"] == nil {
		t.Fatalf("reply: %+v", payload)
	}
}

// An order that never held stock still gets its answer, and no stock moves.
func TestCancel_WithoutReservationAnswersAndChangesNothing(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 4, sku)
	order := uuid(n + 10)

	f.sendCancelled(t, n+20, order)
	waitHandled(t, application.ConsumerCancel, n+20)

	payload := f.reply(t, order, "StockReleased")["payload"].(map[string]any)
	if payload["reason"] != "ORDER_CANCELLED" || payload["reservationId"] != nil {
		t.Fatalf("reply: %+v", payload)
	}
	if on, res := stock(t, sku); on != 4 || res != 0 {
		t.Fatalf("onHand=%d reserved=%d", on, res)
	}
}

// The other message types are still handled next to OrderCancelled: a confirmed order is
// committed through the consumer, and an unknown type on the same topic is skipped.
func TestCancel_OtherOrderTopicEventsStillHandled(t *testing.T) {
	f := newSaga(t)
	rc := f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 4, sku)
	order := f.reservedOrder(t, n+10, sku, 1)

	produceTo(t, kafka.OrderTopic, order, []byte("ignored"), "OrderShipped", uuid(n+19))
	f.send(t, kafka.OrderTopic, "OrderConfirmed", confirmID, uuid(n+20), order, map[string]any{
		"customerId": nil, "reservationId": uuid(n + 21), "paymentId": uuid(n + 22),
		"lines": []map[string]any{{"sku": sku, "quantity": 1, "unitPrice": map[string]any{"amountMinor": int64(100), "currency": "TRY"}}},
		"total": map[string]any{"amountMinor": int64(100), "currency": "TRY"},
	})
	waitHandled(t, application.ConsumerCommit, n+20)
	if on, res := stock(t, sku); on != 3 || res != 0 || reservationStatus(t, order) != "COMMITTED" {
		t.Fatalf("onHand=%d reserved=%d", on, res)
	}
	if testutil.ToFloat64(rc.metrics.Processed.WithLabelValues(kafka.OrderTopic, "skipped")) < 1 {
		t.Fatal("unknown event type was not skipped")
	}
}

// retryConnect runs fn again, at most twice more, when it failed to connect to PostgreSQL
// (a loaded host); nothing ran then, so repeating the same event id is safe. Every other
// error, deadlocks included, is returned at once.
func retryConnect(fn func() error) error {
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		var ce *pgconn.ConnectError
		if err = fn(); err == nil || !errors.As(err, &ce) {
			return err
		}
	}
	return err
}

func stockVersion(t *testing.T, sku string) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(context.Background(), `SELECT version FROM stock_item WHERE sku = $1`, sku).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The version (the HTTP ETag) rises once for the return and stays for every repeat.
func TestCancel_VersionRisesOnceOnReturn(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 5, sku)
	order := f.confirmedOrder(t, n+10, sku, 2)
	before := stockVersion(t, sku)
	ctx := context.Background()

	if _, err := f.reservations.ReturnStock(ctx, cancelledEvent(n+20, order)); err != nil {
		t.Fatal(err)
	}
	after := stockVersion(t, sku)
	if after != before+1 {
		t.Fatalf("version %d -> %d, want +1", before, after)
	}
	for _, id := range []int{n + 20, n + 21} { // same id (duplicate), new id (repeat)
		if _, err := f.reservations.ReturnStock(ctx, cancelledEvent(id, order)); err != nil {
			t.Fatal(err)
		}
	}
	if got := stockVersion(t, sku); got != after {
		t.Fatalf("version after repeats = %d, want %d", got, after)
	}
}

// Expiry and cancellation of the same ACTIVE reservation in parallel: released once.
func TestCancel_AgainstExpiryReleasesOnce(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 6, sku)
	past := application.NewReservations(f.store, func() time.Time { return time.Now().Add(-time.Hour) }, time.Minute)

	for i := 0; i < 5; i++ {
		base := n + 1000*(i+1)
		order := uuid(base)
		if _, err := past.Reserve(context.Background(), application.ReserveInventory{
			MessageMeta: application.MessageMeta{EventID: uuid(base + 1), EventType: "ReserveInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
			OrderID:     order, Lines: []domain.Line{{SKU: domain.SKU(sku), Quantity: 2}},
		}); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if err := retryConnect(func() error { _, err := f.reservations.ExpireDue(context.Background(), 1000); return err }); err != nil {
				t.Errorf("expire: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := retryConnect(func() error {
				_, err := f.reservations.ReturnStock(context.Background(), cancelledEvent(base+2, order))
				return err
			}); err != nil {
				t.Errorf("return: %v", err)
			}
		}()
		close(start)
		wg.Wait()
		if on, res := stock(t, sku); on != 6 || res != 0 {
			t.Fatalf("round %d: onHand=%d reserved=%d, want 6/0", i, on, res)
		}
		if got := reservationStatus(t, order); got != "RELEASED" {
			t.Fatalf("round %d: reservation = %s", i, got)
		}
	}
}

// A compensation command after the cancellation returns nothing again.
func TestCancel_ThenReleaseInventoryChangesNothing(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 5, sku)
	order := f.confirmedOrder(t, n+10, sku, 3)
	ctx := context.Background()
	if _, err := f.reservations.ReturnStock(ctx, cancelledEvent(n+20, order)); err != nil {
		t.Fatal(err)
	}
	out, err := f.reservations.Release(ctx, application.ReleaseInventory{
		MessageMeta: application.MessageMeta{EventID: uuid(n + 21), EventType: "ReleaseInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
		OrderID:     order, Reason: "SAGA_COMPENSATION"})
	if err != nil || out != application.OutcomeProcessed {
		t.Fatalf("release: %v %v", out, err)
	}
	if on, res := stock(t, sku); on != 5 || res != 0 {
		t.Fatalf("onHand=%d reserved=%d, want 5/0", on, res)
	}
	if got := reservationStatus(t, order); got != "RELEASED" {
		t.Fatalf("reservation = %s", got)
	}
}

// Two orders over the same SKUs, lines given in opposite order, cancelled in parallel:
// stock locks are taken in SKU order, so there is no deadlock and everything comes back.
func TestCancel_OverlappingOrdersInParallel(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	skuA, skuB := testsupport.SKU(n), testsupport.SKU(n+1)
	f.stocked(t, n, 20, skuA, skuB)

	for i := 0; i < 5; i++ {
		base := n + 1000*(i+1)
		orders := [2]string{uuid(base), uuid(base + 10)}
		lines := [2][]domain.Line{
			{{SKU: domain.SKU(skuA), Quantity: 2}, {SKU: domain.SKU(skuB), Quantity: 1}},
			{{SKU: domain.SKU(skuB), Quantity: 3}, {SKU: domain.SKU(skuA), Quantity: 1}},
		}
		for j, o := range orders {
			if _, err := f.reservations.Reserve(context.Background(), application.ReserveInventory{
				MessageMeta: application.MessageMeta{EventID: uuid(base + 1 + 10*j), EventType: "ReserveInventory", AggregateID: o, SchemaVersion: 1, CorrelationID: o},
				OrderID:     o, Lines: lines[j]}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.reservations.Commit(context.Background(), confirmedEvent(base+2+10*j, o)); err != nil {
				t.Fatal(err)
			}
		}
		if on, _ := stock(t, skuA); on != 20-3 {
			t.Fatalf("round %d setup: skuA onHand=%d", i, on)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for j, o := range orders {
			wg.Add(1)
			go func(j int, o string) {
				defer wg.Done()
				<-start
				if err := retryConnect(func() error {
					_, err := f.reservations.ReturnStock(context.Background(), cancelledEvent(base+3+10*j, o))
					return err
				}); err != nil {
					t.Errorf("return %d: %v", j, err)
				}
			}(j, o)
		}
		close(start)
		wg.Wait()
		for _, s := range []string{skuA, skuB} {
			if on, res := stock(t, s); on != 20 || res != 0 {
				t.Fatalf("round %d: %s onHand=%d reserved=%d, want 20/0", i, s, on, res)
			}
		}
		// next round starts from the full count again
	}
}
