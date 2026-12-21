//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/carrier"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/testsupport"
)

type runningConsumer struct {
	metrics *kafka.Metrics
	cancel  context.CancelFunc
	done    chan error
}

// startConsumer runs a consumer of the order topic until the test ends.
func startConsumer(t *testing.T, c application.Carrier) *runningConsumer {
	t.Helper()
	routes := kafka.OrderRoutes(kafka.NewDecoder(testsupport.StaticRegistry{orderSchemaID: orderSchema, cancelSchemaID: cancelSchema}), application.New(store, c, time.Now))
	metrics := kafka.NewMetrics(prometheus.NewRegistry())
	cons, err := kafka.NewConsumer(kafka.Config{Brokers: brokers, InitialBackoff: 100 * time.Millisecond, MaxBackoff: 400 * time.Millisecond},
		routes, metrics, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rc := &runningConsumer{metrics: metrics, cancel: cancel, done: make(chan error, 1)}
	go func() { rc.done <- cons.Run(ctx) }()
	t.Cleanup(func() {
		rc.cancel()
		select {
		case err := <-rc.done:
			if err != nil {
				t.Errorf("consumer returned error: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("consumer did not shut down within 30s")
		}
	})
	return rc
}

func (rc *runningConsumer) count(outcome string) float64 {
	return testutil.ToFloat64(rc.metrics.Processed.WithLabelValues(kafka.OrderTopic, outcome))
}

func produce(t *testing.T, key string, value []byte, eventType, id string) *kgo.Record {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	rec := &kgo.Record{Topic: kafka.OrderTopic, Key: []byte(key), Value: value, Headers: []kgo.RecordHeader{
		{Key: "id", Value: []byte(id)}, {Key: "eventType", Value: []byte(eventType)},
		{Key: "traceparent", Value: []byte("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")},
	}}
	if err := cl.ProduceSync(context.Background(), rec).FirstErr(); err != nil {
		t.Fatal(err)
	}
	return rec // Partition and Offset are filled in
}

func orderConfirmed(t *testing.T, eventID, orderID string) []byte {
	t.Helper()
	v, err := testsupport.EncodeRecord(orderSchema, orderSchemaID, testsupport.OrderConfirmed(eventID, orderID,
		testsupport.Line{SKU: "SKU-A", Quantity: 2}, testsupport.Line{SKU: "SKU-B", Quantity: 1}))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The same event three times, and a second event id for the same order: one shipment and
// one ShipmentCreated that decodes with the contract.
func TestOrderConfirmedCreatesOneShipmentPerOrder(t *testing.T) {
	rc := startConsumer(t, carrier.Fake{})
	order, first, second := uuid(next()), uuid(next()), uuid(next())

	for range 3 {
		produce(t, order, orderConfirmed(t, first, order), "OrderConfirmed", first)
	}
	produce(t, order, orderConfirmed(t, second, order), "OrderConfirmed", second)

	eventually(t, "all four records handled", func() bool { return rc.count("processed")+rc.count("duplicate") == 4 })
	if rc.count("processed") != 1 || rc.count("duplicate") != 3 {
		t.Fatalf("processed=%v duplicate=%v, want 1 and 3", rc.count("processed"), rc.count("duplicate"))
	}
	if n := shipmentsOf(t, order); n != 1 {
		t.Fatalf("shipments = %d, want 1", n)
	}
	if n := count(t, `SELECT count(*) FROM shipment_line l JOIN shipment s ON s.id = l.shipment_id WHERE s.order_id = $1`, order); n != 2 {
		t.Fatalf("lines = %d, want 2", n)
	}
	if n := outboxOf(t, order, "ShipmentCreated"); n != 1 {
		t.Fatalf("ShipmentCreated rows = %d, want 1", n)
	}

	var payload []byte
	var topic, aggregateType string
	var traceParent *string
	if err := pool.QueryRow(context.Background(),
		`SELECT payload, topic, aggregate_type, trace_parent FROM outbox WHERE aggregate_id = $1`, order).
		Scan(&payload, &topic, &aggregateType, &traceParent); err != nil {
		t.Fatal(err)
	}
	if topic != application.EventsTopic || aggregateType != "shipment" {
		t.Errorf("topic=%s aggregate_type=%s", topic, aggregateType)
	}
	if traceParent == nil || !strings.HasPrefix(*traceParent, "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
		t.Errorf("trace_parent = %v, want the trace of the incoming record", traceParent)
	}
	schema, err := testsupport.Contract("shipment/ShipmentCreated.v1.avsc")
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := testsupport.DecodeRecord(schema, payload)
	if err != nil {
		t.Fatalf("payload does not decode with the contract: %v", err)
	}
	body, meta := rec["payload"].(map[string]any), rec["metadata"].(map[string]any)
	if body["orderId"] != order || body["shipmentId"] != application.DerivedID("shipment:"+order) ||
		body["carrier"] != "Fake Carrier" || body["trackingNumber"] == nil ||
		meta["aggregateId"] != order || meta["causationId"] != first || meta["producer"] != "shipping-service" {
		t.Fatalf("event = %v", rec)
	}
}

// A tracking number that belongs to another order can never clear: it is permanent
// (dead letter, not a retry loop, not a duplicate), and nothing is written.
func TestTrackingNumberOfAnotherOrderIsPermanent(t *testing.T) {
	same := fixedCarrier{domain.Booking{Carrier: "Fake Carrier", TrackingNumber: "CLASH-" + uuid(next())}}
	uc := application.New(store, same, time.Now)
	a, b := uuid(next()), uuid(next())
	lines := []domain.Line{{SKU: "SKU-A", Quantity: 1}}

	if out, err := uc.CreateShipment(context.Background(), confirmed(uuid(next()), a, lines)); err != nil || out != application.Processed {
		t.Fatalf("first order: %v %v", out, err)
	}
	eventB := uuid(next())
	_, err := uc.CreateShipment(context.Background(), confirmed(eventB, b, lines))
	if !errors.Is(err, application.ErrInternal) {
		t.Fatalf("err = %v, want a permanent error", err)
	}
	if shipmentsOf(t, b) != 0 || outboxOf(t, b, "ShipmentCreated") != 0 ||
		count(t, `SELECT count(*) FROM inbox WHERE message_id = $1`, eventB) != 0 {
		t.Fatal("the failed message must leave nothing behind")
	}
}

// OrderCreated and OrderCancelled are not handled: skipped and committed, with no effect.
func TestOtherOrderEventsAreSkipped(t *testing.T) {
	rc := startConsumer(t, carrier.Fake{})
	order := uuid(next())
	produce(t, order, []byte("not even avro"), "OrderCreated", uuid(next()))
	produce(t, order, []byte("not even avro"), "OrderCancelled", uuid(next()))
	confirmedID := uuid(next())
	produce(t, order, orderConfirmed(t, confirmedID, order), "OrderConfirmed", confirmedID)

	eventually(t, "records handled", func() bool { return rc.count("skipped") == 2 && rc.count("processed") == 1 })
	if rc.count("dlt") != 0 || shipmentsOf(t, order) != 1 {
		t.Fatalf("dlt=%v shipments=%d", rc.count("dlt"), shipmentsOf(t, order))
	}
}

// A message that can never be handled goes to the dead-letter topic, and the record after it
// (same key, so same partition) is still processed. Both offsets end up committed.
func TestPoisonMessageGoesToDeadLetterTopic(t *testing.T) {
	rc := startConsumer(t, carrier.Fake{})
	order := uuid(next())
	poisonID := uuid(next())
	poison := produce(t, order, []byte("not avro"), "OrderConfirmed", poisonID)
	okID := uuid(next())
	ok := produce(t, order, orderConfirmed(t, okID, order), "OrderConfirmed", okID)
	if poison.Partition != ok.Partition || ok.Offset != poison.Offset+1 {
		t.Fatalf("records are not consecutive on one partition: %d/%d and %d/%d", poison.Partition, poison.Offset, ok.Partition, ok.Offset)
	}

	eventually(t, "both records handled", func() bool { return rc.count("dlt") == 1 && rc.count("processed") == 1 })
	if shipmentsOf(t, order) != 1 {
		t.Fatal("the record after the poison message was not processed")
	}
	eventually(t, "both offsets committed", func() bool { return committed(t, ok.Partition) == ok.Offset+1 })

	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(kafka.DLTTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for {
		fetches := cl.PollFetches(ctx)
		if ctx.Err() != nil {
			t.Fatal("poison message not found on the dead-letter topic")
		}
		found := false
		fetches.EachRecord(func(r *kgo.Record) {
			if string(r.Key) != order {
				return
			}
			found = true
			h := map[string]string{}
			for _, x := range r.Headers {
				h[x.Key] = string(x.Value)
			}
			if h["dlt-original-topic"] != kafka.OrderTopic || h["dlt-error"] == "" || h["id"] != poisonID ||
				h["dlt-original-offset"] != strconv.FormatInt(poison.Offset, 10) || len(h["dlt-error"]) > 1024 {
				t.Errorf("dead letter headers = %v", h)
			}
		})
		if found {
			return
		}
	}
}

// committed returns the group's committed offset for a partition of the order topic (-1: none).
func committed(t *testing.T, partition int32) int64 {
	t.Helper()
	admin, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	offsets, err := kadm.NewClient(admin).FetchOffsets(context.Background(), kafka.Group)
	if err != nil {
		t.Fatal(err)
	}
	if o, ok := offsets.Lookup(kafka.OrderTopic, partition); ok {
		return o.At
	}
	return -1
}

// A record whose database transaction committed but whose offset did not (a crash between
// the two) is delivered again: it is a duplicate and changes nothing, and its offset is then
// committed.
func TestRedeliveryAfterDatabaseCommitWithoutOffsetCommit(t *testing.T) {
	order, id := uuid(next()), uuid(next())
	// the first delivery: the transaction commits, the process "dies" before committing the offset
	uc := application.New(store, carrier.Fake{}, time.Now)
	if out, err := uc.CreateShipment(context.Background(), confirmed(id, order, []domain.Line{{SKU: "SKU-A", Quantity: 1}})); err != nil || out != application.Processed {
		t.Fatalf("first delivery: %v %v", out, err)
	}
	rec := produce(t, order, orderConfirmed(t, id, order), "OrderConfirmed", id)

	rc := startConsumer(t, carrier.Fake{})
	eventually(t, "the redelivery handled", func() bool { return rc.count("duplicate") == 1 })
	if rc.count("processed") != 0 || shipmentsOf(t, order) != 1 || outboxOf(t, order, "ShipmentCreated") != 1 {
		t.Fatalf("processed=%v shipments=%d outbox=%d", rc.count("processed"), shipmentsOf(t, order), outboxOf(t, order, "ShipmentCreated"))
	}
	eventually(t, "offset committed", func() bool { return committed(t, rec.Partition) >= rec.Offset+1 })
}

// A database failure rolls the whole transaction back (inbox row included) and is retried
// until it clears; then the message takes effect exactly once.
func TestDatabaseFailureRollsBackAndIsRetried(t *testing.T) {
	rc := startConsumer(t, carrier.Fake{})
	order, id := uuid(next()), uuid(next())
	ctx := context.Background()
	for _, q := range []string{
		"CREATE OR REPLACE FUNCTION fail_shipment() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE EXCEPTION ''injected failure''; END'",
		fmt.Sprintf("CREATE TRIGGER fail_shipment BEFORE INSERT ON shipment FOR EACH ROW WHEN (NEW.order_id = '%s') EXECUTE FUNCTION fail_shipment()", order),
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	dropped := false
	drop := func() {
		if !dropped {
			dropped = true
			_, _ = pool.Exec(ctx, "DROP TRIGGER fail_shipment ON shipment")
		}
	}
	t.Cleanup(drop)

	produce(t, order, orderConfirmed(t, id, order), "OrderConfirmed", id)
	eventually(t, "retries", func() bool {
		return testutil.ToFloat64(rc.metrics.Retries.WithLabelValues(kafka.OrderTopic)) >= 2
	})
	if count(t, "SELECT count(*) FROM inbox WHERE message_id = $1", id) != 0 || shipmentsOf(t, order) != 0 || outboxOf(t, order, "ShipmentCreated") != 0 {
		t.Fatal("a failed transaction must leave nothing behind, not even the inbox row")
	}
	if rc.count("processed") != 0 || rc.count("dlt") != 0 {
		t.Fatal("a database failure must be retried, not dead-lettered")
	}

	drop()
	eventually(t, "the record handled", func() bool { return rc.count("processed") == 1 })
	if shipmentsOf(t, order) != 1 || outboxOf(t, order, "ShipmentCreated") != 1 ||
		count(t, "SELECT count(*) FROM inbox WHERE message_id = $1", id) != 1 {
		t.Fatal("the message must take effect exactly once")
	}
}

// A permanent failure that only the booking and the database can reveal (a clashing tracking
// number) goes to the dead-letter topic through the consumer.
func TestClashingTrackingNumberIsDeadLettered(t *testing.T) {
	same := fixedCarrier{domain.Booking{Carrier: "Fake Carrier", TrackingNumber: "CLASH-" + uuid(next())}}
	rc := startConsumer(t, same)
	a, b := uuid(next()), uuid(next())
	idA, idB := uuid(next()), uuid(next())
	produce(t, a, orderConfirmed(t, idA, a), "OrderConfirmed", idA)
	// the orders may sit on different partitions, so the first must be done before the second
	eventually(t, "the first order handled", func() bool { return rc.count("processed") == 1 })
	produce(t, b, orderConfirmed(t, idB, b), "OrderConfirmed", idB)
	eventually(t, "the second dead-lettered", func() bool { return rc.count("dlt") == 1 })
	if shipmentsOf(t, b) != 0 {
		t.Fatal("the clashing order must not have a shipment")
	}
}

// Several transactions for the same order at once (a rebalance overlap) give one shipment and
// no error: "this order already has one" is a duplicate, not a conflict.
func TestConcurrentEventsForOneOrderGiveOneShipment(t *testing.T) {
	uc := application.New(store, carrier.Fake{}, time.Now)
	order := uuid(next())
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := uc.CreateShipment(context.Background(), confirmed(uuid(next()), order, []domain.Line{{SKU: "SKU-A", Quantity: 1}})); err != nil {
				t.Errorf("CreateShipment: %v", err)
			}
		}()
	}
	wg.Wait()
	if shipmentsOf(t, order) != 1 || outboxOf(t, order, "ShipmentCreated") != 1 {
		t.Fatalf("shipments=%d created=%d", shipmentsOf(t, order), outboxOf(t, order, "ShipmentCreated"))
	}
}

// A transient failure is retried until it clears, without losing or doubling the message.
func TestTransientFailureIsRetried(t *testing.T) {
	failing := &flakyCarrier{failures: 2}
	rc := startConsumer(t, failing)
	order, id := uuid(next()), uuid(next())
	produce(t, order, orderConfirmed(t, id, order), "OrderConfirmed", id)

	eventually(t, "the record handled", func() bool { return rc.count("processed") == 1 })
	retries := testutil.ToFloat64(rc.metrics.Retries.WithLabelValues(kafka.OrderTopic))
	if retries != 2 || shipmentsOf(t, order) != 1 || outboxOf(t, order, "ShipmentCreated") != 1 {
		t.Fatalf("retries=%v shipments=%d outbox=%d", retries, shipmentsOf(t, order), outboxOf(t, order, "ShipmentCreated"))
	}
}

func confirmed(eventID, orderID string, lines []domain.Line) application.OrderConfirmed {
	return application.OrderConfirmed{
		Meta:    application.Meta{EventID: eventID, EventType: "OrderConfirmed", AggregateID: orderID, CorrelationID: orderID, SchemaVersion: 1},
		OrderID: orderID, Lines: lines,
	}
}

type fixedCarrier struct{ b domain.Booking }

func (f fixedCarrier) Book(context.Context, string) (domain.Booking, error) { return f.b, nil }

func (fixedCarrier) CancelBooking(context.Context, string) error { return nil }

// flakyCarrier fails its first `failures` bookings.
type flakyCarrier struct {
	failures int32
	calls    atomic.Int32
}

func (*flakyCarrier) CancelBooking(context.Context, string) error { return nil }

func (f *flakyCarrier) Book(ctx context.Context, id string) (domain.Booking, error) {
	if f.calls.Add(1) <= f.failures {
		return domain.Booking{}, errors.New("carrier unavailable")
	}
	return carrier.Fake{}.Book(ctx, id)
}

// gatedCarrier fails every booking until it is opened.
type gatedCarrier struct{ open atomic.Bool }

func (*gatedCarrier) CancelBooking(context.Context, string) error { return nil }

func (g *gatedCarrier) Book(ctx context.Context, id string) (domain.Booking, error) {
	if !g.open.Load() {
		return domain.Booking{}, errors.New("carrier closed")
	}
	return carrier.Fake{}.Book(ctx, id)
}

// A second consumer of the group joins while the first is stuck retrying a record. Partitions
// move; whoever owns a record in the end handles it. Each order has one shipment and one
// event, and every partition's committed offset reaches the end of what was produced.
func TestSecondConsumerJoiningWhileTheFirstRetries(t *testing.T) {
	gate := &gatedCarrier{}
	first := startConsumer(t, gate)
	last := map[int32]int64{}
	var orders []string
	for range 24 { // enough keys to put records on every partition
		order, id := uuid(next()), uuid(next())
		orders = append(orders, order)
		rec := produce(t, order, orderConfirmed(t, id, order), "OrderConfirmed", id)
		last[rec.Partition] = max(last[rec.Partition], rec.Offset)
	}
	eventually(t, "the first consumer retrying", func() bool {
		return testutil.ToFloat64(first.metrics.Retries.WithLabelValues(kafka.OrderTopic)) >= 1
	})

	second := startConsumer(t, carrier.Fake{})
	eventually(t, "the second consumer working", func() bool { return second.count("processed") > 0 })
	gate.open.Store(true)

	eventually(t, "every order has its shipment", func() bool {
		return count(t, "SELECT count(*) FROM shipment WHERE order_id = ANY($1::uuid[])", orders) == len(orders)
	})
	for p, offset := range last {
		eventually(t, fmt.Sprintf("partition %d committed", p), func() bool { return committed(t, p) == offset+1 })
	}
	for _, order := range orders {
		if shipmentsOf(t, order) != 1 || outboxOf(t, order, "ShipmentCreated") != 1 {
			t.Errorf("order %s: shipments=%d created=%d", order, shipmentsOf(t, order), outboxOf(t, order, "ShipmentCreated"))
		}
	}
}
