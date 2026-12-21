// Package application holds the shipping use cases and the ports they need. It depends on
// domain only.
package application

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

var (
	// ErrInvalid marks input that can never be processed (dead letter, or 400 over HTTP).
	ErrInvalid = errors.New("invalid message")
	// ErrInternal marks a fault of ours that no retry clears, such as a clash of unique keys or
	// a payload that does not fit its contract. The consumer dead-letters it; over HTTP it is a
	// 500 with a logged cause, never a 400: the caller did nothing wrong.
	ErrInternal = errors.New("permanent internal failure")
	// ErrNotFound is returned for an unknown tracking number.
	ErrNotFound = errors.New("shipment not found")
)

// EventsTopic and AggregateType are where and as what the outbox carries this service's events.
const (
	EventsTopic   = "cf.shipment.events.v1"
	AggregateType = "shipment"
)

// Inbox consumer names: one per source of messages.
const (
	orderConfirmedInbox = "shipping-service.order-confirmed"
	carrierInbox        = "shipping-service.carrier"
)

// maxTrackingNumber is the longest accepted tracking number, in bytes.
const maxTrackingNumber = 200

// maxClockSkew is how far in the future a carrier's timestamp may be.
const maxClockSkew = 5 * time.Minute

// Meta is the envelope of an incoming event.
type Meta struct {
	EventID, EventType, AggregateID, CorrelationID string
	SchemaVersion                                  int
}

// OrderConfirmed is the part of the event that shipping needs.
type OrderConfirmed struct {
	Meta
	OrderID string
	Lines   []domain.Line
}

// CarrierUpdate is a tracking message, already translated from the carrier's vocabulary.
type CarrierUpdate struct {
	EventID        string
	TrackingNumber string
	Status         domain.Status
	OccurredAt     time.Time
}

// OutgoingEvent is written to the outbox. Its key is the order id, so all facts about one
// order's shipment stay in sequence.
type OutgoingEvent struct {
	Type, OrderID, CorrelationID, CausationID string
	Payload                                   map[string]any
}

// Outcome says what handling a message did.
type Outcome string

const (
	Processed Outcome = "processed"
	Duplicate Outcome = "duplicate"
)

// Tx is one database transaction.
type Tx interface {
	// RecordInbox returns true if the message is new, false if it was handled before.
	RecordInbox(ctx context.Context, messageID, consumer string) (first bool, err error)
	// AddShipment returns false if the order already has a shipment.
	AddShipment(ctx context.Context, s domain.Shipment) (added bool, err error)
	// LockByTracking reads a shipment and locks its row; ErrNotFound if there is none.
	LockByTracking(ctx context.Context, trackingNumber string) (domain.Shipment, error)
	SetStatus(ctx context.Context, shipmentID string, s domain.Status) error
	Publish(ctx context.Context, e OutgoingEvent) error
}

// Store runs fn in one transaction: committed if fn returns nil, rolled back otherwise.
type Store interface {
	InTx(ctx context.Context, fn func(Tx) error) error
}

// Carrier books parcels. Booking the same shipment id again returns the same booking.
type Carrier interface {
	Book(ctx context.Context, shipmentID string) (domain.Booking, error)
}

// Shipping holds the use cases.
type Shipping struct {
	store   Store
	carrier Carrier
	now     func() time.Time
}

// New returns the use cases.
func New(store Store, carrier Carrier, now func() time.Time) *Shipping {
	return &Shipping{store: store, carrier: carrier, now: now}
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// DerivedID returns the same UUID for the same name. Redelivered messages therefore book the
// same parcel at the carrier, even when the first attempt failed after the booking.
func DerivedID(name string) string {
	b := sha256.Sum256([]byte(name))
	b[6], b[8] = b[6]&0x0f|0x80, b[8]&0x3f|0x80 // version 8 (custom), RFC 9562
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// CreateShipment handles OrderConfirmed: one shipment per order, however often the event
// arrives. The carrier is called before the transaction, so no lock waits for it.
func (s *Shipping) CreateShipment(ctx context.Context, e OrderConfirmed) (Outcome, error) {
	switch {
	case e.EventType != "OrderConfirmed" || e.SchemaVersion != 1:
		return "", fmt.Errorf("%w: %s v%d", ErrInvalid, e.EventType, e.SchemaVersion)
	case !uuidPattern.MatchString(e.EventID) || !uuidPattern.MatchString(e.OrderID):
		return "", fmt.Errorf("%w: event id %q or order id %q is not a UUID", ErrInvalid, e.EventID, e.OrderID)
	case e.AggregateID != e.OrderID:
		return "", fmt.Errorf("%w: aggregate %q is not order %q", ErrInvalid, e.AggregateID, e.OrderID)
	}
	id := DerivedID("shipment:" + e.OrderID)
	booking, err := s.carrier.Book(ctx, id)
	if err != nil {
		return "", fmt.Errorf("book carrier: %w", err)
	}
	shipment, err := domain.NewShipment(id, e.OrderID, e.CorrelationID, booking, e.Lines)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	outcome := Processed
	err = s.store.InTx(ctx, func(tx Tx) error {
		first, err := tx.RecordInbox(ctx, e.EventID, orderConfirmedInbox)
		if err != nil {
			return err
		}
		added := false
		if first {
			if added, err = tx.AddShipment(ctx, shipment); err != nil {
				return err
			}
		}
		if !added {
			outcome = Duplicate
			return nil
		}
		return tx.Publish(ctx, OutgoingEvent{Type: "ShipmentCreated", OrderID: e.OrderID, CorrelationID: e.CorrelationID, CausationID: e.EventID,
			Payload: map[string]any{"orderId": e.OrderID, "shipmentId": id, "carrier": booking.Carrier, "trackingNumber": booking.TrackingNumber}})
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

// Track applies a carrier update and publishes each status the shipment reached for the
// first time. Repeated and outdated updates change nothing.
func (s *Shipping) Track(ctx context.Context, u CarrierUpdate) (Outcome, error) {
	switch {
	case !uuidPattern.MatchString(u.EventID):
		return "", fmt.Errorf("%w: event id %q is not a UUID", ErrInvalid, u.EventID)
	case u.TrackingNumber == "" || len(u.TrackingNumber) > maxTrackingNumber || strings.ContainsRune(u.TrackingNumber, 0) || !utf8.ValidString(u.TrackingNumber):
		return "", fmt.Errorf("%w: no usable tracking number", ErrInvalid)
	case u.Status != domain.Dispatched && u.Status != domain.Delivered:
		return "", fmt.Errorf("%w: status %q", ErrInvalid, u.Status)
	case u.OccurredAt.IsZero() || u.OccurredAt.After(s.now().Add(maxClockSkew)):
		return "", fmt.Errorf("%w: time %s", ErrInvalid, u.OccurredAt)
	}
	outcome := Processed
	err := s.store.InTx(ctx, func(tx Tx) error {
		// Lock first: an unknown number leaves no inbox row, so the carrier may send it again.
		shipment, err := tx.LockByTracking(ctx, u.TrackingNumber)
		if err != nil {
			return err
		}
		first, err := tx.RecordInbox(ctx, u.EventID, carrierInbox)
		if err != nil {
			return err
		}
		var passed []domain.Status
		if first {
			passed = shipment.Advance(u.Status)
		}
		if len(passed) == 0 {
			outcome = Duplicate
			return nil
		}
		if err := tx.SetStatus(ctx, shipment.ID, shipment.Status); err != nil {
			return err
		}
		for _, status := range passed {
			if err := tx.Publish(ctx, trackingEvent(shipment, status, u)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

func trackingEvent(s domain.Shipment, status domain.Status, u CarrierUpdate) OutgoingEvent {
	e := OutgoingEvent{OrderID: s.OrderID, CorrelationID: s.CorrelationID, CausationID: u.EventID,
		Payload: map[string]any{"orderId": s.OrderID, "shipmentId": s.ID}}
	at := u.OccurredAt.UTC().Truncate(time.Millisecond)
	if status == domain.Delivered {
		e.Type = "ShipmentDelivered"
		e.Payload["deliveredAt"] = at
		return e
	}
	e.Type = "ShipmentDispatched"
	e.Payload["carrier"], e.Payload["trackingNumber"], e.Payload["dispatchedAt"] = s.Booking.Carrier, s.Booking.TrackingNumber, at
	return e
}
