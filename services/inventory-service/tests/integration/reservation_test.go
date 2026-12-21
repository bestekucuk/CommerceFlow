//go:build integration

package integration

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/testsupport"
)

// Schema ids used in this file: incoming messages are decoded through a static registry,
// replies are encoded with ids resolved by subject.
const (
	reserveID  = 21
	releaseID  = 22
	confirmID  = 23
	cancelID   = 24
	reservedID = 31
	failedID   = 32
	releasedID = 33
)

type sagaFixture struct {
	store        *postgres.Store
	reservations *application.Reservations
	schemas      map[string]string
}

func newSaga(t *testing.T) *sagaFixture {
	t.Helper()
	schemas := map[string]string{}
	for name, rel := range map[string]string{
		"ReserveInventory": "inventory/ReserveInventory.v1.avsc", "ReleaseInventory": "inventory/ReleaseInventory.v1.avsc",
		"OrderConfirmed": "order/OrderConfirmed.v1.avsc", "OrderCancelled": "order/OrderCancelled.v1.avsc", "StockReserved": "inventory/StockReserved.v1.avsc",
		"StockReservationFailed": "inventory/StockReservationFailed.v1.avsc", "StockReleased": "inventory/StockReleased.v1.avsc",
	} {
		s, err := testsupport.Contract(rel)
		if err != nil {
			t.Fatal(err)
		}
		schemas[name] = s
	}
	enc, err := kafka.NewEncoder(testsupport.ContractsDir(), kafka.Published, testsupport.FixedIDs{
		"cf.inventory.events.v1-com.commerceflow.events.inventory.StockReserved":          reservedID,
		"cf.inventory.events.v1-com.commerceflow.events.inventory.StockReservationFailed": failedID,
		"cf.inventory.events.v1-com.commerceflow.events.inventory.StockReleased":          releasedID,
	})
	if err != nil {
		t.Fatal(err)
	}
	store := postgres.NewStore(pool).WithOutbox(enc, time.Now)
	return &sagaFixture{store: store, reservations: application.NewReservations(store, time.Now, 15*time.Minute), schemas: schemas}
}

func (f *sagaFixture) start(t *testing.T) *runningConsumer {
	decoder := kafka.NewDecoder(testsupport.StaticRegistry{
		schemaID: schema, reserveID: f.schemas["ReserveInventory"], releaseID: f.schemas["ReleaseInventory"], confirmID: f.schemas["OrderConfirmed"], cancelID: f.schemas["OrderCancelled"],
	})
	routes := kafka.ReservationRoutes(decoder, f.reservations)
	routes["ProductCreated"] = kafka.ProductCreatedRoute(decoder, application.NewRegisterProduct(f.store))
	return startRoutes(t, routes, []string{kafka.Topic, kafka.CommandsTopic, kafka.OrderTopic})
}

// stocked creates a product with one SKU through ProductCreated and counts onHand items.
func (f *sagaFixture) stocked(t *testing.T, n, onHand int, skus ...string) {
	t.Helper()
	product := uuid(n)
	produceEvent(t, testsupport.ValidEvent(uuid(n+1), product, skus...))
	eventually(t, "stock items", func() bool { return stockItems(t, product) == len(skus) })
	for _, s := range skus {
		v := application.AnyVersion
		if _, err := f.reservations.SetOnHand(context.Background(), s, onHand, &v); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *sagaFixture) send(t *testing.T, topic, eventType string, schemaID int, eventID, orderID string, payload map[string]any) {
	t.Helper()
	aggregate := "order"
	payload["orderId"] = orderID
	value, err := testsupport.EncodeRecord(f.schemas[eventType], schemaID,
		map[string]any{"metadata": testsupport.Meta(eventID, eventType, aggregate, orderID), "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	produceTo(t, topic, orderID, value, eventType, eventID)
}

// reply waits for the outbox reply to a command and decodes it.
func (f *sagaFixture) reply(t *testing.T, orderID, eventType string) map[string]any {
	t.Helper()
	var payload []byte
	eventually(t, eventType+" in outbox", func() bool {
		err := pool.QueryRow(context.Background(),
			`SELECT payload FROM outbox WHERE aggregate_id = $1 AND type = $2 AND topic = 'cf.inventory.events.v1' ORDER BY occurred_at DESC LIMIT 1`,
			orderID, eventType).Scan(&payload)
		return err == nil
	})
	rec, _, err := testsupport.DecodeRecord(f.schemas[eventType], payload)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func stock(t *testing.T, sku string) (onHand, reserved int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT on_hand, reserved FROM stock_item WHERE sku = $1`, sku).Scan(&onHand, &reserved); err != nil {
		t.Fatal(err)
	}
	return
}

func TestSaga_ReserveConfirmAndCompensate(t *testing.T) {
	f := newSaga(t)
	rc := f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 3, sku)

	// order A reserves 2 and is confirmed: stock leaves the count
	orderA := uuid(n + 10)
	f.send(t, kafka.CommandsTopic, "ReserveInventory", reserveID, uuid(n+11), orderA,
		map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": 2}}})
	reserved := f.reply(t, orderA, "StockReserved")
	meta := reserved["metadata"].(map[string]any)
	if meta["causationId"] != uuid(n+11) || meta["correlationId"] != orderA || meta["producer"] != "inventory-service" {
		t.Fatalf("reply metadata: %+v", meta)
	}
	if on, res := stock(t, sku); on != 3 || res != 2 {
		t.Fatalf("after reserve: onHand=%d reserved=%d", on, res)
	}
	f.send(t, kafka.OrderTopic, "OrderConfirmed", confirmID, uuid(n+12), orderA, map[string]any{
		"customerId": nil, "reservationId": reserved["payload"].(map[string]any)["reservationId"], "paymentId": uuid(n + 13),
		"lines": []map[string]any{{"sku": sku, "quantity": 2, "unitPrice": map[string]any{"amountMinor": int64(100), "currency": "TRY"}}},
		"total": map[string]any{"amountMinor": int64(200), "currency": "TRY"},
	})
	eventually(t, "commit", func() bool { on, res := stock(t, sku); return on == 1 && res == 0 })

	// order B wants 2 but only 1 is left: failure reply, nothing reserved
	orderB := uuid(n + 20)
	f.send(t, kafka.CommandsTopic, "ReserveInventory", reserveID, uuid(n+21), orderB,
		map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": 2}}})
	failed := f.reply(t, orderB, "StockReservationFailed")["payload"].(map[string]any)
	if failed["reason"] != "INSUFFICIENT_STOCK" {
		t.Fatalf("failure reply: %+v", failed)
	}

	// order C reserves the last unit and is compensated: the unit comes back
	orderC := uuid(n + 30)
	f.send(t, kafka.CommandsTopic, "ReserveInventory", reserveID, uuid(n+31), orderC,
		map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": 1}}})
	f.reply(t, orderC, "StockReserved")
	f.send(t, kafka.CommandsTopic, "ReleaseInventory", releaseID, uuid(n+32), orderC, map[string]any{"reason": "SAGA_COMPENSATION"})
	released := f.reply(t, orderC, "StockReleased")["payload"].(map[string]any)
	if released["reservationId"] == nil {
		t.Fatalf("release reply without reservation id: %+v", released)
	}
	if on, res := stock(t, sku); on != 1 || res != 0 {
		t.Fatalf("after release: onHand=%d reserved=%d", on, res)
	}
	if rc.count("dlt") != 0 {
		t.Fatal("no message should be dead-lettered")
	}
}

func TestSaga_DuplicateCommandHasOneEffect(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 5, sku)

	order := uuid(n + 10)
	for i := 0; i < 3; i++ { // redelivery of the same command
		f.send(t, kafka.CommandsTopic, "ReserveInventory", reserveID, uuid(n+11), order,
			map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": 2}}})
	}
	f.reply(t, order, "StockReserved")
	time.Sleep(2 * time.Second) // let the duplicates arrive
	if _, res := stock(t, sku); res != 2 {
		t.Fatalf("reserved = %d, want 2", res)
	}
	if got := scalar(t, `SELECT count(*) FROM outbox WHERE aggregate_id = $1`, order); got != 1 {
		t.Fatalf("replies = %d, want 1", got)
	}
}

// Concurrency: many orders compete for the last units; row locks prevent overselling.
func TestReserve_NoOversellUnderConcurrency(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 3, sku)

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			order := uuid(n + 100 + i)
			err := retryConnect(func() error {
				_, err := f.reservations.Reserve(context.Background(), application.ReserveInventory{
					MessageMeta: application.MessageMeta{EventID: uuid(n + 200 + i), EventType: "ReserveInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
					OrderID:     order, Lines: []domain.Line{{SKU: domain.SKU(sku), Quantity: 1}},
				})
				return err
			})
			if err != nil {
				t.Errorf("reserve %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if on, res := stock(t, sku); on != 3 || res != 3 {
		t.Fatalf("onHand=%d reserved=%d, want 3/3", on, res)
	}
	if got := scalar(t, `SELECT count(*) FROM reservation r JOIN reservation_line l ON l.reservation_id = r.id WHERE l.sku = $1`, sku); got != 3 {
		t.Fatalf("reservations = %d, want 3", got)
	}
}

func TestSetOnHand_ConcurrencyAndInvariant(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 2, sku)
	item, err := f.store.StockBySKU(context.Background(), sku)
	if err != nil {
		t.Fatal(err)
	}
	v := item.Version
	if _, err := f.reservations.SetOnHand(context.Background(), sku, 10, &v); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reservations.SetOnHand(context.Background(), sku, 11, &v); err != application.ErrVersionConflict {
		t.Fatalf("stale version: err = %v", err)
	}
	order := uuid(n + 10)
	_, _ = f.reservations.Reserve(context.Background(), application.ReserveInventory{
		MessageMeta: application.MessageMeta{EventID: uuid(n + 11), EventType: "ReserveInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
		OrderID:     order, Lines: []domain.Line{{SKU: domain.SKU(sku), Quantity: 4}},
	})
	anyVersion := application.AnyVersion
	if _, err := f.reservations.SetOnHand(context.Background(), sku, 3, &anyVersion); err == nil {
		t.Fatal("on-hand below reserved must be rejected")
	}
}

func TestExpireDue_ReleasesAbandonedReservationsInTheDatabase(t *testing.T) {
	f := newSaga(t)
	f.start(t)
	n := next()
	sku := testsupport.SKU(n)
	f.stocked(t, n, 4, sku)

	short := application.NewReservations(f.store, time.Now, time.Millisecond)
	order := uuid(n + 10)
	if _, err := short.Reserve(context.Background(), application.ReserveInventory{
		MessageMeta: application.MessageMeta{EventID: uuid(n + 11), EventType: "ReserveInventory", AggregateID: order, SchemaVersion: 1, CorrelationID: order},
		OrderID:     order, Lines: []domain.Line{{SKU: domain.SKU(sku), Quantity: 3}},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	expired, err := short.ExpireDue(context.Background(), 1000)
	if err != nil || expired < 1 {
		t.Fatalf("ExpireDue = %d, %v", expired, err)
	}
	if _, res := stock(t, sku); res != 0 {
		t.Fatalf("reserved = %d after expiry", res)
	}
	payload := f.reply(t, order, "StockReleased")["payload"].(map[string]any)
	if payload["reason"] != "EXPIRED" {
		t.Fatalf("expiry reply: %+v", payload)
	}
}
