// Package testsupport builds test messages from the real contract files in contracts/events
// (never from a copy) and stands in for SMTP servers. Used only by tests.
package testsupport

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/iskorotkov/avro/v2"
	"github.com/twmb/franz-go/pkg/sr"
)

// Events maps each event type this service reads (and some it skips) to its contract.
var Events = map[string]string{
	"CustomerRegistered":     "customer/CustomerRegistered.v1.avsc",
	"CustomerContactChanged": "customer/CustomerContactChanged.v1.avsc",
	"OrderCreated":           "order/OrderCreated.v1.avsc",
	"OrderConfirmed":         "order/OrderConfirmed.v1.avsc",
	"OrderRejected":          "order/OrderRejected.v1.avsc",
	"OrderCancelled":         "order/OrderCancelled.v1.avsc",
	"PaymentFailed":          "payment/PaymentFailed.v1.avsc",
	"PaymentRefunded":        "payment/PaymentRefunded.v1.avsc",
	"ShipmentDispatched":     "shipment/ShipmentDispatched.v1.avsc",
	"ShipmentDelivered":      "shipment/ShipmentDelivered.v1.avsc",
}

// ContractsDir is the repository's contracts/events folder.
func ContractsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "contracts", "events")
}

// Contract returns a schema with the shared types inlined (first reference only).
func Contract(eventType string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(ContractsDir(), filepath.FromSlash(Events[eventType])))
	if err != nil {
		return "", err
	}
	text := string(raw)
	for _, name := range []string{"EventMetadata", "Money"} {
		def, err := os.ReadFile(filepath.Join(ContractsDir(), "common", name+".v1.avsc"))
		if err != nil {
			return "", err
		}
		text = strings.Replace(text, `"com.commerceflow.events.common.`+name+`"`, string(def), 1)
	}
	return text, nil
}

// Registry serves fixed schemas by id (stands in for Schema Registry).
type Registry struct {
	schemas map[int]string
	ids     map[string]int
}

// NewRegistry loads every contract in Events.
func NewRegistry() (*Registry, error) {
	r := &Registry{schemas: map[int]string{}, ids: map[string]int{}}
	for name := range Events {
		s, err := Contract(name)
		if err != nil {
			return nil, err
		}
		r.Register(name, s)
	}
	return r, nil
}

// Register adds or replaces the writer schema of an event type. Not safe for concurrent use.
func (r *Registry) Register(eventType, schema string) {
	id := len(r.schemas) + 1
	r.schemas[id], r.ids[eventType] = schema, id
}

// SchemaByID implements kafka.SchemaSource.
func (r *Registry) SchemaByID(_ context.Context, id int) (sr.Schema, error) {
	s, ok := r.schemas[id]
	if !ok {
		return sr.Schema{}, &sr.ResponseError{StatusCode: 404, ErrorCode: 40403, Message: "schema not found"}
	}
	return sr.Schema{Schema: s, Type: sr.TypeAvro}, nil
}

// Event is one test event.
type Event struct {
	Type, ID, Key string
	OccurredAt    time.Time // zero: now
	Payload       map[string]any
}

// Encode returns the Confluent-framed Avro of e.
func (r *Registry) Encode(e Event) ([]byte, error) {
	at := e.OccurredAt
	if at.IsZero() {
		at = time.Now()
	}
	schema, err := avro.ParseWithCache(r.schemas[r.ids[e.Type]], "", &avro.SchemaCache{})
	if err != nil {
		return nil, err
	}
	body, err := avro.Marshal(schema, map[string]any{
		"metadata": map[string]any{
			"eventId": e.ID, "eventType": e.Type, "aggregateType": "test", "aggregateId": e.Key,
			"occurredAt": at.UTC(), "schemaVersion": 1, "correlationId": e.Key, "causationId": nil, "producer": "test",
		},
		"payload": e.Payload,
	})
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(frame[1:], uint32(r.ids[e.Type]))
	return append(frame, body...), nil
}

func money(minor int64) map[string]any {
	return map[string]any{"amountMinor": minor, "currency": "TRY"}
}

// ContactEvent is CustomerRegistered or CustomerContactChanged.
func ContactEvent(eventType, id, customerID, email string) Event {
	return Event{Type: eventType, ID: id, Key: customerID,
		Payload: map[string]any{"customerId": customerID, "email": email}}
}

// OrderEvent returns a complete event of the given type for orderID. customerID "" is a
// guest.
func OrderEvent(eventType, id, orderID, customerID string) Event {
	const other = "0190d1c4-6b8c-7c3e-9f5e-0000000000ff"
	var customer *string
	if customerID != "" {
		customer = &customerID
	}
	lines := []map[string]any{{"sku": "SKU-A", "quantity": 2, "unitPrice": money(129_900)}}
	p := map[string]any{"orderId": orderID}
	switch eventType {
	case "OrderCreated":
		p["customerId"], p["lines"], p["total"], p["quoteId"] = customer, lines, money(259_800), other
	case "OrderConfirmed":
		p["customerId"], p["lines"], p["total"] = customer, lines, money(259_800)
		p["reservationId"], p["paymentId"] = other, other
	case "OrderRejected":
		p["reason"] = "OUT_OF_STOCK"
	case "OrderCancelled":
		p["reason"], p["cancelledBy"] = "CUSTOMER_REQUEST", "CUSTOMER"
	case "PaymentFailed":
		p["paymentId"], p["reason"] = other, "DECLINED"
	case "PaymentRefunded":
		p["paymentId"], p["refundId"], p["amount"], p["refundedAt"] = other, other, money(259_800), time.Now().UTC()
	case "ShipmentDispatched":
		p["shipmentId"], p["carrier"], p["trackingNumber"], p["dispatchedAt"] = other, "Fake Carrier", "FC123", time.Now().UTC()
	case "ShipmentDelivered":
		p["shipmentId"], p["deliveredAt"] = other, time.Now().UTC()
	}
	return Event{Type: eventType, ID: id, Key: orderID, Payload: p}
}
