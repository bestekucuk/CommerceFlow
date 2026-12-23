//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Down and up again (down is for local development only).
func TestMigrationDownAndUp(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tables := []string{"activation", "customer_contact", "order_ref", "notification"}
	run := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		e.exec(string(sql))
	}
	existing := func() int {
		return e.count(`SELECT count(*) FROM unnest($1::text[]) n WHERE to_regclass(n) IS NOT NULL`, tables)
	}
	e.exec(`INSERT INTO inbox (message_id, consumer) VALUES (gen_random_uuid(), 'notification-service'), (gen_random_uuid(), 'other')`)
	run("000002_notification.down.sql")
	run("000002_notification.down.sql")
	if e.count(`SELECT count(*) FROM inbox WHERE consumer = 'notification-service'`) != 0 || e.count(`SELECT count(*) FROM inbox`) != 1 {
		t.Fatal("down must delete this consumer's inbox rows only")
	}
	if existing() != 0 || e.count(`SELECT count(*) FROM pg_tables WHERE tablename = 'inbox'`) != 1 {
		t.Fatal("down")
	}
	run("000002_notification.up.sql")
	if existing() != 4 || e.count(`SELECT count(*) FROM activation WHERE activated_at > now() - interval '1 minute'`) != 1 {
		t.Fatal("up")
	}
}

func TestRetention(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.sender(e.store, nil, application.SenderConfig{})
	// 2500 old rows of each kind: more than one batch
	e.exec(`INSERT INTO notification (event_id, channel, type, order_id, data, status, expires_at, finished_at)
		SELECT gen_random_uuid(), 'EMAIL', 'SHIPMENT_DELIVERED', gen_random_uuid(), '{}', 'SENT', now(), now() - interval '31 days'
		FROM generate_series(1, 2500)`)
	e.exec(`INSERT INTO inbox (message_id, consumer, received_at)
		SELECT gen_random_uuid(), 'notification-service', now() - interval '31 days' FROM generate_series(1, 2500)`)
	e.exec(`INSERT INTO order_ref (order_id, created_at) SELECT gen_random_uuid(), now() - interval '91 days' FROM generate_series(1, 2500)`)
	// what stays: younger data, pending mails however old, and contacts
	kept, _ := e.pending()
	e.exec(`UPDATE order_ref SET created_at = now() - interval '89 days' WHERE order_id = $1`, kept)
	e.exec(`UPDATE notification SET created_at = now() - interval '99 days' WHERE order_id = $1`, kept)
	recent, _ := e.pending()
	e.exec(`UPDATE notification SET status = 'SENT', finished_at = now() - interval '29 days' WHERE order_id = $1`, recent)
	e.exec(`UPDATE customer_contact SET as_of = now() - interval '999 days'`)
	inbox := e.count(`SELECT count(*) FROM inbox WHERE received_at > now() - interval '1 day'`)

	if err := s.Purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM notification`) != 2 || e.count(`SELECT count(*) FROM inbox`) != inbox ||
		e.count(`SELECT count(*) FROM order_ref`) != 2 || e.count(`SELECT count(*) FROM customer_contact`) != 2 {
		t.Fatal(e.count(`SELECT count(*) FROM notification`), e.count(`SELECT count(*) FROM inbox`), e.count(`SELECT count(*) FROM order_ref`))
	}
	if e.only(kept).Type != string(domain.ShipmentDelivered) {
		t.Fatal("the pending mail is gone")
	}
}
