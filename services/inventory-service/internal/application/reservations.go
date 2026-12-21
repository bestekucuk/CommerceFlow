package application

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

// Topics this service publishes to (through its outbox) for the order saga.
const (
	EventsTopic = "cf.inventory.events.v1"
	// aggregateType header/metadata of inventory replies; the key is the order id.
	replyAggregateType = "inventory"
)

// OutcomeInconsistent marks a message that was answered but reveals a saga inconsistency
// (confirm without an active reservation, release of committed stock, a retry whose lines
// differ). The consumer logs it at WARN and counts it; it is not retried.
const OutcomeInconsistent Outcome = "inconsistent"

// maxOnHand is the largest value of the PostgreSQL int column on_hand.
const maxOnHand = math.MaxInt32

// Inbox consumer names, one per handler, so each handler deduplicates independently.
const (
	ConsumerReserve = "inventory-service.reserve-inventory"
	ConsumerRelease = "inventory-service.release-inventory"
	ConsumerCommit  = "inventory-service.order-confirmed"
	ConsumerCancel  = "inventory-service.order-cancelled"
)

// OrderCancelled returns the stock of a cancelled order (shipping confirmed the parcel did not leave).
type OrderCancelled struct {
	MessageMeta
	OrderID string
}

// MessageMeta is the envelope of an incoming command or event.
type MessageMeta struct {
	EventID       string
	EventType     string
	AggregateID   string
	SchemaVersion int
	CorrelationID string
}

// ReserveInventory asks to reserve every line for an order, or nothing.
type ReserveInventory struct {
	MessageMeta
	OrderID string
	Lines   []domain.Line
}

// ReleaseInventory asks to give back the order's reservation (saga compensation).
type ReleaseInventory struct {
	MessageMeta
	OrderID string
	Reason  string
}

// OrderConfirmed is the saga pivot: the reservation becomes a stock decrement.
type OrderConfirmed struct {
	MessageMeta
	OrderID       string
	ReservationID string
}

// OutgoingEvent is a reply written to the outbox in the same transaction as the state
// change. Payload uses the contract's field names; the adapter adds the metadata envelope
// and encodes it with the registered schema.
type OutgoingEvent struct {
	EventType     string
	Topic         string
	AggregateType string
	Key           string
	CorrelationID string
	CausationID   string
	Payload       map[string]any
}

// StockTx is the unit of work for stock and reservation changes.
type StockTx interface {
	RecordInbox(ctx context.Context, messageID, consumer string) (duplicate bool, err error)
	// LockStock reads and row-locks the given SKUs (in SKU order); missing SKUs are absent.
	LockStock(ctx context.Context, skus []domain.SKU) (map[domain.SKU]domain.StockItem, error)
	// SaveStock writes on_hand and reserved and increments the version.
	SaveStock(ctx context.Context, item domain.StockItem) error
	FindReservation(ctx context.Context, orderID string) (*domain.Reservation, error)
	InsertReservation(ctx context.Context, r domain.Reservation) error
	SetReservationStatus(ctx context.Context, id string, status domain.ReservationStatus) error
	// DueReservations returns order ids of ACTIVE reservations past their deadline, locked
	// and skipping rows other workers hold (FOR UPDATE SKIP LOCKED).
	DueReservations(ctx context.Context, now time.Time, limit int) ([]string, error)
	Publish(ctx context.Context, e OutgoingEvent) error
}

// StockStore runs fn in one transaction.
type StockStore interface {
	InStockTx(ctx context.Context, fn func(StockTx) error) error
}

func validateMeta(m MessageMeta, wantType, orderID string) error {
	switch {
	case m.EventType != wantType:
		return fmt.Errorf("%w: unexpected message type %q", ErrInvalidEvent, m.EventType)
	case m.SchemaVersion != 1:
		return fmt.Errorf("%w: unsupported schema version %d", ErrInvalidEvent, m.SchemaVersion)
	case !uuidPattern.MatchString(m.EventID):
		return fmt.Errorf("%w: event id %q is not a UUID", ErrInvalidEvent, m.EventID)
	case !uuidPattern.MatchString(orderID):
		return fmt.Errorf("%w: order id %q is not a UUID", ErrInvalidEvent, orderID)
	case m.AggregateID != orderID:
		return fmt.Errorf("%w: aggregate id %q does not match order id %q", ErrInvalidEvent, m.AggregateID, orderID)
	}
	return nil
}

func reply(eventType string, cause MessageMeta, orderID string, payload map[string]any) OutgoingEvent {
	payload["orderId"] = orderID
	return OutgoingEvent{EventType: eventType, Topic: EventsTopic, AggregateType: replyAggregateType, Key: orderID,
		CorrelationID: cause.CorrelationID, CausationID: cause.EventID, Payload: payload}
}

func linesPayload(lines []domain.Line) []map[string]any {
	out := make([]map[string]any, 0, len(lines))
	for _, l := range lines {
		out = append(out, map[string]any{"sku": string(l.SKU), "quantity": l.Quantity})
	}
	return out
}

// Reservations handles the saga commands and the confirmation event.
type Reservations struct {
	store StockStore
	now   func() time.Time
	ttl   time.Duration
}

// NewReservations returns the use cases; ttl bounds how long an unconfirmed reservation is held.
func NewReservations(store StockStore, now func() time.Time, ttl time.Duration) *Reservations {
	return &Reservations{store: store, now: now, ttl: ttl}
}

// Reserve reserves all lines or none and always replies (StockReserved or
// StockReservationFailed). A second command for an order that already has a reservation
// gets the same answer again instead of a second reservation.
func (u *Reservations) Reserve(ctx context.Context, c ReserveInventory) (Outcome, error) {
	if err := validateMeta(c.MessageMeta, "ReserveInventory", c.OrderID); err != nil {
		return "", err
	}
	lines, err := domain.ParseLines(c.Lines)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	outcome := OutcomeProcessed
	err = u.store.InStockTx(ctx, func(tx StockTx) error {
		if dup, err := tx.RecordInbox(ctx, c.EventID, ConsumerReserve); err != nil || dup {
			if dup {
				outcome = OutcomeDuplicate
			}
			return err
		}
		if existing, err := tx.FindReservation(ctx, c.OrderID); err != nil {
			return err
		} else if existing != nil {
			if !sameLines(existing.Lines, lines) {
				outcome = OutcomeInconsistent // the earlier answer stands; the order must not change its lines
			}
			return tx.Publish(ctx, answerFor(c.MessageMeta, *existing))
		}
		stock, err := tx.LockStock(ctx, skusOf(lines))
		if err != nil {
			return err
		}
		if reason, short := domain.CheckAvailability(stock, lines); reason != "" {
			unavailable := make([]map[string]any, 0, len(short))
			for _, s := range short {
				unavailable = append(unavailable, map[string]any{"sku": string(s.SKU), "requested": s.Requested, "available": s.Available})
			}
			return tx.Publish(ctx, reply("StockReservationFailed", c.MessageMeta, c.OrderID,
				map[string]any{"reason": string(reason), "unavailable": unavailable}))
		}
		for _, l := range lines {
			item := stock[l.SKU]
			item.Reserved += l.Quantity
			if err := tx.SaveStock(ctx, item); err != nil {
				return err
			}
		}
		r := domain.Reservation{ID: NewID(), OrderID: c.OrderID, Status: domain.ReservationActive,
			Lines: lines, ExpiresAt: u.now().Add(u.ttl).Truncate(time.Millisecond)}
		if err := tx.InsertReservation(ctx, r); err != nil {
			return err
		}
		return tx.Publish(ctx, answerFor(c.MessageMeta, r))
	})
	return outcome, err
}

// answerFor repeats the outcome of an existing reservation.
func answerFor(cause MessageMeta, r domain.Reservation) OutgoingEvent {
	if r.Status == domain.ReservationReleased {
		// the saga already gave this reservation back; a late retry must not revive it
		return reply("StockReservationFailed", cause, r.OrderID,
			map[string]any{"reason": "UNKNOWN", "unavailable": []map[string]any{}})
	}
	return reply("StockReserved", cause, r.OrderID, map[string]any{
		"reservationId": r.ID, "lines": linesPayload(r.Lines), "expiresAt": r.ExpiresAt,
	})
}

// Release gives back an ACTIVE reservation and always replies StockReleased, also when
// nothing was reserved (participants must answer compensation, ADR-0009).
func (u *Reservations) Release(ctx context.Context, c ReleaseInventory) (Outcome, error) {
	if err := validateMeta(c.MessageMeta, "ReleaseInventory", c.OrderID); err != nil {
		return "", err
	}
	reason := "UNKNOWN"
	switch c.Reason {
	case "SAGA_COMPENSATION", "ORDER_CANCELLED":
		reason = c.Reason
	}
	outcome := OutcomeProcessed
	err := u.store.InStockTx(ctx, func(tx StockTx) error {
		if dup, err := tx.RecordInbox(ctx, c.EventID, ConsumerRelease); err != nil || dup {
			if dup {
				outcome = OutcomeDuplicate
			}
			return err
		}
		r, err := tx.FindReservation(ctx, c.OrderID)
		if err != nil {
			return err
		}
		if r == nil {
			return tx.Publish(ctx, reply("StockReleased", c.MessageMeta, c.OrderID, map[string]any{"reservationId": nil, "reason": reason}))
		}
		if r.Status == domain.ReservationActive {
			if err := u.adjust(ctx, tx, r.Lines, func(it *domain.StockItem, q int) { it.Reserved -= q }); err != nil {
				return err
			}
			if err := tx.SetReservationStatus(ctx, r.ID, domain.ReservationReleased); err != nil {
				return err
			}
		}
		if r.Status == domain.ReservationCommitted {
			// Confirmed orders are not compensated by the saga (cancellation is a separate flow,
			// OrderCancelled -> ReturnStock, CF-062): nothing is released, so the reply carries no reservation id.
			outcome = OutcomeInconsistent
			return tx.Publish(ctx, reply("StockReleased", c.MessageMeta, c.OrderID, map[string]any{"reservationId": nil, "reason": "UNKNOWN"}))
		}
		// ACTIVE (just released) or RELEASED (answer again)
		return tx.Publish(ctx, reply("StockReleased", c.MessageMeta, c.OrderID, map[string]any{"reservationId": r.ID, "reason": reason}))
	})
	return outcome, err
}

// ReturnStock answers OrderCancelled (ADR-0016, CF-062): the order's reservation becomes
// RELEASED under its row lock and the stock goes back in the same transaction, so a
// duplicate, a parallel delivery or a second event id returns nothing twice.
//   - COMMITTED: on_hand += quantity (the stock had left at confirmation).
//   - ACTIVE (OrderConfirmed not handled yet): reserved -= quantity. The RELEASED status
//     then keeps a late OrderConfirmed from taking the stock.
//   - RELEASED: nothing changes; the answer is repeated.
//   - none: nothing changes.
//
// ACTIVE and none are saga inconsistencies (a confirmed order held stock and its
// OrderConfirmed should have been handled first): answered and changed as above, but the
// outcome is OutcomeInconsistent. A return that would overflow the on_hand column is a
// permanent error (dead letter), never retried.
//
// It always replies StockReleased(ORDER_CANCELLED); the reservation id is null when the
// order never held stock.
func (u *Reservations) ReturnStock(ctx context.Context, e OrderCancelled) (Outcome, error) {
	if err := validateMeta(e.MessageMeta, "OrderCancelled", e.OrderID); err != nil {
		return "", err
	}
	outcome := OutcomeProcessed
	err := u.store.InStockTx(ctx, func(tx StockTx) error {
		if dup, err := tx.RecordInbox(ctx, e.EventID, ConsumerCancel); err != nil || dup {
			if dup {
				outcome = OutcomeDuplicate
			}
			return err
		}
		r, err := tx.FindReservation(ctx, e.OrderID) // locks the reservation row
		if err != nil {
			return err
		}
		var reservationID any
		if r == nil {
			outcome = OutcomeInconsistent // a confirmed order always held stock; answer, flag, change nothing
		} else {
			reservationID = r.ID
			switch r.Status {
			case domain.ReservationCommitted:
				if err := u.adjust(ctx, tx, r.Lines, func(it *domain.StockItem, q int) { it.OnHand += q }); err != nil {
					return err
				}
			case domain.ReservationActive:
				outcome = OutcomeInconsistent // OrderConfirmed was not handled before the cancellation
				if err := u.adjust(ctx, tx, r.Lines, func(it *domain.StockItem, q int) { it.Reserved -= q }); err != nil {
					return err
				}
			}
			if r.Status != domain.ReservationReleased {
				if err := tx.SetReservationStatus(ctx, r.ID, domain.ReservationReleased); err != nil {
					return err
				}
			}
		}
		return tx.Publish(ctx, reply("StockReleased", e.MessageMeta, e.OrderID, map[string]any{"reservationId": reservationID, "reason": "ORDER_CANCELLED"}))
	})
	return outcome, err
}

// Commit turns the order's ACTIVE reservation into a stock decrement after OrderConfirmed.
// Nothing is published (StockLevelChanged comes with the catalog read model, CF-072).
func (u *Reservations) Commit(ctx context.Context, e OrderConfirmed) (Outcome, error) {
	if err := validateMeta(e.MessageMeta, "OrderConfirmed", e.OrderID); err != nil {
		return "", err
	}
	outcome := OutcomeProcessed
	err := u.store.InStockTx(ctx, func(tx StockTx) error {
		if dup, err := tx.RecordInbox(ctx, e.EventID, ConsumerCommit); err != nil || dup {
			if dup {
				outcome = OutcomeDuplicate
			}
			return err
		}
		r, err := tx.FindReservation(ctx, e.OrderID)
		if err != nil {
			return err
		}
		if r != nil && r.Status == domain.ReservationCommitted {
			return nil // already committed (a second OrderConfirmed with a new id)
		}
		if r == nil || r.Status != domain.ReservationActive {
			// A confirmed order without held stock (released or expired first): the stock
			// cannot be taken now without risking an oversell. Recorded, never retried.
			outcome = OutcomeInconsistent
			return nil
		}
		if err := u.adjust(ctx, tx, r.Lines, func(it *domain.StockItem, q int) { it.OnHand -= q; it.Reserved -= q }); err != nil {
			return err
		}
		return tx.SetReservationStatus(ctx, r.ID, domain.ReservationCommitted)
	})
	return outcome, err
}

func (u *Reservations) adjust(ctx context.Context, tx StockTx, lines []domain.Line, change func(*domain.StockItem, int)) error {
	stock, err := tx.LockStock(ctx, skusOf(lines))
	if err != nil {
		return err
	}
	for _, l := range lines {
		item, ok := stock[l.SKU]
		if !ok {
			return fmt.Errorf("%w: reservation line %s has no stock item", ErrInvalidEvent, l.SKU) // FK makes this impossible
		}
		change(&item, l.Quantity)
		if item.Reserved < 0 || item.OnHand < item.Reserved {
			// never retry into a broken state: dead-letter and alert
			return fmt.Errorf("%w: stock invariant broken for %s: onHand=%d reserved=%d", ErrInvalidEvent, l.SKU, item.OnHand, item.Reserved)
		}
		if item.OnHand > maxOnHand {
			return fmt.Errorf("%w: on-hand of %s would exceed the column limit: %d", ErrInvalidEvent, l.SKU, item.OnHand)
		}
		if err := tx.SaveStock(ctx, item); err != nil {
			return err
		}
	}
	return nil
}

// ExpireDue releases ACTIVE reservations whose deadline passed (at most limit per call)
// and replies StockReleased with reason EXPIRED, so stock is never held forever when the
// saga stops talking (crash, lost order). The order saga's own timeout is shorter than the
// reservation TTL, so in the normal case the saga releases first. Returns how many expired.
func (u *Reservations) ExpireDue(ctx context.Context, limit int) (int, error) {
	expired := 0
	err := u.store.InStockTx(ctx, func(tx StockTx) error {
		orders, err := tx.DueReservations(ctx, u.now(), limit)
		if err != nil {
			return err
		}
		for _, orderID := range orders {
			r, err := tx.FindReservation(ctx, orderID)
			if err != nil {
				return err
			}
			if r == nil || r.Status != domain.ReservationActive {
				continue
			}
			if err := u.adjust(ctx, tx, r.Lines, func(it *domain.StockItem, q int) { it.Reserved -= q }); err != nil {
				return err
			}
			if err := tx.SetReservationStatus(ctx, r.ID, domain.ReservationReleased); err != nil {
				return err
			}
			if err := tx.Publish(ctx, OutgoingEvent{EventType: "StockReleased", Topic: EventsTopic, AggregateType: replyAggregateType,
				Key: orderID, CorrelationID: orderID,
				Payload: map[string]any{"orderId": orderID, "reservationId": r.ID, "reason": "EXPIRED"}}); err != nil {
				return err
			}
			expired++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return expired, nil
}

func sameLines(a, b []domain.Line) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a { // both sorted by SKU
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func skusOf(lines []domain.Line) []domain.SKU {
	out := make([]domain.SKU, len(lines))
	for i, l := range lines {
		out[i] = l.SKU
	}
	return out
}

// ---------------------------------------------------------------- stock administration

// ErrPreconditionRequired: updating stock needs the version the caller saw.
var ErrPreconditionRequired = errors.New("If-Match is required")

// ErrVersionConflict: someone changed the stock item since the caller read it.
var ErrVersionConflict = errors.New("stock item was changed")

// AnyVersion as expected version means `If-Match: *` (any existing item).
const AnyVersion int64 = -1

// SetOnHand records a stock count for a SKU with optimistic concurrency.
func (u *Reservations) SetOnHand(ctx context.Context, sku string, onHand int, expectedVersion *int64) (domain.StockItem, error) {
	code, err := domain.ParseSKU(sku)
	if err != nil {
		return domain.StockItem{}, err
	}
	if expectedVersion == nil {
		return domain.StockItem{}, ErrPreconditionRequired
	}
	var saved domain.StockItem
	err = u.store.InStockTx(ctx, func(tx StockTx) error {
		stock, err := tx.LockStock(ctx, []domain.SKU{code})
		if err != nil {
			return err
		}
		item, ok := stock[code]
		if !ok {
			return domain.ErrNotFound
		}
		if *expectedVersion != AnyVersion && item.Version != *expectedVersion {
			return ErrVersionConflict
		}
		if item, err = item.SetOnHand(onHand); err != nil {
			return err
		}
		if err := tx.SaveStock(ctx, item); err != nil {
			return err
		}
		item.Version++
		saved = item
		return nil
	})
	return saved, err
}

// NewID returns a random (v4) UUID; used for reservations and outbox event ids.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
