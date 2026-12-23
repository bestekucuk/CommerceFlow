//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
	transporthttp "github.com/commerceflow/commerceflow/services/notification-service/internal/transport/http"
)

func event(eventType, orderID, customerID string) testsupport.Event {
	return testsupport.OrderEvent(eventType, newID(), orderID, customerID)
}

func contactEvent(eventType, customerID, email string) testsupport.Event {
	return testsupport.ContactEvent(eventType, newID(), customerID, email)
}

// A signed-in customer's order from the contact to the delivery, through Kafka to Mailpit.
func TestOrderLifecycleSendsMails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	s.start(t)
	customer, order, to := newID(), newID(), address()

	c.publish(contactEvent("CustomerRegistered", customer, to))
	c.publish(event("OrderCreated", order, customer))
	c.publish(event("OrderConfirmed", order, customer))
	c.publish(event("PaymentFailed", order, customer))
	c.publish(event("ShipmentDispatched", order, customer))
	c.publish(event("ShipmentDelivered", order, customer))

	mails := waitMails(t, to, 3)
	if got := subjects(mails); got != "Order confirmed|Your order has been delivered|Your order is on its way" {
		t.Fatal(got)
	}
	for _, m := range mails {
		if len(m.To) != 1 || m.To[0].Address != to || strings.Contains(m.Text+m.Subject, order) {
			t.Fatalf("%+v", m)
		}
	}
	if text := mails[0].Text; !strings.Contains(text, "2 x SKU-A at 1,299.00 TRY each") || !strings.Contains(text, "Total: 2,598.00 TRY") {
		t.Fatal(text)
	}
	if !strings.Contains(mails[2].Text, "Tracking number: FC123") {
		t.Fatal(mails[2].Text)
	}
	eventually(t, "all recorded as sent", func() bool {
		return e.count(`SELECT count(*) FROM notification WHERE order_id = $1 AND status = 'SENT'`, order) == 3
	})
	for _, n := range e.notifications(order) {
		if !strings.HasPrefix(n.TraceParent, "00-"+traceID+"-") || strings.Contains(n.Data, "@") || n.Attempts != 1 {
			t.Fatalf("%+v", n)
		}
		found := false
		for _, m := range mails {
			found = found || m.MessageID == n.ID+"@commerceflow.local"
		}
		if !found {
			t.Fatalf("no mail with the Message-ID of %s", n.ID)
		}
	}
	mine := map[string]bool{}
	for _, n := range e.notifications(order) {
		mine[n.ID] = true
	}
	eventually(t, "a send span of each mail in the order's trace", func() bool {
		sends := 0
		for _, span := range spans.Ended() {
			for _, a := range span.Attributes() {
				if string(a.Key) == "commerceflow.notification_id" && mine[a.Value.AsString()] &&
					span.Name() == "smtp send" && span.SpanContext().TraceID().String() == traceID {
					sends++
				}
			}
		}
		return sends == 3
	})
	for _, m := range mails {
		var headers map[string][]string
		getJSON(t, "/api/v1/message/"+m.ID+"/headers", &headers)
		if headers["User-Agent"] != nil || headers["X-Mailer"] != nil || headers["Message-Id"] == nil {
			t.Fatal(headers)
		}
	}
	if logs := e.logs.String(); strings.Contains(logs, order) || !strings.Contains(logs, `"order_ref":"`+order[:8]+`"`) {
		t.Fatal("the logs must hold the short order reference only:", logs)
	}
	if strings.Contains(e.logs.String(), to) {
		t.Fatal("the address is in the logs")
	}
	if c.outcome("skipped") != 1 || c.outcome("dlt") != 0 {
		t.Fatal(c.outcome("skipped"), c.outcome("dlt"))
	}
}

func TestCancellationSendsTwoMails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	s.start(t)
	customer, order, to := newID(), newID(), address()

	c.publish(contactEvent("CustomerContactChanged", customer, to))
	c.publish(event("OrderCreated", order, customer))
	c.publish(event("OrderCancelled", order, customer))
	c.publish(event("PaymentRefunded", order, customer))
	rejected := newID()
	c.publish(event("OrderCreated", rejected, customer))
	c.publish(event("OrderRejected", rejected, customer))

	mails := waitMails(t, to, 3)
	if got := subjects(mails); got != "Order cancelled|Order could not be completed|Refund issued" {
		t.Fatal(got)
	}
	if !strings.Contains(mails[0].Text, "A refund of your payment follows.") || !strings.Contains(mails[1].Text, "out of stock") ||
		!strings.Contains(mails[2].Text, "Amount: 2,598.00 TRY") {
		t.Fatal(mails)
	}
}

// The same event many times, over Kafka and in parallel transactions: one row, one mail.
func TestSameEventSeveralTimesGivesOneMail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	customer, order, to := newID(), newID(), address()
	e.contact(customer, to)
	e.placed(order, &customer)

	ev := event("OrderConfirmed", order, customer)
	n := application.Notice{Meta: application.Meta{EventID: ev.ID, AggregateID: order, SchemaVersion: 1, OccurredAt: time.Now()},
		OrderID: order, Type: domain.OrderConfirmed}
	var wg sync.WaitGroup
	outcomes := make(chan application.Outcome, 8)
	for range 8 {
		wg.Go(func() {
			out, err := e.ingest.Notify(context.Background(), n)
			if err != nil {
				t.Error(err)
			}
			outcomes <- out
		})
	}
	wg.Wait()
	close(outcomes)
	processed := 0
	for out := range outcomes {
		if out == application.Processed {
			processed++
		}
	}
	for range 8 {
		c.send(ev)
	}
	eventually(t, "redeliveries handled", func() bool { return c.outcome("duplicate") == 8 })
	if processed != 1 {
		t.Fatalf("processed = %d", processed)
	}
	e.only(order)

	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	s.start(t)
	waitMails(t, to, 1)
}

// The recipient is looked up when the mail is sent.
func TestRecipientIsResolvedAtSendTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	ctx := context.Background()
	customer, order, first, second := newID(), newID(), address(), address()

	// the event comes before both the order and the contact
	e.notify(order, domain.ShipmentDispatched)
	if sent, err := s.SendOne(ctx); sent || err != nil {
		t.Fatal(sent, err)
	}
	e.placed(order, &customer)
	if sent, err := s.SendOne(ctx); sent || err != nil {
		t.Fatal(sent, err)
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.only(order); n.Status != "PENDING" || n.Attempts != 0 {
		t.Fatalf("waiting must use no attempt: %+v", n)
	}
	if e.count(`SELECT count(*) FROM notification`) != 1 || value(s.rec.Waiting) != 1 || value(s.rec.Due) != 0 {
		t.Fatal("gauges: waiting", value(s.rec.Waiting), "due", value(s.rec.Due))
	}

	// the contact arrives, then changes before the mail is sent
	changedAt := time.Now()
	e.contact(customer, first)
	e.contact(customer, second)
	// an older event, delivered late, does not replace the newer address
	old := application.Contact{Meta: meta(customer), CustomerID: customer, Email: first}
	old.OccurredAt = changedAt.Add(-time.Hour)
	e.done(e.ingest.Contact(ctx, old))

	if sent, err := s.SendOne(ctx); !sent || err != nil {
		t.Fatal(sent, err)
	}
	waitMails(t, second, 1)
	if len(mailsTo(t, first)) != 0 || e.only(order).Status != "SENT" {
		t.Fatal("sent to a replaced address")
	}
}

// An order without a customer account has nobody to write to: closed at once and counted,
// in whatever order its events arrive.
func TestGuestOrderHasNoRecipient(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	s.start(t)
	after, before := newID(), newID()

	c.publish(event("OrderCreated", after, ""))
	c.publish(event("OrderConfirmed", after, ""))
	c.publish(event("PaymentRefunded", before, ""))
	c.publish(event("OrderCreated", before, ""))

	eventually(t, "both closed", func() bool {
		return s.finished(domain.OrderConfirmed, domain.NoRecipient) == 1 && s.finished(domain.PaymentRefunded, domain.NoRecipient) == 1
	})
	for _, order := range []string{after, before} {
		if n := e.only(order); n.Status != "NO_RECIPIENT" || n.Attempts != 0 {
			t.Fatalf("%+v", n)
		}
	}
	eventually(t, "nothing waiting", func() bool { return value(s.rec.Waiting) == 0 && value(s.rec.Due) == 0 })
	lines := 0
	for _, order := range []string{after, before} {
		id := e.only(order).ID
		for _, line := range strings.Split(e.logs.String(), "\n") {
			if !strings.Contains(line, id) {
				continue
			}
			lines++
			if !strings.Contains(line, `"level":"INFO"`) {
				t.Fatal("a guest order must not raise an alarm:", line)
			}
		}
	}
	if lines < 2 {
		t.Fatal("the closing of both notifications must be logged")
	}
}

// OrderCreated is missing: OrderConfirmed still tells who the buyer is. Without a customer
// it does not turn the order into a guest order. A type on the wrong topic is skipped.
func TestOrderConfirmedWithoutOrderCreated(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	s := e.sender(e.store, mailer(t, mailpitSMTP), fast)
	s.start(t)
	customer, order, unknown, to := newID(), newID(), newID(), address()

	c.publish(contactEvent("CustomerRegistered", customer, to))
	wrong := event("OrderConfirmed", order, customer)
	v := encode(t, wrong)
	before := c.handled()
	c.produceRaw(c.topics.Payment, order, v, wrong.Type, wrong.ID)
	eventually(t, "the misplaced record skipped", func() bool { return c.handled() > before })
	if c.outcome("skipped") != 1 || len(e.notifications(order)) != 0 {
		t.Fatal("a type on the wrong topic must be skipped")
	}
	c.publish(event("OrderConfirmed", order, customer))
	c.publish(event("OrderConfirmed", unknown, ""))

	waitMails(t, to, 1)
	if e.count(`SELECT count(*) FROM order_ref WHERE order_id = $1`, unknown) != 0 {
		t.Fatal("a null customerId recorded a guest order")
	}
	if err := s.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := e.only(unknown); n.Status != "PENDING" {
		t.Fatalf("%+v", n)
	}
}

// Events from before activation or older than 72 hours update the projections only.
func TestOldEventsSendNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	customer, order := newID(), newID()
	var activated time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT activated_at FROM activation`).Scan(&activated); err != nil {
		t.Fatal(err)
	}
	at := func(ev testsupport.Event, when time.Time) testsupport.Event {
		ev.OccurredAt = when
		return ev
	}
	beforeActivation := activated.Add(-time.Minute)
	c.publish(at(contactEvent("CustomerRegistered", customer, address()), beforeActivation))
	c.publish(at(event("OrderCreated", order, customer), beforeActivation))
	c.publish(at(event("OrderConfirmed", order, customer), beforeActivation))
	// older than 72 hours, though after activation
	c.publish(at(event("ShipmentDelivered", order, customer), time.Now().Add(-domain.MaxAge-time.Minute)))

	if c.outcome("before_activation") != 1 || c.outcome("expired_on_arrival") != 1 || e.count(`SELECT count(*) FROM notification`) != 0 {
		t.Fatal(c.outcome("before_activation"), c.outcome("expired_on_arrival"))
	}
	if e.count(`SELECT count(*) FROM customer_contact WHERE customer_id = $1`, customer) != 1 ||
		e.count(`SELECT count(*) FROM order_ref WHERE order_id = $1 AND customer_id = $2`, order, customer) != 1 {
		t.Fatal("projections must be updated")
	}
	// an old order shipped now does get its mail
	c.publish(event("ShipmentDispatched", order, customer))
	if e.only(order).Status != "PENDING" {
		t.Fatal("no mail for a fresh event of an old order")
	}
}

func TestReadiness(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec := httptest.NewRecorder()
	transporthttp.NewRouter(e.pool).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "UP") {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
}
