package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
)

// Store implements application.Store and application.Queue with pgx.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a store backed by the pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// InTx runs fn in one READ COMMITTED transaction.
func (s *Store) InTx(ctx context.Context, fn func(application.Tx) error) error {
	return safe(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(pgTx{tx}) }))
}

// safe replaces a server error by its SQLSTATE, because the server's message can quote a
// value, such as an address. A data error, an integrity violation or a program limit (classes
// 22, 23, 54) fails the same way on every retry; a unique violation does not.
func safe(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	cause := fmt.Errorf("database error SQLSTATE %s %s", pgErr.Code, pgErr.ConstraintName)
	if c := pgErr.Code; c != "23505" && (strings.HasPrefix(c, "22") || strings.HasPrefix(c, "23") || strings.HasPrefix(c, "54")) {
		return fmt.Errorf("%w: %w", application.ErrInternal, cause)
	}
	return cause
}

type pgTx struct{ tx pgx.Tx }

func (t pgTx) exec(ctx context.Context, what, sql string, args ...any) error {
	if _, err := t.tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func (t pgTx) RecordInbox(ctx context.Context, messageID, consumer string) (bool, error) {
	tag, err := t.tx.Exec(ctx,
		`INSERT INTO inbox (message_id, consumer) VALUES ($1, $2) ON CONFLICT DO NOTHING`, messageID, consumer)
	if err != nil {
		return false, fmt.Errorf("inbox insert: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (t pgTx) UpsertContact(ctx context.Context, customerID, email string, asOf time.Time) error {
	return t.exec(ctx, "upsert contact", `
		INSERT INTO customer_contact (customer_id, email, as_of) VALUES ($1, $2, $3)
		ON CONFLICT (customer_id) DO UPDATE SET email = EXCLUDED.email, as_of = EXCLUDED.as_of
		WHERE customer_contact.as_of <= EXCLUDED.as_of`, customerID, email, asOf)
}

func (t pgTx) SetOrderCustomer(ctx context.Context, orderID string, customerID *string) error {
	return t.exec(ctx, "set order customer", `
		INSERT INTO order_ref (order_id, customer_id) VALUES ($1, $2)
		ON CONFLICT (order_id) DO UPDATE SET customer_id = EXCLUDED.customer_id`, orderID, customerID)
}

func (t pgTx) AddOrderCustomer(ctx context.Context, orderID, customerID string) error {
	return t.exec(ctx, "add order customer", `
		INSERT INTO order_ref (order_id, customer_id) VALUES ($1, $2) ON CONFLICT (order_id) DO NOTHING`, orderID, customerID)
}

func (t pgTx) ActivatedAt(ctx context.Context) (time.Time, error) {
	var at time.Time
	if err := t.tx.QueryRow(ctx, `SELECT activated_at FROM activation`).Scan(&at); err != nil {
		// no row is a broken installation, not a message to drop: retried until fixed
		return time.Time{}, fmt.Errorf("read activation time: %w", err)
	}
	return at, nil
}

// AddNotification stores the pending mail with the current trace context.
func (t pgTx) AddNotification(ctx context.Context, n application.NewNotification) error {
	data, err := json.Marshal(n.Data)
	if err != nil {
		return fmt.Errorf("%w: encode template data", application.ErrInternal)
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return t.exec(ctx, "insert notification", `
		INSERT INTO notification (event_id, channel, type, order_id, data, expires_at, trace_parent)
		VALUES ($1, 'EMAIL', $2, $3, $4, $5, NULLIF($6, ''))
		ON CONFLICT (event_id, channel) DO NOTHING`,
		n.EventID, string(n.Type), n.OrderID, data, n.ExpiresAt, carrier.Get("traceparent"))
}
