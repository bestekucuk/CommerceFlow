package kafka

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/twmb/franz-go/pkg/sr"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/testsupport"
)

const (
	orderID = "0190d1c4-6b8c-7c3e-9f5e-000000000001"
	eventID = "0190d1c4-6b8c-7c3e-9f5e-000000000011"
)

func TestDecodeOrderConfirmed(t *testing.T) {
	schema, err := testsupport.OrderConfirmedSchema()
	if err != nil {
		t.Fatal(err)
	}
	good, err := testsupport.EncodeRecord(schema, 7, testsupport.OrderConfirmed(eventID, orderID,
		testsupport.Line{SKU: "A", Quantity: 2}, testsupport.Line{SKU: "B", Quantity: 1}))
	if err != nil {
		t.Fatal(err)
	}
	d := NewDecoder(testsupport.StaticRegistry{7: schema})

	e, err := d.DecodeOrderConfirmed(context.Background(), good)
	if err != nil {
		t.Fatal(err)
	}
	if e.EventID != eventID || e.EventType != "OrderConfirmed" || e.AggregateID != orderID || e.OrderID != orderID ||
		e.SchemaVersion != 1 || e.CorrelationID != orderID || len(e.Lines) != 2 || e.Lines[0].SKU != "A" || e.Lines[0].Quantity != 2 {
		t.Fatalf("decoded = %+v", e)
	}

	tests := []struct {
		name  string
		value []byte
	}{
		{"empty", nil},
		{"no magic byte", append([]byte{1, 0, 0, 0, 7}, good[5:]...)},
		{"unknown schema id", append([]byte{0, 0, 0, 0, 99}, good[5:]...)},
		{"truncated body", good[:20]},
		{"garbage body", append([]byte{0, 0, 0, 0, 7}, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := d.DecodeOrderConfirmed(context.Background(), tt.value); !errors.Is(err, ErrUndecodable) {
				t.Fatalf("err = %v, want ErrUndecodable", err)
			}
		})
	}
}

func TestDecodeOrderCancellationRequested(t *testing.T) {
	schema, err := testsupport.OrderCancellationRequestedSchema()
	if err != nil {
		t.Fatal(err)
	}
	value, err := testsupport.EncodeRecord(schema, 8, testsupport.OrderCancellationRequested(eventID, orderID))
	if err != nil {
		t.Fatal(err)
	}
	d := NewDecoder(testsupport.StaticRegistry{8: schema})
	e, err := d.DecodeOrderCancellationRequested(context.Background(), value)
	if err != nil {
		t.Fatal(err)
	}
	if e.EventID != eventID || e.EventType != "OrderCancellationRequested" || e.AggregateID != orderID || e.OrderID != orderID || e.SchemaVersion != 1 {
		t.Fatalf("decoded = %+v", e)
	}
	if _, err := d.DecodeOrderCancellationRequested(context.Background(), value[:12]); !errors.Is(err, ErrUndecodable) {
		t.Fatalf("truncated: %v", err)
	}
}

func TestEncodeShipmentCancelledWithoutShipment(t *testing.T) {
	ids := testsupport.FixedIDs{application.EventsTopic + "-com.commerceflow.events.shipment.ShipmentCancelled": 50}
	enc, err := NewEncoder(testsupport.ContractsDir(), map[string]string{"ShipmentCancelled": Published["ShipmentCancelled"]}, ids)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	frame, err := enc.Encode(context.Background(), application.OutgoingEvent{Type: "ShipmentCancelled", OrderID: orderID, CorrelationID: "c",
		Payload: map[string]any{"orderId": orderID, "shipmentId": nil, "cancelledAt": at}}, eventID, at)
	if err != nil {
		t.Fatal(err)
	}
	schema, _ := testsupport.Contract(Published["ShipmentCancelled"])
	rec, _, err := testsupport.DecodeRecord(schema, frame)
	if err != nil {
		t.Fatal(err)
	}
	if rec["payload"].(map[string]any)["shipmentId"] != nil {
		t.Fatalf("payload = %v, want a null shipment id", rec["payload"])
	}
}

func TestCheckEnvelope(t *testing.T) {
	meta := application.Meta{EventID: eventID, AggregateID: orderID}
	tests := []struct {
		name    string
		m       Message
		wantErr bool
	}{
		{"matches", Message{Key: orderID, Headers: map[string]string{"id": eventID}}, false},
		{"no id header", Message{Key: orderID, Headers: map[string]string{}}, false},
		{"header id differs", Message{Key: orderID, Headers: map[string]string{"id": "x"}}, true},
		{"key differs", Message{Key: "other", Headers: map[string]string{"id": eventID}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkEnvelope(tt.m, meta)
			if (err != nil) != tt.wantErr || (err != nil && !errors.Is(err, application.ErrInvalid)) {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestEncodeShipmentEvents(t *testing.T) {
	ids := testsupport.FixedIDs{}
	for _, subject := range []string{"ShipmentCreated", "ShipmentDispatched", "ShipmentDelivered", "ShipmentCancelled"} {
		ids[application.EventsTopic+"-com.commerceflow.events.shipment."+subject] = 40 + len(ids)
	}
	enc, err := NewEncoder(testsupport.ContractsDir(), Published, ids)
	if err != nil {
		t.Fatal(err)
	}
	if err := enc.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	shipmentID := application.DerivedID("shipment:" + orderID)
	events := []application.OutgoingEvent{
		{Type: "ShipmentCreated", OrderID: orderID, CorrelationID: "c", CausationID: eventID,
			Payload: map[string]any{"orderId": orderID, "shipmentId": shipmentID, "carrier": "Fake Carrier", "trackingNumber": "FC1"}},
		{Type: "ShipmentDispatched", OrderID: orderID, CorrelationID: "c",
			Payload: map[string]any{"orderId": orderID, "shipmentId": shipmentID, "carrier": "Fake Carrier", "trackingNumber": "FC1", "dispatchedAt": at}},
		{Type: "ShipmentDelivered", OrderID: orderID, CorrelationID: "c",
			Payload: map[string]any{"orderId": orderID, "shipmentId": shipmentID, "deliveredAt": at}},
		{Type: "ShipmentCancelled", OrderID: orderID, CorrelationID: "c", CausationID: eventID,
			Payload: map[string]any{"orderId": orderID, "shipmentId": shipmentID, "cancelledAt": at}},
	}
	for _, ev := range events {
		t.Run(ev.Type, func(t *testing.T) {
			frame, err := enc.Encode(context.Background(), ev, eventID, at)
			if err != nil {
				t.Fatal(err)
			}
			schema, err := testsupport.Contract(Published[ev.Type])
			if err != nil {
				t.Fatal(err)
			}
			rec, id, err := testsupport.DecodeRecord(schema, frame)
			if err != nil {
				t.Fatalf("does not decode with the contract: %v", err)
			}
			meta := rec["metadata"].(map[string]any)
			if id < 40 || meta["eventType"] != ev.Type || meta["aggregateId"] != orderID || meta["aggregateType"] != "shipment" ||
				meta["producer"] != "shipping-service" || meta["eventId"] != eventID || meta["schemaVersion"] != 1 {
				t.Fatalf("id=%d metadata=%v", id, meta)
			}
		})
	}
	if _, err := enc.Encode(context.Background(), application.OutgoingEvent{Type: "Nope"}, eventID, at); err == nil {
		t.Fatal("an event without a contract must not encode")
	}

	// a payload that does not fit the contract can never be encoded: permanent
	bad := application.OutgoingEvent{Type: "ShipmentDelivered", OrderID: orderID, Payload: map[string]any{"orderId": orderID}}
	if _, err := enc.Encode(context.Background(), bad, eventID, at); !errors.Is(err, application.ErrInternal) {
		t.Fatalf("encode failure err = %v, want ErrInternal", err)
	}
	// a registry that cannot answer is an infrastructure failure: retried, never permanent
	down, err := NewEncoder(testsupport.ContractsDir(), Published, testsupport.FixedIDs{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := down.Encode(context.Background(), events[0], eventID, at); err == nil || errors.Is(err, application.ErrInternal) {
		t.Fatalf("registry failure err = %v, want a retryable error", err)
	}
}

func TestHealthyOnlyAfterFailuresLastLong(t *testing.T) {
	c := &Consumer{cfg: Config{UnhealthyAfter: time.Minute}}
	if !c.Healthy() {
		t.Fatal("a new consumer is healthy")
	}
	c.markFailing()
	if !c.Healthy() {
		t.Fatal("the first failure must not make the service unready")
	}
	c.failingSince.Store(time.Now().Add(-2 * time.Minute).UnixNano())
	if c.Healthy() {
		t.Fatal("failures older than the threshold must make it unhealthy")
	}
	c.markFailing() // a run of failures keeps its first time
	if c.Healthy() {
		t.Fatal("a later failure must not restart the clock")
	}
	c.markOK()
	if !c.Healthy() {
		t.Fatal("success clears the failure")
	}
}

func TestLostPartitions(t *testing.T) {
	c := &Consumer{lost: map[partition]struct{}{}}
	c.markLost(map[string][]int32{"t": {1, 2}})
	if !c.isLost("t", 1) || !c.isLost("t", 2) || c.isLost("t", 3) || c.isLost("u", 1) {
		t.Fatal("wrong lost set")
	}
	c.resetLost()
	if c.isLost("t", 1) {
		t.Fatal("reset must clear the set")
	}
}

func TestTruncate(t *testing.T) {
	long := strings.Repeat("é", 1000) // two bytes each
	got := truncate(long, maxDLTErrorLen)
	if len(got) > maxDLTErrorLen || !utf8.ValidString(got) || len(got) < maxDLTErrorLen-1 {
		t.Fatalf("len = %d, valid = %v", len(got), utf8.ValidString(got))
	}
	if truncate("short", maxDLTErrorLen) != "short" {
		t.Fatal("a short text must stay as it is")
	}
}

type failingRegistry struct{ err error }

func (f failingRegistry) SchemaByID(context.Context, int) (sr.Schema, error) {
	return sr.Schema{}, f.err
}

func TestOnlySchemaNotFoundIsUndecodable(t *testing.T) {
	value := []byte{0, 0, 0, 0, 9, 1, 2, 3}
	tests := []struct {
		name          string
		err           error
		wantUndecoded bool
	}{
		{"schema not found", &sr.ResponseError{StatusCode: 404, ErrorCode: 40403}, true},
		{"subject not found", &sr.ResponseError{StatusCode: 404, ErrorCode: 40401}, false},
		{"404 without a registry code", &sr.ResponseError{StatusCode: 404}, false},
		{"server error", &sr.ResponseError{StatusCode: 500, ErrorCode: 50001}, false},
		{"network error", errors.New("connection refused"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewDecoder(failingRegistry{tt.err}).DecodeOrderConfirmed(context.Background(), value)
			if err == nil || errors.Is(err, ErrUndecodable) != tt.wantUndecoded {
				t.Fatalf("err = %v, want undecodable=%v", err, tt.wantUndecoded)
			}
		})
	}
}
