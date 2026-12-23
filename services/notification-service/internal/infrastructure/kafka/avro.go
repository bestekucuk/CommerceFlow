// Package kafka contains the Kafka adapters: Avro decoding, the routes and the consumer.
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

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
)

// ErrUndecodable marks payloads that can never be decoded (permanent, dead letter).
var ErrUndecodable = errors.New("undecodable payload")

// schemaNotFound is the registry error code for an unknown schema id.
const schemaNotFound = 40403

// maxCollectionItems bounds arrays and maps, so a forged count cannot exhaust memory.
const maxCollectionItems = 10_000

var avroDecoding = avro.Config{MaxSliceAllocSize: maxCollectionItems, MaxMapAllocSize: maxCollectionItems}.Freeze()

// SchemaSource returns the schema for a registry id.
type SchemaSource interface {
	SchemaByID(ctx context.Context, id int) (sr.Schema, error)
}

// Decoder decodes Confluent-framed Avro with the writer schema from the registry.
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
		// Only "schema not found" says the id does not exist; any other 404, such as a
		// misrouted registry URL, is an infrastructure fault and is retried.
		if errors.As(err, &re) && re.StatusCode == 404 && re.ErrorCode == schemaNotFound {
			return nil, fmt.Errorf("%w: schema id %d not in registry", ErrUndecodable, id)
		}
		return nil, fmt.Errorf("fetch schema %d: %w", id, err)
	}
	parsed, err := avro.Parse(raw.Schema)
	if err != nil {
		return nil, fmt.Errorf("%w: schema %d does not parse", ErrUndecodable, id)
	}
	d.cache[id] = parsed
	return parsed, nil
}

// decode unmarshals value into out. The library's error text is not passed on: it can quote
// the data, which may hold an address.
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
		return fmt.Errorf("%w: body does not match schema %d", ErrUndecodable, id)
	}
	return nil
}

// metadataRecord mirrors contracts/events/common/EventMetadata.v1.avsc.
type metadataRecord struct {
	EventID       string    `avro:"eventId"`
	EventType     string    `avro:"eventType"`
	AggregateID   string    `avro:"aggregateId"`
	OccurredAt    time.Time `avro:"occurredAt"`
	SchemaVersion int       `avro:"schemaVersion"`
	CorrelationID string    `avro:"correlationId"`
}

func (m metadataRecord) meta() application.Meta {
	return application.Meta{EventID: m.EventID, EventType: m.EventType, AggregateID: m.AggregateID,
		CorrelationID: m.CorrelationID, SchemaVersion: m.SchemaVersion, OccurredAt: m.OccurredAt}
}

// envelope is a decoded event: metadata and the fields of the payload this service reads.
type envelope[P any] struct {
	Metadata metadataRecord `avro:"metadata"`
	Payload  P              `avro:"payload"`
}

type contactPayload struct {
	CustomerID string `avro:"customerId"`
	Email      string `avro:"email"`
}

type orderCreatedPayload struct {
	OrderID    string  `avro:"orderId"`
	CustomerID *string `avro:"customerId"`
}

type moneyRecord struct {
	AmountMinor int64  `avro:"amountMinor"`
	Currency    string `avro:"currency"`
}

type orderConfirmedPayload struct {
	OrderID    string  `avro:"orderId"`
	CustomerID *string `avro:"customerId"`
	Lines      []struct {
		SKU       string      `avro:"sku"`
		Quantity  int         `avro:"quantity"`
		UnitPrice moneyRecord `avro:"unitPrice"`
	} `avro:"lines"`
	Total moneyRecord `avro:"total"`
}

type orderRejectedPayload struct {
	OrderID string `avro:"orderId"`
	Reason  string `avro:"reason"`
}

// orderPayload is for events of which only the order matters.
type orderPayload struct {
	OrderID string `avro:"orderId"`
}

type paymentRefundedPayload struct {
	OrderID string      `avro:"orderId"`
	Amount  moneyRecord `avro:"amount"`
}

type shipmentDispatchedPayload struct {
	OrderID        string `avro:"orderId"`
	Carrier        string `avro:"carrier"`
	TrackingNumber string `avro:"trackingNumber"`
}
