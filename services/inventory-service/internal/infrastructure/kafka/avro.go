// Package kafka contains the Kafka adapters: Avro decoding/encoding and the consumer.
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

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

// ErrUndecodable marks payloads that can never be decoded (permanent -> DLT).
var ErrUndecodable = errors.New("undecodable payload")

// maxCollectionItems bounds arrays and maps in one message. The contracts allow at most 100
// items; without a bound a forged element count could exhaust memory (GO-2026-5048).
const maxCollectionItems = 10_000

var avroDecoding = avro.Config{MaxSliceAllocSize: maxCollectionItems, MaxMapAllocSize: maxCollectionItems}.Freeze()

// productCreatedRecord mirrors contracts/events/product/ProductCreated.v1.avsc. Decoding
// uses the WRITER schema from the registry, so added optional fields are ignored safely.
type productCreatedRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		ProductID  string  `avro:"productId"`
		Name       string  `avro:"name"`
		CategoryID *string `avro:"categoryId"`
		Status     string  `avro:"status"`
		SKUs       []struct {
			SKU  string `avro:"sku"`
			Name string `avro:"name"`
		} `avro:"skus"`
	} `avro:"payload"`
}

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

func (m metadataRecord) meta() application.MessageMeta {
	return application.MessageMeta{EventID: m.EventID, EventType: m.EventType, AggregateID: m.AggregateID,
		SchemaVersion: m.SchemaVersion, CorrelationID: m.CorrelationID}
}

// Records of the saga messages this service consumes (fields it does not need are skipped).
type reserveInventoryRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		OrderID string `avro:"orderId"`
		Lines   []struct {
			SKU      string `avro:"sku"`
			Quantity int    `avro:"quantity"`
		} `avro:"lines"`
	} `avro:"payload"`
}

type releaseInventoryRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		OrderID string `avro:"orderId"`
		Reason  string `avro:"reason"`
	} `avro:"payload"`
}

type orderConfirmedRecord struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  struct {
		OrderID       string `avro:"orderId"`
		ReservationID string `avro:"reservationId"`
	} `avro:"payload"`
}

type orderCancelledRecord struct {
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
		if errors.As(err, &re) && re.StatusCode == 404 {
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

// decode unmarshals Confluent-framed Avro into out using the writer schema.
func (d *Decoder) decode(ctx context.Context, value []byte, out any) error {
	if len(value) < 5 || value[0] != 0 {
		return fmt.Errorf("%w: not Confluent Avro framing", ErrUndecodable)
	}
	id := int(binary.BigEndian.Uint32(value[1:5]))
	schema, err := d.schema(ctx, id)
	if err != nil {
		return err
	}
	if err := avroDecoding.Unmarshal(schema, value[5:], out); err != nil {
		return fmt.Errorf("%w: %v", ErrUndecodable, err)
	}
	return nil
}

// DecodeReserveInventory decodes the saga command.
func (d *Decoder) DecodeReserveInventory(ctx context.Context, value []byte) (application.ReserveInventory, error) {
	var rec reserveInventoryRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.ReserveInventory{}, err
	}
	c := application.ReserveInventory{MessageMeta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID}
	for _, l := range rec.Payload.Lines {
		c.Lines = append(c.Lines, domain.Line{SKU: domain.SKU(l.SKU), Quantity: l.Quantity})
	}
	return c, nil
}

// DecodeReleaseInventory decodes the compensation command.
func (d *Decoder) DecodeReleaseInventory(ctx context.Context, value []byte) (application.ReleaseInventory, error) {
	var rec releaseInventoryRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.ReleaseInventory{}, err
	}
	return application.ReleaseInventory{MessageMeta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID, Reason: rec.Payload.Reason}, nil
}

// DecodeOrderConfirmed decodes the saga pivot event.
func (d *Decoder) DecodeOrderConfirmed(ctx context.Context, value []byte) (application.OrderConfirmed, error) {
	var rec orderConfirmedRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.OrderConfirmed{}, err
	}
	return application.OrderConfirmed{MessageMeta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID, ReservationID: rec.Payload.ReservationID}, nil
}

// DecodeOrderCancelled decodes the cancellation event; reason and cancelledBy are not needed here.
func (d *Decoder) DecodeOrderCancelled(ctx context.Context, value []byte) (application.OrderCancelled, error) {
	var rec orderCancelledRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.OrderCancelled{}, err
	}
	return application.OrderCancelled{MessageMeta: rec.Metadata.meta(), OrderID: rec.Payload.OrderID}, nil
}

// DecodeProductCreated decodes a record value into the application event.
func (d *Decoder) DecodeProductCreated(ctx context.Context, value []byte) (application.ProductCreated, error) {
	var rec productCreatedRecord
	if err := d.decode(ctx, value, &rec); err != nil {
		return application.ProductCreated{}, err
	}
	ev := application.ProductCreated{
		EventID:       rec.Metadata.EventID,
		EventType:     rec.Metadata.EventType,
		AggregateID:   rec.Metadata.AggregateID,
		SchemaVersion: rec.Metadata.SchemaVersion,
		CorrelationID: rec.Metadata.CorrelationID,
		OccurredAt:    rec.Metadata.OccurredAt,
		ProductID:     rec.Payload.ProductID,
		Name:          rec.Payload.Name,
		Status:        rec.Payload.Status,
	}
	for _, s := range rec.Payload.SKUs {
		ev.SKUs = append(ev.SKUs, application.ProductSKU{SKU: s.SKU, Name: s.Name})
	}
	return ev, nil
}
