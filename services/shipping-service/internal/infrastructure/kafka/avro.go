// Package kafka contains the Kafka adapters: Avro decoding and encoding, and the consumer.
package kafka

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/iskorotkov/avro/v2"
	"github.com/twmb/franz-go/pkg/sr"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

// ErrUndecodable marks payloads that can never be decoded (permanent, dead letter).
var ErrUndecodable = errors.New("undecodable payload")

// schemaNotFound is the registry error code of GET /schemas/ids/{id} for an unknown id.
const schemaNotFound = 40403

// maxCollectionItems bounds arrays and maps in one message, so a forged element count
// cannot exhaust memory.
const maxCollectionItems = 10_000

var avroDecoding = avro.Config{MaxSliceAllocSize: maxCollectionItems, MaxMapAllocSize: maxCollectionItems}.Freeze()

// metadataRecord mirrors contracts/events/common/EventMetadata.v1.avsc.
type metadataRecord struct {
	EventID       string    `avro:"eventId"`
	EventType     string    `avro:"eventType"`
	AggregateType string    `avro:"aggregateType"`
	AggregateID   string    `avro:"aggregateId"`
	OccurredAt    time.Time `avro:"occurredAt"`
	SchemaVersion int       `avro:"schemaVersion"`
	CorrelationID string    `avro:"correlationId"`
	CausationID   *string   `avro:"causationId"`
	Producer      string    `avro:"producer"`
}

// orderConfirmedRecord holds the fields of OrderConfirmed that shipping needs. Decoding
// uses the writer schema from the registry; fields not listed here are skipped.
type orderConfirmedRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		OrderID string `avro:"orderId"`
		Lines   []struct {
			SKU      string `avro:"sku"`
			Quantity int    `avro:"quantity"`
		} `avro:"lines"`
	} `avro:"payload"`
}

// orderCancellationRequestedRecord holds the fields of OrderCancellationRequested shipping needs.
type orderCancellationRequestedRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		OrderID string `avro:"orderId"`
	} `avro:"payload"`
}

// SchemaSource returns the schema text for a registry id.
type SchemaSource interface {
	SchemaByID(ctx context.Context, id int) (sr.Schema, error)
}

// Decoder decodes Confluent-framed Avro (magic byte 0, 4-byte schema id, body).
type Decoder struct {
	registry SchemaSource
	mu       sync.Mutex
	cache    map[int]avro.Schema
}

// NewDecoder returns a decoder that caches parsed writer schemas.
func NewDecoder(registry SchemaSource) *Decoder {
	return &Decoder{registry: registry, cache: map[int]avro.Schema{}}
}

func (d *Decoder) schema(ctx context.Context, id int) (avro.Schema, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.cache[id]; ok {
		return s, nil
	}
	raw, err := d.registry.SchemaByID(ctx, id)
	if err != nil {
		var re *sr.ResponseError
		// Only "schema not found" (40403) says the id does not exist; any other 404, such as a
		// misrouted registry URL, is an infrastructure fault and is retried.
		if errors.As(err, &re) && re.StatusCode == 404 && re.ErrorCode == schemaNotFound {
			return nil, fmt.Errorf("%w: schema id %d not in registry", ErrUndecodable, id)
		}
		return nil, fmt.Errorf("fetch schema %d: %w", id, err) // transient
	}
	parsed, err := avro.Parse(raw.Schema)
	if err != nil {
		return nil, fmt.Errorf("%w: parse schema %d: %v", ErrUndecodable, id, err)
	}
	d.cache[id] = parsed
	return parsed, nil
}

// decode unmarshals Confluent-framed Avro into out, using the writer schema.
func (d *Decoder) decode(ctx context.Context, value []byte, out any) error {
	if len(value) < 5 || value[0] != 0 {
		return fmt.Errorf("%w: not Confluent Avro framing", ErrUndecodable)
	}
	schema, err := d.schema(ctx, int(binary.BigEndian.Uint32(value[1:5])))
	if err != nil {
		return err
	}
	if err := avroDecoding.Unmarshal(schema, value[5:], out); err != nil {
		return fmt.Errorf("%w: %v", ErrUndecodable, err)
	}
	return nil
}

func (m metadataRecord) meta() application.Meta {
	return application.Meta{EventID: m.EventID, EventType: m.EventType, AggregateID: m.AggregateID,
		CorrelationID: m.CorrelationID, SchemaVersion: m.SchemaVersion}
}

// DecodeOrderCancellationRequested decodes the request to stop an order's parcel.
func (d *Decoder) DecodeOrderCancellationRequested(ctx context.Context, value []byte) (application.OrderCancellationRequested, error) {
	var rec orderCancellationRequestedRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.OrderCancellationRequested{}, err
	}
	return application.OrderCancellationRequested{Meta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID}, nil
}

// DecodeOrderConfirmed decodes the OrderConfirmed event.
func (d *Decoder) DecodeOrderConfirmed(ctx context.Context, value []byte) (application.OrderConfirmed, error) {
	var rec orderConfirmedRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.OrderConfirmed{}, err
	}
	e := application.OrderConfirmed{Meta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID}
	for _, l := range rec.Payload.Lines {
		e.Lines = append(e.Lines, domain.Line{SKU: l.SKU, Quantity: l.Quantity})
	}
	return e, nil
}
