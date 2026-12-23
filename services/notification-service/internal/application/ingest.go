package application

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

var (
	// ErrInvalid marks input that can never be processed (dead letter). Its messages name
	// fields, never values.
	ErrInvalid = errors.New("invalid message")
	// ErrInternal marks a fault that no retry clears, such as a value the database refuses.
	ErrInternal = errors.New("permanent internal failure")
)

// InboxConsumer is the inbox name of this service: one row per event.
const InboxConsumer = "notification-service"

// Outcome says what handling an event did.
type Outcome string

const (
	Processed Outcome = "processed"
	Duplicate Outcome = "duplicate"
	// BeforeActivation and ExpiredOnArrival: projections are updated, no mail is created.
	// The first is history from before the service went live, the second an event that was
	// consumed domain.MaxAge or more after it happened.
	BeforeActivation Outcome = "before_activation"
	ExpiredOnArrival Outcome = "expired_on_arrival"
)

// Meta is the envelope of an incoming event.
type Meta struct {
	EventID, EventType, AggregateID, CorrelationID string
	SchemaVersion                                  int
	OccurredAt                                     time.Time
}

// Contact is CustomerRegistered or CustomerContactChanged.
type Contact struct {
	Meta
	CustomerID, Email string
}

// OrderPlaced is OrderCreated; CustomerID is nil for guest checkout.
type OrderPlaced struct {
	Meta
	OrderID    string
	CustomerID *string
}

// Notice is an event that a mail reports.
type Notice struct {
	Meta
	OrderID string
	Type    domain.Type
	Data    domain.Data
	// CustomerID is the buyer, when the event names one (OrderConfirmed).
	CustomerID *string
}

// NewNotification is a mail to be sent. It holds no address.
type NewNotification struct {
	EventID, OrderID string
	Type             domain.Type
	Data             domain.Data
	ExpiresAt        time.Time
}

// Tx is one database transaction.
type Tx interface {
	// RecordInbox returns true when the message is new.
	RecordInbox(ctx context.Context, messageID, consumer string) (bool, error)
	// UpsertContact keeps the address of the newest event.
	UpsertContact(ctx context.Context, customerID, email string, asOf time.Time) error
	SetOrderCustomer(ctx context.Context, orderID string, customerID *string) error
	// AddOrderCustomer records the buyer of an order that is not known yet.
	AddOrderCustomer(ctx context.Context, orderID, customerID string) error
	// ActivatedAt is when this service went live (set by the migration).
	ActivatedAt(ctx context.Context) (time.Time, error)
	AddNotification(ctx context.Context, n NewNotification) error
}

// Store runs a function in one transaction.
type Store interface {
	InTx(ctx context.Context, fn func(Tx) error) error
}

// Ingest turns events into projections and pending notifications. It never sends.
type Ingest struct {
	store Store
	now   func() time.Time
}

// NewIngest returns the use case.
func NewIngest(store Store, now func() time.Time) *Ingest { return &Ingest{store: store, now: now} }

// Contact records a customer's address.
func (i *Ingest) Contact(ctx context.Context, c Contact) (Outcome, error) {
	if err := i.check(c.Meta, "customerId", c.CustomerID); err != nil {
		return "", err
	}
	return i.once(ctx, c.Meta, func(tx Tx) (Outcome, error) {
		return Processed, tx.UpsertContact(ctx, c.CustomerID, c.Email, c.OccurredAt)
	})
}

// OrderPlaced records who placed an order.
func (i *Ingest) OrderPlaced(ctx context.Context, o OrderPlaced) (Outcome, error) {
	if err := i.check(o.Meta, "orderId", o.OrderID); err != nil {
		return "", err
	}
	if o.CustomerID != nil && !uuid.MatchString(*o.CustomerID) {
		return "", fmt.Errorf("%w: customerId is not a UUID", ErrInvalid)
	}
	return i.once(ctx, o.Meta, func(tx Tx) (Outcome, error) {
		return Processed, tx.SetOrderCustomer(ctx, o.OrderID, o.CustomerID)
	})
}

// Notify records that a mail is due for an event.
func (i *Ingest) Notify(ctx context.Context, n Notice) (Outcome, error) {
	if err := i.check(n.Meta, "orderId", n.OrderID); err != nil {
		return "", err
	}
	if n.CustomerID != nil && !uuid.MatchString(*n.CustomerID) {
		return "", fmt.Errorf("%w: customerId is not a UUID", ErrInvalid)
	}
	return i.once(ctx, n.Meta, func(tx Tx) (Outcome, error) {
		// In case OrderCreated never arrives. A null customerId is not taken to mean a guest
		// here: it is also the field's default, and only OrderCreated records that.
		if n.CustomerID != nil {
			if err := tx.AddOrderCustomer(ctx, n.OrderID, *n.CustomerID); err != nil {
				return "", err
			}
		}
		activated, err := tx.ActivatedAt(ctx)
		if err != nil {
			return "", err
		}
		switch domain.AgeOf(n.OccurredAt, activated, i.now()) {
		case domain.BeforeActivation:
			return BeforeActivation, nil
		case domain.ExpiredOnArrival:
			return ExpiredOnArrival, nil
		}
		return Processed, tx.AddNotification(ctx, NewNotification{EventID: n.EventID, OrderID: n.OrderID, Type: n.Type,
			Data: n.Data.Sanitized(), ExpiresAt: n.OccurredAt.Add(domain.MaxAge)})
	})
}

// once runs effect in the transaction that records the event in the inbox.
func (i *Ingest) once(ctx context.Context, m Meta, effect func(Tx) (Outcome, error)) (Outcome, error) {
	var out Outcome
	err := i.store.InTx(ctx, func(tx Tx) error {
		fresh, err := tx.RecordInbox(ctx, m.EventID, InboxConsumer)
		if err != nil {
			return err
		}
		if !fresh {
			out = Duplicate
			return nil
		}
		out, err = effect(tx)
		return err
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (i *Ingest) check(m Meta, field, value string) error {
	switch {
	case m.OccurredAt.After(i.now().Add(domain.MaxClockSkew)):
		return fmt.Errorf("%w: occurredAt is in the future", ErrInvalid)
	case m.SchemaVersion != 1:
		return fmt.Errorf("%w: unsupported schema version %d", ErrInvalid, m.SchemaVersion)
	case !uuid.MatchString(m.EventID):
		return fmt.Errorf("%w: eventId is not a UUID", ErrInvalid)
	case !uuid.MatchString(value):
		return fmt.Errorf("%w: %s is not a UUID", ErrInvalid, field)
	case value != m.AggregateID:
		return fmt.Errorf("%w: aggregateId differs from %s", ErrInvalid, field)
	}
	return nil
}
