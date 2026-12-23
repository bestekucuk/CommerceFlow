package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// The recipient of a notification is decided here and nowhere else: it is looked up when the
// mail is sent, never stored with it. A guest contact would add one column to order_ref,
// which recipient and noRecipientPossible then have to consider.
const (
	// recipient is the address of notification n, or NULL while it is unknown.
	recipient = `(SELECT c.email FROM order_ref r JOIN customer_contact c USING (customer_id) WHERE r.order_id = n.order_id)`
	// noRecipientPossible says that n's order is known and has nobody to write to. (A guest
	// contact arriving on its own topic would also need a grace period here.)
	noRecipientPossible = `EXISTS (SELECT 1 FROM order_ref r WHERE r.order_id = n.order_id AND r.customer_id IS NULL)`
)

// purgeBatch is how many rows of each table one purge round deletes at most.
const purgeBatch = 1000

// Claim leases the longest-due notification with a known recipient. Rows another sender
// holds locked are skipped.
func (s *Store) Claim(ctx context.Context, lease time.Duration, maxAttempts int) (application.Claim, bool, error) {
	var c application.Claim
	var kind string
	var data []byte
	err := s.pool.QueryRow(ctx, `
		WITH due AS (
			SELECT n.id, `+recipient+` AS email FROM notification n
			WHERE n.status = 'PENDING' AND n.next_attempt_at <= now() AND n.expires_at > now() AND n.attempts < $2
			  AND `+recipient+` IS NOT NULL
			ORDER BY n.next_attempt_at
			LIMIT 1 FOR UPDATE OF n SKIP LOCKED)
		UPDATE notification n SET attempts = n.attempts + 1, next_attempt_at = now() + make_interval(secs => $1)
		FROM due WHERE n.id = due.id
		RETURNING n.id::text, n.type, n.order_id::text, n.data, n.attempts, COALESCE(n.trace_parent, ''), due.email`,
		lease.Seconds(), maxAttempts).
		Scan(&c.ID, &kind, &c.OrderID, &data, &c.Attempts, &c.TraceParent, &c.Recipient)
	if errors.Is(err, pgx.ErrNoRows) {
		return application.Claim{}, false, nil
	}
	if err != nil {
		return application.Claim{}, false, fmt.Errorf("claim notification: %w", safe(err))
	}
	c.Type = domain.Type(kind)
	if err := json.Unmarshal(data, &c.Data); err != nil {
		c.Data = domain.Data{} // unreadable data must not stop the loop; the mail is still sent
	}
	return c, true, nil
}

// result updates a notification only while it is still leased to that attempt.
func (s *Store) result(ctx context.Context, set, id string, attempts int, args ...any) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE notification SET `+set+
		` WHERE id = $1 AND status = 'PENDING' AND attempts = $2`, append([]any{id, attempts}, args...)...)
	if err != nil {
		return false, safe(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) MarkSent(ctx context.Context, id string, attempts int) (bool, error) {
	return s.result(ctx, `status = 'SENT', finished_at = now(), last_error = NULL`, id, attempts)
}

func (s *Store) MarkRetry(ctx context.Context, id string, attempts int, delay time.Duration, lastError string) (bool, error) {
	return s.result(ctx, `next_attempt_at = now() + make_interval(secs => $3), last_error = $4`, id, attempts,
		delay.Seconds(), lastError)
}

func (s *Store) MarkFailed(ctx context.Context, id string, attempts int, lastError string) (bool, error) {
	return s.result(ctx, `status = 'FAILED', finished_at = now(), last_error = $3`, id, attempts, lastError)
}

// CloseDead leaves rows alone whose next_attempt_at is in the future where an attempt may be
// running under a lease.
func (s *Store) CloseDead(ctx context.Context, maxAttempts int) ([]application.Closed, error) {
	var closed []application.Closed
	for _, q := range []struct {
		status domain.Status
		reason string
		where  string
		args   []any
	}{
		{domain.NoRecipient, "no_customer_account", `n.next_attempt_at <= now() AND ` + noRecipientPossible, nil},
		{domain.Expired, "expired", `n.expires_at <= now() AND n.next_attempt_at <= now()`, nil},
		{domain.Failed, "no_result_recorded", `n.next_attempt_at <= now() AND n.attempts >= $3`, []any{maxAttempts}},
	} {
		rows, err := s.pool.Query(ctx, `
			UPDATE notification n SET status = $1, finished_at = now(), last_error = COALESCE(n.last_error, $2)
			WHERE n.id IN (SELECT n.id FROM notification n WHERE n.status = 'PENDING' AND `+q.where+`
				FOR UPDATE SKIP LOCKED LIMIT `+fmt.Sprint(purgeBatch)+`)
			RETURNING n.id::text, n.type`, append([]any{string(q.status), q.reason}, q.args...)...)
		if err != nil {
			return closed, fmt.Errorf("close %s notifications: %w", q.status, safe(err))
		}
		var id, kind string
		if _, err := pgx.ForEachRow(rows, []any{&id, &kind}, func() error {
			closed = append(closed, application.Closed{ID: id, Type: domain.Type(kind), Status: q.status, Reason: q.reason})
			return nil
		}); err != nil {
			return closed, fmt.Errorf("close %s notifications: %w", q.status, safe(err))
		}
	}
	return closed, nil
}

func (s *Store) Backlog(ctx context.Context) (application.Backlog, error) {
	var b application.Backlog
	var oldest float64
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE known),
		       count(*) FILTER (WHERE NOT known AND NOT impossible),
		       COALESCE(EXTRACT(EPOCH FROM now() - min(created_at) FILTER (WHERE known)), 0)::float8
		FROM (SELECT n.created_at, `+recipient+` IS NOT NULL AS known, `+noRecipientPossible+` AS impossible
		      FROM notification n WHERE n.status = 'PENDING') p`).
		Scan(&b.Due, &b.WaitingForRecipient, &oldest)
	if err != nil {
		return b, fmt.Errorf("measure backlog: %w", safe(err))
	}
	b.OldestDue = time.Duration(oldest * float64(time.Second))
	return b, nil
}

func (s *Store) Purge(ctx context.Context, r application.Retention) (int, error) {
	total := 0
	for _, q := range []struct {
		table, column, extra string
		keep                 time.Duration
	}{
		{"notification", "finished_at", "status <> 'PENDING' AND ", r.Notifications},
		{"inbox", "received_at", "", r.Inbox},
		{"order_ref", "created_at", "", r.OrderRefs},
	} {
		tag, err := s.pool.Exec(ctx, fmt.Sprintf(
			`DELETE FROM %[1]s WHERE ctid IN (SELECT ctid FROM %[1]s WHERE %[3]s%[2]s < now() - make_interval(secs => $1) LIMIT %[4]d)`,
			q.table, q.column, q.extra, purgeBatch), q.keep.Seconds())
		if err != nil {
			return total, fmt.Errorf("purge %s: %w", q.table, safe(err))
		}
		total += int(tag.RowsAffected())
	}
	return total, nil
}
