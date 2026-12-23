//go:build integration

package integration

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
)

type mailerFunc func(context.Context, application.Claim) error

func (f mailerFunc) Send(ctx context.Context, c application.Claim) error { return f(ctx, c) }

func value(g prometheus.Collector) float64 { return testutil.ToFloat64(g) }

// With SMTP down, events keep being consumed; the mails arrive after recovery.
func TestSMTPOutage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	proxy := testsupport.NewProxy(t, mailpitSMTP)
	s := e.sender(e.store, mailer(t, proxy.Addr), fast)
	s.start(t)
	customer, to := newID(), address()
	c.publish(contactEvent("CustomerRegistered", customer, to))
	var orders []string
	for range 3 {
		order := newID()
		orders = append(orders, order)
		c.publish(event("OrderCreated", order, customer))
		c.publish(event("OrderConfirmed", order, customer))
	}
	eventually(t, "every mail failing and staying pending", func() bool {
		return e.count(`SELECT count(*) FROM notification WHERE status = 'PENDING' AND attempts > 0 AND last_error = 'connection'`) == 3
	})
	eventually(t, "the outage visible", func() bool { return value(s.rec.Due) == 3 && value(s.rec.OldestDue) > 0 })

	proxy.Up()
	waitMails(t, to, 3)
	for _, order := range orders {
		eventually(t, "sent", func() bool { return e.only(order).Status == "SENT" })
	}
}

func TestTransientReplyIsRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	server := testsupport.NewSMTPServer(t)
	server.Reply("RCPT", "451 try later")
	s := e.sender(e.store, mailer(t, server.Addr), fast)
	order, _ := e.pending()
	s.start(t)
	eventually(t, "retries", func() bool { n := e.only(order); return n.Attempts >= 3 && n.LastError == "smtp_deferred 451" })
	server.Reply("RCPT", "")
	eventually(t, "sent", func() bool { return e.only(order).Status == "SENT" })
	if len(server.Mails()) != 1 || e.only(order).LastError != "" {
		t.Fatal(server.Mails(), e.only(order))
	}
}

// Final states: a 5xx, attempts used up, expiry, and an attempt that never reported back.
func TestFinalStates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	server := testsupport.NewSMTPServer(t)
	cfg := fast
	cfg.Retry = domain.Retry{Base: time.Millisecond, Cap: time.Millisecond, MaxAttempts: 3}
	s := e.sender(e.store, mailer(t, server.Addr), cfg)
	drain := func(order string) row {
		t.Helper()
		eventually(t, "a final state", func() bool {
			if _, err := s.SendOne(ctx); err != nil {
				t.Fatal(err)
			}
			return e.only(order).Status != "PENDING"
		})
		return e.only(order)
	}

	server.Reply("RCPT", "550 no such user")
	order, _ := e.pending()
	if n := drain(order); n.Status != "FAILED" || n.Attempts != 1 || n.LastError != "smtp_rejected 550" {
		t.Fatalf("5xx: %+v", n)
	}

	server.Reply("RCPT", "451 later")
	order, _ = e.pending()
	if n := drain(order); n.Status != "FAILED" || n.Attempts != 3 || n.LastError != "smtp_deferred 451" {
		t.Fatalf("attempts used up: %+v", n)
	}

	expired, _ := e.pending()
	e.exec(`UPDATE notification SET expires_at = now() - interval '1 second' WHERE order_id = $1`, expired)
	unreported, _ := e.pending()
	e.exec(`UPDATE notification SET attempts = 3, next_attempt_at = now() - interval '1 second' WHERE order_id = $1`, unreported)
	leased, _ := e.pending()
	e.exec(`UPDATE notification SET attempts = 3, next_attempt_at = now() + interval '1 minute' WHERE order_id = $1`, leased)
	if sent, err := s.SendOne(ctx); sent || err != nil {
		t.Fatal("expired and exhausted rows are not claimed:", sent, err)
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.only(expired); n.Status != "EXPIRED" || s.finished(domain.ShipmentDelivered, domain.Expired) != 1 {
		t.Fatalf("expired: %+v", n)
	}
	if n := e.only(unreported); n.Status != "FAILED" || n.LastError != "no_result_recorded" {
		t.Fatalf("unreported: %+v", n)
	}
	if n := e.only(leased); n.Status != "PENDING" {
		t.Fatalf("a running attempt must be left alone: %+v", n)
	}
	if s.finished(domain.ShipmentDelivered, domain.Failed) != 3 || e.count(`SELECT count(*) FROM notification WHERE finished_at IS NULL`) != 1 {
		t.Fatal(s.finished(domain.ShipmentDelivered, domain.Failed))
	}
	if len(server.Mails()) != 0 {
		t.Fatal(server.Mails())
	}
}

// Two senders share the work: every mail is sent exactly once.
func TestTwoSendersInParallel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	server := testsupport.NewSMTPServer(t)
	want := map[string]bool{}
	for range 40 {
		_, to := e.pending()
		want[to] = true
	}
	// The first sender's first mail is held until the second sender has claimed one, so
	// both are working at the same time.
	var sent [2]atomic.Int64
	firstClaimed, secondClaimed := make(chan struct{}), make(chan struct{})
	var once [2]sync.Once
	signal := []chan struct{}{firstClaimed, secondClaimed}
	for i := range 2 {
		m := mailer(t, server.Addr)
		wrapped := mailerFunc(func(ctx context.Context, c application.Claim) error {
			once[i].Do(func() {
				close(signal[i])
				if i == 0 {
					select {
					case <-secondClaimed:
					case <-ctx.Done():
					}
				}
			})
			err := m.Send(ctx, c)
			if err == nil {
				sent[i].Add(1)
			}
			return err
		})
		e.sender(e.store, wrapped, fast).start(t)
		if i == 0 {
			select {
			case <-firstClaimed:
			case <-time.After(30 * time.Second):
				t.Fatal("the first sender claimed nothing")
			}
		}
	}
	eventually(t, "all sent", func() bool { return e.count(`SELECT count(*) FROM notification WHERE status = 'SENT'`) == 40 })
	if sent[0].Load() == 0 || sent[1].Load() == 0 {
		t.Fatal("both senders must have sent:", sent[0].Load(), sent[1].Load())
	}
	mails := server.Mails()
	got := map[string]bool{}
	for _, m := range mails {
		got[m.Rcpt[0]] = true
	}
	if len(mails) != 40 || len(got) != 40 {
		t.Fatalf("mails=%d recipients=%d", len(mails), len(got))
	}
	for to := range want {
		if !got[to] {
			t.Fatal("a mail is missing")
		}
	}
}

// A process that dies after claiming leaves a lease; the mail is sent when it runs out.
func TestCrashAfterClaim(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	server := testsupport.NewSMTPServer(t)
	order, _ := e.pending()
	first, ok, err := e.store.Claim(ctx, time.Hour, 12)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	s := e.sender(e.store, mailer(t, server.Addr), fast)
	if sent, err := s.SendOne(ctx); sent || err != nil {
		t.Fatal("a leased row was claimed:", sent, err)
	}
	// the lease runs out
	e.exec(`UPDATE notification SET next_attempt_at = now() - interval '1 second' WHERE order_id = $1`, order)
	s.start(t)
	eventually(t, "sent after the lease", func() bool { return e.only(order).Status == "SENT" })
	if n := e.only(order); n.Attempts != 2 || len(server.Mails()) != 1 {
		t.Fatalf("%+v", n)
	}
	// the dead process's late result must not overwrite anything
	if recorded, err := e.store.MarkFailed(ctx, first.ID, first.Attempts, "late"); recorded || err != nil {
		t.Fatal(recorded, err)
	}
}

// lossyQueue loses the first success, as when the database fails right after SMTP accepted.
type lossyQueue struct {
	application.Queue
	lost atomic.Bool
}

func (q *lossyQueue) MarkSent(ctx context.Context, id string, attempts int) (bool, error) {
	if q.lost.CompareAndSwap(false, true) {
		return false, errors.New("database gone")
	}
	return q.Queue.MarkSent(ctx, id, attempts)
}

// The known limit: sending is at least once. The repeat carries the same Message-ID.
func TestAcceptedButNotRecordedIsSentTwiceWithTheSameMessageID(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cfg := fast
	cfg.Lease = 200 * time.Millisecond
	s := e.sender(&lossyQueue{Queue: e.store}, mailer(t, mailpitSMTP), cfg)
	order, to := e.pending()
	s.start(t)
	mails := waitMails(t, to, 2)
	eventually(t, "recorded", func() bool { return e.only(order).Status == "SENT" })
	if mails[0].MessageID != mails[1].MessageID || mails[0].MessageID != e.only(order).ID+"@commerceflow.local" {
		t.Fatal(mails[0].MessageID, mails[1].MessageID)
	}
}

// Shutdown during a send: the mail in flight is finished and recorded, nothing new starts.
func TestShutdownDuringSend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	server := testsupport.NewSMTPServer(t)
	arrived, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server.BeforeAccept(func() {
		once.Do(func() { close(arrived) })
		<-release
	})
	first, _ := e.pending()
	second, _ := e.pending()
	s := e.sender(e.store, mailer(t, server.Addr), fast)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.Run(ctx)
	}()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("no send started")
	}
	cancel()
	select {
	case <-stopped:
		t.Fatal("stopped with a mail in flight")
	default:
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("did not stop")
	}
	if e.only(first).Status != "SENT" || e.only(second).Status != "PENDING" || e.only(second).Attempts != 0 || len(server.Mails()) != 1 {
		t.Fatalf("first=%+v second=%+v", e.only(first), e.only(second))
	}
}

// The server's replies repeat the address; neither logs nor last_error keep it.
func TestNoAddressInLogsOrLastError(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	server := testsupport.NewSMTPServer(t)
	s := e.sender(e.store, mailer(t, server.Addr), fast)
	var addresses []string
	for _, reply := range []string{"550 5.1.1 <%s>: no such user", "451 %s busy"} {
		order, to := e.pending()
		addresses = append(addresses, to)
		server.Reply("RCPT", strings.Replace(reply, "%s", to, 1))
		if sent, err := s.SendOne(context.Background()); !sent || err != nil {
			t.Fatal(sent, err)
		}
		if n := e.only(order); strings.Contains(n.LastError, "@") || n.LastError == "" {
			t.Fatalf("%+v", n)
		}
		e.exec(`UPDATE notification SET next_attempt_at = now() + interval '1 hour' WHERE order_id = $1`, order)
	}
	// an address that cannot be used is failed without quoting it
	customer, order := newID(), newID()
	bad := "Eve <eve-" + address() + ">"
	e.contact(customer, bad)
	e.placed(order, &customer)
	e.notify(order, domain.OrderCancelled)
	if sent, err := s.SendOne(context.Background()); !sent || err != nil {
		t.Fatal(sent, err)
	}
	if n := e.only(order); n.Status != "FAILED" || n.LastError != "invalid_address" {
		t.Fatalf("%+v", n)
	}
	logs := e.logs.String()
	for _, a := range append(addresses, bad, "eve-buyer") {
		if strings.Contains(logs, a) {
			t.Fatal("the address is in the logs")
		}
	}
	if strings.Contains(logs, "@example.com") || !strings.Contains(logs, "smtp_rejected 550") {
		t.Fatal(logs)
	}
}
