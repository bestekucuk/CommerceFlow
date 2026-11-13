package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

// OutboxEncoder serializes an outgoing event (Confluent-framed Avro).
type OutboxEncoder interface {
	Encode(ctx context.Context, ev application.OutgoingEvent, eventID string, occurredAt time.Time) ([]byte, error)
}

// WithOutbox enables Publish: events are encoded and inserted into the outbox table in
// the caller's transaction; Debezium relays them to Kafka.
func (s *Store) WithOutbox(enc OutboxEncoder, now func() time.Time) *Store {
	s.encoder, s.now = enc, now
	return s
}

// InStockTx runs fn in one READ COMMITTED transaction (row locks provide the isolation the
// stock invariants need). Data errors are permanent, as in InTx.
func (s *Store) InStockTx(ctx context.Context, fn func(application.StockTx) error) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(&pgTx{tx: tx, store: s}) })
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "reservation_order_uq" {
		// two commands for one order raced (e.g. a rebalance overlap): retry; the retry finds
		// the winner's reservation and repeats its answer
		return fmt.Errorf("concurrent reservation for the same order: %w", err)
	}
	if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
		return fmt.Errorf("%w: %v", application.ErrInvalidEvent, err)
	}
	return err
}

func (t *pgTx) DueReservations(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := t.tx.Query(ctx, `
		SELECT order_id::text FROM reservation
		WHERE status = 'ACTIVE' AND expires_at < $1
		ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("due reservations: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (t *pgTx) LockStock(ctx context.Context, skus []domain.SKU) (map[domain.SKU]domain.StockItem, error) {
	codes := make([]string, len(skus))
	for i, s := range skus {
		codes[i] = string(s)
	}
	rows, err := t.tx.Query(ctx, `
		SELECT sku, product_id::text, on_hand, reserved, version FROM stock_item
		WHERE sku = ANY($1) ORDER BY sku FOR UPDATE`, codes)
	if err != nil {
		return nil, fmt.Errorf("lock stock: %w", err)
	}
	defer rows.Close()
	out := make(map[domain.SKU]domain.StockItem, len(skus))
	for rows.Next() {
		var it domain.StockItem
		var code string
		if err := rows.Scan(&code, &it.ProductID, &it.OnHand, &it.Reserved, &it.Version); err != nil {
			return nil, err
		}
		it.SKU = domain.SKU(code)
		out[it.SKU] = it
	}
	return out, rows.Err()
}

func (t *pgTx) SaveStock(ctx context.Context, it domain.StockItem) error {
	tag, err := t.tx.Exec(ctx, `
		UPDATE stock_item SET on_hand = $2, reserved = $3, version = version + 1
		WHERE sku = $1 AND version = $4`, string(it.SKU), it.OnHand, it.Reserved, it.Version)
	if err != nil {
		return fmt.Errorf("save stock %s: %w", it.SKU, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("save stock %s: row changed although locked", it.SKU)
	}
	return nil
}

func (t *pgTx) FindReservation(ctx context.Context, orderID string) (*domain.Reservation, error) {
	r := domain.Reservation{OrderID: orderID}
	var status string
	err := t.tx.QueryRow(ctx, `
		SELECT id::text, status, expires_at FROM reservation WHERE order_id = $1 FOR UPDATE`, orderID).
		Scan(&r.ID, &status, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find reservation: %w", err)
	}
	r.Status = domain.ReservationStatus(status)
	rows, err := t.tx.Query(ctx, `SELECT sku, quantity FROM reservation_line WHERE reservation_id = $1 ORDER BY sku`, r.ID)
	if err != nil {
		return nil, fmt.Errorf("reservation lines: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var l domain.Line
		var sku string
		if err := rows.Scan(&sku, &l.Quantity); err != nil {
			return nil, err
		}
		l.SKU = domain.SKU(sku)
		r.Lines = append(r.Lines, l)
	}
	return &r, rows.Err()
}

func (t *pgTx) InsertReservation(ctx context.Context, r domain.Reservation) error {
	if _, err := t.tx.Exec(ctx, `
		INSERT INTO reservation (id, order_id, status, expires_at) VALUES ($1, $2, $3, $4)`,
		r.ID, r.OrderID, string(r.Status), r.ExpiresAt); err != nil {
		return fmt.Errorf("insert reservation: %w", err)
	}
	for _, l := range r.Lines {
		if _, err := t.tx.Exec(ctx, `
			INSERT INTO reservation_line (reservation_id, sku, quantity) VALUES ($1, $2, $3)`,
			r.ID, string(l.SKU), l.Quantity); err != nil {
			return fmt.Errorf("insert reservation line: %w", err)
		}
	}
	return nil
}

func (t *pgTx) SetReservationStatus(ctx context.Context, id string, status domain.ReservationStatus) error {
	_, err := t.tx.Exec(ctx, `UPDATE reservation SET status = $2, updated_at = now() WHERE id = $1`, id, string(status))
	if err != nil {
		return fmt.Errorf("update reservation: %w", err)
	}
	return nil
}

// Publish writes the event to the outbox in this transaction, with the current trace
// context so the trace continues through Debezium and Kafka.
func (t *pgTx) Publish(ctx context.Context, e application.OutgoingEvent) error {
	if t.store == nil || t.store.encoder == nil {
		return errors.New("outbox not configured (Store.WithOutbox)")
	}
	id := application.NewID()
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
	_, err = t.tx.Exec(ctx, `
		INSERT INTO outbox (id, aggregate_type, aggregate_id, type, topic, payload, occurred_at, trace_parent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, e.AggregateType, e.Key, e.EventType, e.Topic, payload, now, traceParent)
	if err != nil {
		return fmt.Errorf("insert outbox: %w", err)
	}
	return nil
}

// StockList reads stock items: the given SKUs, or the first `limit` items by SKU.
func (s *Store) StockList(ctx context.Context, skus []string, limit int) ([]domain.StockItem, error) {
	var rows pgx.Rows
	var err error
	if len(skus) > 0 {
		rows, err = s.pool.Query(ctx, `
			SELECT sku, product_id::text, on_hand, reserved, version FROM stock_item WHERE sku = ANY($1) ORDER BY sku`, skus)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT sku, product_id::text, on_hand, reserved, version FROM stock_item ORDER BY sku LIMIT $1`, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list stock: %w", err)
	}
	defer rows.Close()
	var out []domain.StockItem
	for rows.Next() {
		var it domain.StockItem
		var code string
		if err := rows.Scan(&code, &it.ProductID, &it.OnHand, &it.Reserved, &it.Version); err != nil {
			return nil, err
		}
		it.SKU = domain.SKU(code)
		out = append(out, it)
	}
	return out, rows.Err()
}
