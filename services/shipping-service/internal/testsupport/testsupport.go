// Package testsupport builds test messages from the real contract files in contracts/events
// (never from a copy). Used only by tests.
package testsupport

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/iskorotkov/avro/v2"
	"github.com/twmb/franz-go/pkg/sr"
)

// RepoRoot returns the repository root (four levels above this package).
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

// ContractsDir is the repository's contracts/events folder.
func ContractsDir() string { return filepath.Join(RepoRoot(), "contracts", "events") }

// Contract returns a schema from contracts/events with the shared types inlined (first
// reference only), as the registry holds it. Independent of the production loader on
// purpose, so a loader bug cannot hide in both.
func Contract(rel string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(ContractsDir(), filepath.FromSlash(rel)))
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

// OrderConfirmedSchema is the writer schema of OrderConfirmed, as the registry holds it.
func OrderConfirmedSchema() (string, error) { return Contract("order/OrderConfirmed.v1.avsc") }

// OrderCancellationRequestedSchema is the writer schema of OrderCancellationRequested.
func OrderCancellationRequestedSchema() (string, error) {
	return Contract("order/OrderCancellationRequested.v1.avsc")
}

// OrderCancellationRequested returns the record of the request for orderID.
func OrderCancellationRequested(eventID, orderID string) map[string]any {
	return map[string]any{
		"metadata": Meta(eventID, "OrderCancellationRequested", "order", orderID, "order-service"),
		"payload":  map[string]any{"orderId": orderID},
	}
}

// Meta builds a metadata record for a test message keyed by orderID.
func Meta(eventID, eventType, aggregateType, orderID, producer string) map[string]any {
	return map[string]any{
		"eventId": eventID, "eventType": eventType, "aggregateType": aggregateType, "aggregateId": orderID,
		"occurredAt": time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC), "schemaVersion": 1,
		"correlationId": orderID, "causationId": nil, "producer": producer,
	}
}

// Line is one SKU of a test order.
type Line struct {
	SKU      string
	Quantity int
}

// OrderConfirmed returns the record of an OrderConfirmed event for orderID.
func OrderConfirmed(eventID, orderID string, lines ...Line) map[string]any {
	var ls []map[string]any
	for _, l := range lines {
		ls = append(ls, map[string]any{"sku": l.SKU, "quantity": l.Quantity,
			"unitPrice": map[string]any{"amountMinor": 1000, "currency": "EUR"}})
	}
	return map[string]any{
		"metadata": Meta(eventID, "OrderConfirmed", "order", orderID, "order-service"),
		"payload": map[string]any{
			"orderId": orderID, "customerId": nil,
			"reservationId": "0190d1c4-6b8c-7c3e-9f5e-0000000000a1", "paymentId": "0190d1c4-6b8c-7c3e-9f5e-0000000000a2",
			"lines": ls, "total": map[string]any{"amountMinor": 1000, "currency": "EUR"},
		},
	}
}

// EncodeRecord returns Confluent-framed Avro for a generic record.
func EncodeRecord(schemaJSON string, schemaID int, record map[string]any) ([]byte, error) {
	schema, err := avro.ParseWithCache(schemaJSON, "", &avro.SchemaCache{})
	if err != nil {
		return nil, err
	}
	body, err := avro.Marshal(schema, record)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(frame[1:], uint32(schemaID))
	return append(frame, body...), nil
}

// DecodeRecord decodes Confluent-framed Avro into a generic map and returns the schema id.
func DecodeRecord(schemaJSON string, value []byte) (map[string]any, int, error) {
	schema, err := avro.ParseWithCache(schemaJSON, "", &avro.SchemaCache{})
	if err != nil {
		return nil, 0, err
	}
	var out map[string]any
	if err := avro.Unmarshal(schema, value[5:], &out); err != nil {
		return nil, 0, err
	}
	return out, int(binary.BigEndian.Uint32(value[1:5])), nil
}

// FixedIDs resolves subjects to fixed schema ids (stands in for the registry lookup).
type FixedIDs map[string]int

// SchemaID implements kafka.SchemaIDs.
func (f FixedIDs) SchemaID(_ context.Context, subject, _ string) (int, error) {
	id, ok := f[subject]
	if !ok {
		return 0, fmt.Errorf("subject %s not registered", subject)
	}
	return id, nil
}

// StaticRegistry serves fixed schemas by id (stands in for Schema Registry in tests).
type StaticRegistry map[int]string

// SchemaByID implements kafka.SchemaSource.
func (r StaticRegistry) SchemaByID(_ context.Context, id int) (sr.Schema, error) {
	s, ok := r[id]
	if !ok {
		return sr.Schema{}, &sr.ResponseError{StatusCode: 404, ErrorCode: 40403, Message: "schema not found"}
	}
	return sr.Schema{Schema: s, Type: sr.TypeAvro}, nil
}
