//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
)

// committed returns the group's committed offset of a record's partition (-1: none).
func (c *consuming) committed(r *kgo.Record) int64 {
	c.t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		c.t.Fatal(err)
	}
	defer cl.Close()
	offsets, err := kadm.NewClient(cl).FetchOffsets(context.Background(), c.group)
	if err != nil {
		c.t.Fatal(err)
	}
	if o, ok := offsets.Lookup(r.Topic, r.Partition); ok {
		return o.At
	}
	return -1
}

func deadLetter(t *testing.T, topic string) map[string]string {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for {
		fetches := cl.PollFetches(ctx)
		if ctx.Err() != nil {
			t.Fatal("nothing on " + topic)
		}
		for _, r := range fetches.Records() {
			h := map[string]string{}
			for _, x := range r.Headers {
				h[x.Key] = string(x.Value)
			}
			return h
		}
	}
}

// On each topic a record that can never be handled goes to that topic's dead-letter topic,
// the next record is handled, and the offsets are committed. No header or log holds an
// address.
func TestBadRecordsReachTheDeadLetterTopic(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	secret := address()
	customer, order := newID(), newID()

	nulID := newID()
	nulByte := testsupport.ContactEvent("CustomerRegistered", nulID, customer, secret+"\x00") // refused by the database
	cases := []struct {
		eventType, key, wantError string
		value                     []byte
		event                     *testsupport.Event
	}{
		{eventType: "CustomerRegistered", wantError: "SQLSTATE 22021", event: &nulByte},
		{eventType: "OrderConfirmed", key: order, value: []byte(secret), wantError: "undecodable payload"},
		{eventType: "PaymentRefunded", key: secret, wantError: "differs from aggregateId"},
		{eventType: "ShipmentDelivered", key: secret, wantError: "orderId is not a UUID"},
	}
	refund := event("PaymentRefunded", order, "")
	cases[2].value = encode(t, refund)
	bad := testsupport.OrderEvent("ShipmentDelivered", newID(), secret, "")
	cases[3].value = encode(t, bad)

	for _, tc := range cases {
		var rec *kgo.Record
		if tc.event != nil {
			rec = c.send(*tc.event)
		} else {
			id := newID()
			switch tc.eventType {
			case "PaymentRefunded":
				id = refund.ID
			case "ShipmentDelivered":
				id = bad.ID
			}
			rec = c.produceRaw(c.topic(tc.eventType), tc.key, tc.value, tc.eventType, id)
		}
		h := deadLetter(t, kafka.DLTTopic(rec.Topic))
		if h["dlt-original-topic"] != rec.Topic || h["eventType"] != tc.eventType || !strings.Contains(h["dlt-error"], tc.wantError) ||
			strings.Contains(h["dlt-error"], "@") || len(h["dlt-error"]) > 1024 {
			t.Fatalf("%s: headers = %v", tc.eventType, h)
		}
		eventually(t, "offset committed", func() bool { return c.committed(rec) == rec.Offset+1 })
	}
	if c.outcome("dlt") != 4 || e.count(`SELECT count(*) FROM inbox`) != 0 || e.count(`SELECT count(*) FROM notification`) != 0 {
		t.Fatal("a dead-lettered record must leave nothing behind")
	}
	c.publish(contactEvent("CustomerRegistered", customer, address()))
	if c.outcome("processed") != 1 {
		t.Fatal("the consumer must go on")
	}
	if strings.Contains(e.logs.String(), secret) {
		t.Fatal("the address is in the logs:", e.logs.String())
	}
}

func encode(t *testing.T, ev testsupport.Event) []byte {
	t.Helper()
	v, err := registry.Encode(ev)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A database failure rolls everything back, is retried, and then takes effect once. The
// server's message, which quotes the value, is not logged.
func TestDatabaseFailureIsRetried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.consumer()
	customer, to := newID(), address()
	e.exec(`CREATE FUNCTION fail_contact() RETURNS trigger LANGUAGE plpgsql AS
		'BEGIN RAISE EXCEPTION ''injected failure for %'', NEW.email; END'`)
	e.exec(`CREATE TRIGGER fail_contact BEFORE INSERT ON customer_contact FOR EACH ROW EXECUTE FUNCTION fail_contact()`)

	ev := contactEvent("CustomerRegistered", customer, to)
	rec := c.send(ev)
	eventually(t, "retries", func() bool { return testutil.ToFloat64(c.metrics.Retries.WithLabelValues(rec.Topic)) >= 2 })
	if e.count(`SELECT count(*) FROM inbox`) != 0 || c.handled() != 0 {
		t.Fatal("a failed transaction must leave nothing, not even the inbox row")
	}
	e.exec(`DROP TRIGGER fail_contact ON customer_contact`)
	eventually(t, "handled", func() bool { return c.outcome("processed") == 1 })
	eventually(t, "offset committed", func() bool { return c.committed(rec) == rec.Offset+1 })
	if e.count(`SELECT count(*) FROM customer_contact`) != 1 || e.count(`SELECT count(*) FROM inbox`) != 1 {
		t.Fatal("exactly one effect")
	}
	if strings.Contains(e.logs.String(), to) {
		t.Fatal("the address is in the logs")
	}
}

// A record whose transaction committed but whose offset did not is a duplicate on redelivery.
func TestRedeliveryAfterCommitWithoutOffset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	customer, to := newID(), address()
	ev := contactEvent("CustomerRegistered", customer, to)
	e.exec(`INSERT INTO inbox (message_id, consumer) VALUES ($1, 'notification-service')`, ev.ID)
	c := e.consumer()
	rec := c.send(ev)
	eventually(t, "duplicate", func() bool { return c.outcome("duplicate") == 1 })
	eventually(t, "offset committed", func() bool { return c.committed(rec) == rec.Offset+1 })
	if e.count(`SELECT count(*) FROM customer_contact`) != 0 {
		t.Fatal("a duplicate has no effect")
	}
}
