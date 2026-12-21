package kafka

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/iskorotkov/avro/v2"
	"github.com/twmb/franz-go/pkg/sr"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
)

// Producer is the producer name written into every event's metadata.
const Producer = "shipping-service"

// Published maps each event type this service writes to its contract file under
// contracts/events.
var Published = map[string]string{
	"ShipmentCreated":    "shipment/ShipmentCreated.v1.avsc",
	"ShipmentDispatched": "shipment/ShipmentDispatched.v1.avsc",
	"ShipmentDelivered":  "shipment/ShipmentDelivered.v1.avsc",
	"ShipmentCancelled":  "shipment/ShipmentCancelled.v1.avsc",
}

// SchemaIDs resolves the registry id of an exact schema under a subject. The service never
// registers schemas (the pipeline does) and never writes with a different version.
type SchemaIDs interface {
	SchemaID(ctx context.Context, subject, schema string) (int, error)
}

// RegistryIDs looks ids up in Schema Registry.
type RegistryIDs struct{ Client *sr.Client }

// SchemaID implements SchemaIDs with a lookup by content; nothing is registered.
func (r RegistryIDs) SchemaID(ctx context.Context, subject, schema string) (int, error) {
	ss, err := r.Client.LookupSchema(ctx, subject, sr.Schema{Schema: schema, Type: sr.TypeAvro})
	if err != nil {
		return 0, fmt.Errorf("look up schema for %s: %w", subject, err)
	}
	return ss.ID, nil
}

type writerSchema struct {
	subject string
	text    string
	schema  avro.Schema
	mu      sync.Mutex
	id      int
}

// Encoder writes outbox payloads in the Confluent wire format with the contract schema
// the service was built against.
type Encoder struct {
	ids    SchemaIDs
	byType map[string]*writerSchema
}

// LoadContract reads a schema file and inlines the shared types from common/ (first use
// only, as Avro requires), producing the self-contained form the registry holds.
func LoadContract(contractsDir, rel string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	text := string(raw)
	commons, err := filepath.Glob(filepath.Join(contractsDir, "common", "*.avsc"))
	if err != nil {
		return "", err
	}
	for _, f := range commons {
		def, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		s, err := avro.ParseWithCache(string(def), "", &avro.SchemaCache{})
		if err != nil {
			return "", fmt.Errorf("parse %s: %w", f, err)
		}
		text = strings.Replace(text, `"`+s.(avro.NamedSchema).FullName()+`"`, string(def), 1)
	}
	return text, nil
}

// NewEncoder loads and parses the contract schemas for the given event types.
func NewEncoder(contractsDir string, types map[string]string, ids SchemaIDs) (*Encoder, error) {
	e := &Encoder{ids: ids, byType: map[string]*writerSchema{}}
	for eventType, rel := range types {
		text, err := LoadContract(contractsDir, rel)
		if err != nil {
			return nil, fmt.Errorf("load contract %s: %w", rel, err)
		}
		s, err := avro.ParseWithCache(text, "", &avro.SchemaCache{})
		if err != nil {
			return nil, fmt.Errorf("parse contract %s: %w", rel, err)
		}
		e.byType[eventType] = &writerSchema{text: text, schema: s,
			subject: application.EventsTopic + "-" + s.(avro.NamedSchema).FullName()}
	}
	return e, nil
}

func (w *writerSchema) resolveID(ctx context.Context, ids SchemaIDs) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.id != 0 {
		return w.id, nil
	}
	id, err := ids.SchemaID(ctx, w.subject, w.text)
	if err != nil {
		return 0, err
	}
	w.id = id
	return id, nil
}

// Warm resolves every schema id up front, so the first event does not wait for the registry
// while holding a row lock. Failures are retried on first use.
func (e *Encoder) Warm(ctx context.Context) error {
	var errs []error
	for _, w := range e.byType {
		if _, err := w.resolveID(ctx, e.ids); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Encode returns the framed Avro bytes of an outgoing event with its metadata envelope.
func (e *Encoder) Encode(ctx context.Context, ev application.OutgoingEvent, eventID string, occurredAt time.Time) ([]byte, error) {
	w, ok := e.byType[ev.Type]
	if !ok {
		return nil, fmt.Errorf("no contract loaded for %s", ev.Type)
	}
	id, err := w.resolveID(ctx, e.ids)
	if err != nil {
		return nil, err
	}
	var causation any
	if ev.CausationID != "" {
		causation = ev.CausationID
	}
	record := map[string]any{
		"metadata": map[string]any{
			"eventId": eventID, "eventType": ev.Type, "aggregateType": application.AggregateType, "aggregateId": ev.OrderID,
			"occurredAt": occurredAt, "schemaVersion": 1, "correlationId": ev.CorrelationID,
			"causationId": causation, "producer": Producer,
		},
		"payload": ev.Payload,
	}
	body, err := avro.Marshal(w.schema, record)
	if err != nil {
		// The payload does not fit the contract: it fails the same way every time. A registry
		// outage (resolveID above) is a different error and stays retryable.
		return nil, fmt.Errorf("%w: encode %s: %v", application.ErrInternal, ev.Type, err)
	}
	frame := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(frame[1:], uint32(id))
	return append(frame, body...), nil
}
