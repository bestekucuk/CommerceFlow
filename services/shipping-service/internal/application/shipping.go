// Package application holds the shipping use cases and the ports they need. It depends on
// domain only.
package application

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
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
	orderConfirmedInbox    = "shipping-service.order-confirmed"
	orderCancellationInbox = "shipping-service.order-cancellation"
	carrierInbox           = "shipping-service.carrier"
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

// OrderCancellationRequested asks shipping to stop the order's parcel (ADR-0016).
type OrderCancellationRequested struct {
	Meta
	OrderID string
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
	// TooLate: a cancellation came after the parcel left. Nothing changed, nothing is sent:
	// ShipmentDispatched already says so.
	TooLate Outcome = "too_late"
	// Cancelled: the order's cancellation is on record, so nothing was shipped (OrderConfirmed
	// after a cancellation) or a carrier message was ignored (update of a cancelled shipment).
	Cancelled Outcome = "cancelled"
)

// Tx is one database transaction.
type Tx interface {
	// RecordInbox returns true if the message is new, false if it was handled before.
	RecordInbox(ctx context.Context, messageID, consumer string) (first bool, err error)
	// AddShipment returns false if the order already has a shipment.
	AddShipment(ctx context.Context, s domain.Shipment) (added bool, err error)
	// LockOrder takes a lock on the order for the rest of the transaction. Creating and
	// cancelling a shipment both start with it: without it each could miss the other's row,
	// which is not committed yet.
	LockOrder(ctx context.Context, orderID string) error
	// MarkOrderCancelled records that the order was cancelled, with the time `at`, and returns
	// the time stored by the first call. It is kept even when no shipment exists, so a late
	// OrderConfirmed cannot ship the order, and a repeated answer can carry the original time.
	MarkOrderCancelled(ctx context.Context, orderID string, at time.Time) (time.Time, error)
	IsOrderCancelled(ctx context.Context, orderID string) (bool, error)
	// LockByOrder reads the order's shipment and locks its row; ErrNotFound if there is none.
	LockByOrder(ctx context.Context, orderID string) (domain.Shipment, error)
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
	// CancelBooking withdraws a booking that will not be used. Cancelling an unknown or
	// already cancelled booking is not an error.
	CancelBooking(ctx context.Context, shipmentID string) error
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
	// A cheap read first: no booking for an order that is already cancelled. The check inside
	// the transaction below is the one that counts.
	if cancelled, err := s.orderCancelled(ctx, e.OrderID); err != nil {
		return "", err
	} else if cancelled {
		return Cancelled, nil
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
	bookingUnused := false
	err = s.store.InTx(ctx, func(tx Tx) error {
		if err := tx.LockOrder(ctx, e.OrderID); err != nil {
			return err
		}
		first, err := tx.RecordInbox(ctx, e.EventID, orderConfirmedInbox)
		if err != nil {
			return err
		}
		if !first {
			outcome = Duplicate
			return nil
		}
		cancelled, err := tx.IsOrderCancelled(ctx, e.OrderID)
		if err != nil {
			return err
		}
		if cancelled { // the cancellation came while we were booking: nothing ships
			outcome = Cancelled
			bookingUnused = true
			return nil
		}
		added, err := tx.AddShipment(ctx, shipment)
		if err != nil {
			return err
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
	if bookingUnused {
		// The record is handled either way: a booking that cannot be withdrawn is only logged.
		if err := s.carrier.CancelBooking(ctx, id); err != nil {
			slog.WarnContext(ctx, "could not withdraw a booking of a cancelled order", "order_id", e.OrderID, "shipment_id", id, "err", err)
		}
	}
	return outcome, nil
}

// orderCancelled reads whether the order's cancellation is on record.
func (s *Shipping) orderCancelled(ctx context.Context, orderID string) (cancelled bool, err error) {
	err = s.store.InTx(ctx, func(tx Tx) (err error) {
		cancelled, err = tx.IsOrderCancelled(ctx, orderID)
		return err
	})
	return cancelled, err
}

// CancelShipment handles OrderCancellationRequested: the shipment is stopped if it has not
// left, and ShipmentCancelled says so. With no shipment yet, the request is remembered and
// ShipmentCancelled carries no shipment id. A shipment that is already dispatched or delivered
// sends nothing new. Cancelling and dispatching lock the same shipment row, so exactly one of
// them wins. A repeated request under a new event id repeats the answer; under the same id
// it is a duplicate.
func (s *Shipping) CancelShipment(ctx context.Context, e OrderCancellationRequested) (Outcome, error) {
	switch {
	case e.EventType != "OrderCancellationRequested" || e.SchemaVersion != 1:
		return "", fmt.Errorf("%w: %s v%d", ErrInvalid, e.EventType, e.SchemaVersion)
	case !uuidPattern.MatchString(e.EventID) || !uuidPattern.MatchString(e.OrderID):
		return "", fmt.Errorf("%w: event id %q or order id %q is not a UUID", ErrInvalid, e.EventID, e.OrderID)
	case e.AggregateID != e.OrderID:
		return "", fmt.Errorf("%w: aggregate %q is not order %q", ErrInvalid, e.AggregateID, e.OrderID)
	}
	outcome := Processed
	err := s.store.InTx(ctx, func(tx Tx) error {
		if err := tx.LockOrder(ctx, e.OrderID); err != nil {
			return err
		}
		first, err := tx.RecordInbox(ctx, e.EventID, orderCancellationInbox)
		if err != nil {
			return err
		}
		if !first {
			outcome = Duplicate
			return nil
		}
		// The marker is written only when the order is cancelled, not when it is too late.
		answer := func(shipmentID any) error {
			at, err := tx.MarkOrderCancelled(ctx, e.OrderID, s.now().UTC().Truncate(time.Millisecond))
			if err != nil {
				return err
			}
			return tx.Publish(ctx, OutgoingEvent{Type: "ShipmentCancelled", OrderID: e.OrderID, CorrelationID: e.CorrelationID, CausationID: e.EventID,
				Payload: map[string]any{"orderId": e.OrderID, "shipmentId": shipmentID, "cancelledAt": at.UTC().Truncate(time.Millisecond)}})
		}
		shipment, err := tx.LockByOrder(ctx, e.OrderID)
		switch {
		case errors.Is(err, ErrNotFound):
			return answer(nil) // no shipment existed
		case err != nil:
			return err
		}
		switch shipment.Status {
		case domain.Created:
			shipment.Cancel()
			if err := tx.SetStatus(ctx, shipment.ID, shipment.Status); err != nil {
				return err
			}
			return answer(shipment.ID)
		case domain.Cancelled:
			return answer(shipment.ID) // an earlier request did it: answer again, with its time
		case domain.Dispatched, domain.Delivered:
			outcome = TooLate
			return nil
		default:
			return fmt.Errorf("%w: shipment %s has status %q", ErrInternal, shipment.ID, shipment.Status)
		}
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
		switch shipment.Status {
		case domain.Created, domain.Dispatched, domain.Delivered:
		case domain.Cancelled:
			// Nothing to apply, and no inbox row: the message has no effect at all.
			outcome = Cancelled
			return nil
		default:
			return fmt.Errorf("%w: shipment %s has status %q", ErrInternal, shipment.ID, shipment.Status)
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
