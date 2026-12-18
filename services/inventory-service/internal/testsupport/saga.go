package testsupport

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/iskorotkov/avro/v2"
)

// SKU returns a unique, valid SKU code for test n.
func SKU(n int) string { return fmt.Sprintf("IT-%d", n) }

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

// Meta builds a metadata record for a test message keyed by orderID.
func Meta(eventID, eventType, aggregateType, orderID string) map[string]any {
	return map[string]any{
		"eventId": eventID, "eventType": eventType, "aggregateType": aggregateType, "aggregateId": orderID,
		"occurredAt": time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC), "schemaVersion": 1,
		"correlationId": orderID, "causationId": nil, "producer": "order-service",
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

// DecodeRecord decodes Confluent-framed Avro into a generic map.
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
