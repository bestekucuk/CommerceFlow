package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

// OutboxEncoder serializes an outgoing event (Confluent-framed Avro).
type OutboxEncoder interface {
	Encode(ctx context.Context, e application.OutgoingEvent, eventID string, occurredAt time.Time) ([]byte, error)
}

// Store implements application.Store with pgx transactions.
type Store struct {
	pool    *pgxpool.Pool
	encoder OutboxEncoder
	now     func() time.Time
}

// NewStore returns a store backed by the pool. Events go to the outbox, encoded by enc.
func NewStore(pool *pgxpool.Pool, enc OutboxEncoder, now func() time.Time) *Store {
	return &Store{pool: pool, encoder: enc, now: now}
}

// InTx runs fn in one READ COMMITTED transaction. A data error (SQLSTATE class 22), an
// integrity violation (class 23) or a program limit exceeded (class 54, such as a value too
// large for an index) cannot clear on a retry: it is permanent (application.ErrInternal). A
// unique violation (23505) is not: two consumers may overlap briefly during a rebalance, and
// the retry finds the row the other one wrote.
func (s *Store) InTx(ctx context.Context, fn func(application.Tx) error) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(&pgTx{tx: tx, store: s}) })
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && permanentCode(pgErr.Code) {
		return fmt.Errorf("%w: %v", application.ErrInternal, err)
	}
	return err
}

// permanentCode says whether a SQLSTATE fails the same way on every retry.
func permanentCode(code string) bool {
	if code == "23505" {
		return false
	}
	return strings.HasPrefix(code, "22") || strings.HasPrefix(code, "23") || strings.HasPrefix(code, "54")
}

type pgTx struct {
	tx    pgx.Tx
	store *Store
}

// RecordInbox returns true when the message is new, which is the opposite of the inventory
// service's meaning; application.Tx documents this one.
func (t *pgTx) RecordInbox(ctx context.Context, messageID, consumer string) (bool, error) {
	tag, err := t.tx.Exec(ctx,
		`INSERT INTO inbox (message_id, consumer) VALUES ($1, $2) ON CONFLICT DO NOTHING`, messageID, consumer)
	if err != nil {
		return false, fmt.Errorf("inbox insert: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// AddShipment inserts the shipment and its lines. The table has three unique keys; only
// "this order already has a shipment" is a duplicate (also when another transaction for the
// same order commits first: the insert waits for it, then finds its row). An id or tracking
// number that belongs to another order can never clear: it is permanent (ErrInternal), so the
// message lands on the dead-letter topic and the order does not silently go without one.
func (t *pgTx) AddShipment(ctx context.Context, s domain.Shipment) (bool, error) {
	tag, err := t.tx.Exec(ctx, `
		INSERT INTO shipment (id, order_id, carrier, tracking_number, status, correlation_id)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		s.ID, s.OrderID, s.Booking.Carrier, s.Booking.TrackingNumber, string(s.Status), s.CorrelationID)
	if err != nil {
		return false, fmt.Errorf("insert shipment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := t.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM shipment WHERE order_id = $1)`, s.OrderID).Scan(&exists); err != nil {
			return false, fmt.Errorf("check shipment of order: %w", err)
		}
		if exists {
			return false, nil
		}
		return false, fmt.Errorf("%w: shipment id %s or tracking number %s already belongs to another order", application.ErrInternal, s.ID, s.Booking.TrackingNumber)
	}
	for _, l := range s.Lines {
		if _, err := t.tx.Exec(ctx, `INSERT INTO shipment_line (shipment_id, sku, quantity) VALUES ($1, $2, $3)`,
			s.ID, l.SKU, l.Quantity); err != nil {
			return false, fmt.Errorf("insert shipment line %s: %w", l.SKU, err)
		}
	}
	return true, nil
}

// LockOrder takes a transaction-scoped advisory lock keyed by the order id.
func (t *pgTx) LockOrder(ctx context.Context, orderID string) error {
	if _, err := t.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, orderID); err != nil {
		return fmt.Errorf("lock order: %w", err)
	}
	return nil
}

// MarkOrderCancelled stores the marker and returns the time of the first call: a repeat leaves
// the stored row as it is (the no-op update only makes RETURNING give it back).
func (t *pgTx) MarkOrderCancelled(ctx context.Context, orderID string, at time.Time) (time.Time, error) {
	var first time.Time
	err := t.tx.QueryRow(ctx, `
		INSERT INTO cancelled_order (order_id, created_at) VALUES ($1, $2)
		ON CONFLICT (order_id) DO UPDATE SET order_id = EXCLUDED.order_id
		RETURNING created_at`, orderID, at).Scan(&first)
	if err != nil {
		return time.Time{}, fmt.Errorf("mark order cancelled: %w", err)
	}
	return first, nil
}

func (t *pgTx) IsOrderCancelled(ctx context.Context, orderID string) (bool, error) {
	var cancelled bool
	if err := t.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cancelled_order WHERE order_id = $1)`, orderID).Scan(&cancelled); err != nil {
		return false, fmt.Errorf("check cancelled order: %w", err)
	}
	return cancelled, nil
}

func (t *pgTx) LockByOrder(ctx context.Context, orderID string) (domain.Shipment, error) {
	return t.lockOne(ctx, `order_id = $1`, orderID)
}

func (t *pgTx) LockByTracking(ctx context.Context, trackingNumber string) (domain.Shipment, error) {
	return t.lockOne(ctx, `tracking_number = $1`, trackingNumber)
}

// lockOne reads one shipment by a condition on a unique column and locks its row.
func (t *pgTx) lockOne(ctx context.Context, condition string, arg any) (domain.Shipment, error) {
	var s domain.Shipment
	var status string
	err := t.tx.QueryRow(ctx, `
		SELECT id::text, order_id::text, carrier, tracking_number, status, correlation_id
		FROM shipment WHERE `+condition+` FOR UPDATE`, arg).
		Scan(&s.ID, &s.OrderID, &s.Booking.Carrier, &s.Booking.TrackingNumber, &status, &s.CorrelationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Shipment{}, application.ErrNotFound
	}
	if err != nil {
		return domain.Shipment{}, fmt.Errorf("lock shipment: %w", err)
	}
	s.Status = domain.Status(status)
	return s, nil
}

func (t *pgTx) SetStatus(ctx context.Context, shipmentID string, status domain.Status) error {
	if _, err := t.tx.Exec(ctx, `UPDATE shipment SET status = $2, updated_at = now() WHERE id = $1`, shipmentID, string(status)); err != nil {
		return fmt.Errorf("set shipment status: %w", err)
	}
	return nil
}

// Publish writes the event to the outbox in this transaction, with the current trace
// context so the trace continues through Debezium and Kafka. The key is the order id.
func (t *pgTx) Publish(ctx context.Context, e application.OutgoingEvent) error {
	id, err := newID()
	if err != nil {
		return err
	}
	now := t.store.now().UTC().Truncate(time.Millisecond)
	payload, err := t.store.encoder.Encode(ctx, e, id, now)
	if err != nil {
		return err
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	var traceParent any
	if tp := carrier.Get("traceparent"); tp != "" {
		traceParent = tp
	}
	if _, err := t.tx.Exec(ctx, `
		INSERT INTO outbox (id, aggregate_type, aggregate_id, type, topic, payload, occurred_at, trace_parent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, application.AggregateType, e.OrderID, e.Type, application.EventsTopic, payload, now, traceParent); err != nil {
		return fmt.Errorf("insert outbox: %w", err)
	}
	return nil
}

// OpenShipments returns shipments still on their way (CREATED or DISPATCHED) last changed
// before `before`, oldest first. Cancelled shipments are not open: they are the oldest rows,
// and enough of them would fill every batch and stop the simulator.
func (s *Store) OpenShipments(ctx context.Context, before time.Time, limit int) ([]domain.Shipment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, order_id::text, carrier, tracking_number, status, correlation_id
		FROM shipment WHERE status IN ('CREATED', 'DISPATCHED') AND updated_at < $1 ORDER BY updated_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("open shipments: %w", err)
	}
	defer rows.Close()
	var out []domain.Shipment
	for rows.Next() {
		var sh domain.Shipment
		var status string
		if err := rows.Scan(&sh.ID, &sh.OrderID, &sh.Booking.Carrier, &sh.Booking.TrackingNumber, &status, &sh.CorrelationID); err != nil {
			return nil, err
		}
		sh.Status = domain.Status(status)
		out = append(out, sh)
	}
	return out, rows.Err()
}

// newID returns a random UUID (version 4).
func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("new id: %w", err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
