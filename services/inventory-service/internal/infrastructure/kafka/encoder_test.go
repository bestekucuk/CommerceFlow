package kafka

import (
	"context"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/testsupport"
)

const reservedSubject = "cf.inventory.events.v1-com.commerceflow.events.inventory.StockReserved"

func TestLoadContract_MatchesTheRegistryForm(t *testing.T) {
	for eventType, rel := range Published {
		got, err := LoadContract(testsupport.ContractsDir(), rel)
		if err != nil {
			t.Fatalf("%s: %v", eventType, err)
		}
		want, err := testsupport.Contract(rel)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: loader output differs from the independent expansion", eventType)
		}
	}
}

func TestEncoder_RoundTripsWithThePinnedSchema(t *testing.T) {
	enc, err := NewEncoder(testsupport.ContractsDir(), Published, testsupport.FixedIDs{reservedSubject: 42})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	ev := application.OutgoingEvent{EventType: "StockReserved", Topic: application.EventsTopic, AggregateType: "inventory",
		Key: "0190d1c4-6b8c-7c3e-9f5e-00000000a001", CorrelationID: "0190d1c4-6b8c-7c3e-9f5e-00000000a001",
		CausationID: "0190d1c4-6b8c-7c3e-9f5e-000000000001",
		Payload: map[string]any{
			"orderId": "0190d1c4-6b8c-7c3e-9f5e-00000000a001", "reservationId": "0190d1c4-6b8c-7c3e-9f5e-00000000c001",
			"lines": []map[string]any{{"sku": "SHOE-42", "quantity": 2}}, "expiresAt": at.Add(15 * time.Minute),
		}}
	value, err := enc.Encode(context.Background(), ev, "0190d1c4-6b8c-7c3e-9f5e-000000000099", at)
	if err != nil {
		t.Fatal(err)
	}
	schema, _ := testsupport.Contract(Published["StockReserved"])
	rec, id, err := testsupport.DecodeRecord(schema, value)
	if err != nil || id != 42 {
		t.Fatalf("decode: id=%d err=%v", id, err)
	}
	meta := rec["metadata"].(map[string]any)
	payload := rec["payload"].(map[string]any)
	if meta["eventType"] != "StockReserved" || meta["producer"] != Producer || meta["aggregateId"] != ev.Key ||
		payload["reservationId"] != "0190d1c4-6b8c-7c3e-9f5e-00000000c001" || len(payload["lines"].([]any)) != 1 {
		t.Fatalf("unexpected record: %+v", rec)
	}
}

func TestEncoder_UnknownSubjectIsAnError(t *testing.T) {
	enc, err := NewEncoder(testsupport.ContractsDir(), Published, testsupport.FixedIDs{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = enc.Encode(context.Background(), application.OutgoingEvent{EventType: "StockReleased", Topic: application.EventsTopic,
		Payload: map[string]any{"orderId": "x", "reservationId": nil, "reason": "UNKNOWN"}}, "id", time.Now())
	if err == nil {
		t.Fatal("encoding without a registered schema must fail (the outbox transaction rolls back and retries)")
	}
}
