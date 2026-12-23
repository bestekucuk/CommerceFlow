//go:build e2e

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Order mails (CF-063) on the Compose stack: notification-service consumes the order, payment,
// shipment and customer events and sends plain-text mail through SMTP to Mailpit, whose API
// these tests read. Guests get no mail yet (their address is in no event), so every case uses a
// signed-in customer: client "-a" of run-e2e.ps1, registered through customer-service. Its
// e-mail address is unique per run, so mails of different runs cannot be mixed up.
//
// A mail is matched to its order by what it really contains: the subject ends with
// "(order <first 8 characters of the order id>)".

var mailURL = env("E2E_MAILPIT_URL", "http://mailpit:8025")

const (
	mailConfirmed  = "Order confirmed"
	mailRejected   = "Order could not be completed"
	mailCancelled  = "Order cancelled"
	mailRefunded   = "Refund issued"
	mailDispatched = "Your order is on its way"
	mailDelivered  = "Your order has been delivered"
	mailWait       = 120 * time.Second
)

var allMailKinds = []string{mailConfirmed, mailRejected, mailCancelled, mailRefunded, mailDispatched, mailDelivered}

type mailAddress struct{ Name, Address string }

type mailDetail struct {
	ID, Subject, Text, HTML string
	To, Cc, Bcc             []mailAddress
}

func getJSON(t *testing.T, url string, out any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
}

// mailList returns the newest messages of Mailpit (summaries, which carry subject and recipients).
func mailList(t *testing.T) []mailDetail {
	t.Helper()
	var list struct{ Messages []mailDetail }
	getJSON(t, mailURL+"/api/v1/messages?limit=1000", &list)
	return list.Messages
}

func mailRef(orderID string) string { return strings.ToLower(orderID[:8]) }

func mailKind(subject string) string {
	for _, k := range allMailKinds {
		if strings.HasPrefix(subject, k) {
			return k
		}
	}
	return ""
}

// mailsOfOrder returns the mails whose subject names the order, with their bodies.
func mailsOfOrder(t *testing.T, orderID string) []mailDetail {
	t.Helper()
	marker := "(order " + mailRef(orderID) + ")"
	var out []mailDetail
	for _, m := range mailList(t) {
		if strings.Contains(strings.ToLower(m.Subject), marker) {
			var d mailDetail
			getJSON(t, mailURL+"/api/v1/message/"+m.ID, &d)
			out = append(out, d)
		}
	}
	return out
}

// mailsTo counts the mails addressed (To, Cc or Bcc) to an address.
func mailsTo(t *testing.T, address string) int {
	t.Helper()
	n := 0
	for _, m := range mailList(t) {
		for _, a := range append(append(m.To, m.Cc...), m.Bcc...) {
			if strings.EqualFold(a.Address, address) {
				n++
			}
		}
	}
	return n
}

func kindsOf(mails []mailDetail) []string {
	var kinds []string
	for _, m := range mails {
		kinds = append(kinds, mailKind(m.Subject))
	}
	sort.Strings(kinds)
	return kinds
}

func sameKinds(got, want []string) bool {
	w := append([]string(nil), want...)
	sort.Strings(w)
	return strings.Join(got, "|") == strings.Join(w, "|")
}

// awaitMails polls until every wanted kind has arrived for the order, then checks each mail
// (one recipient, no full order id, no link) and returns them all.
func awaitMails(t *testing.T, orderID, to string, want ...string) []mailDetail {
	t.Helper()
	var mails []mailDetail
	waitFor(t, mailWait, "mails "+strings.Join(want, ", ")+" of order "+orderID, func() bool {
		mails = mailsOfOrder(t, orderID)
		have := map[string]bool{}
		for _, k := range kindsOf(mails) {
			have[k] = true
		}
		for _, w := range want {
			if !have[w] {
				return false
			}
		}
		return true
	})
	for _, m := range mails {
		checkMail(t, m, orderID, to)
	}
	return mails
}

// checkMail: exactly one recipient (the expected address, no Cc or Bcc), and the mail names
// the order only by its short reference: no full id and no link (ADR-0016, case 6).
func checkMail(t *testing.T, m mailDetail, orderID, to string) {
	t.Helper()
	if len(m.To) != 1 || !strings.EqualFold(m.To[0].Address, to) || len(m.Cc) != 0 || len(m.Bcc) != 0 {
		t.Errorf("mail %q of order %s: To %v Cc %v Bcc %v, want only %s", m.Subject, orderID, m.To, m.Cc, m.Bcc, to)
	}
	text := strings.ToLower(m.Subject + "\n" + m.Text + "\n" + m.HTML)
	if strings.Contains(text, strings.ToLower(orderID)) || strings.Contains(text, strings.ReplaceAll(strings.ToLower(orderID), "-", "")) {
		t.Errorf("mail %q contains the full order id %s", m.Subject, orderID)
	}
	for _, link := range []string{"://", "www.", "href="} {
		if strings.Contains(text, link) {
			t.Errorf("mail %q contains a link (%q):\n%s", m.Subject, link, m.Text)
		}
	}
}

// exactMails fails unless the order has exactly the wanted mails now.
func exactMails(t *testing.T, orderID string, want ...string) []mailDetail {
	t.Helper()
	mails := mailsOfOrder(t, orderID)
	if got := kindsOf(mails); !sameKinds(got, want) {
		t.Errorf("mails of order %s: %v, want exactly %v", orderID, got, want)
	}
	return mails
}

func mailOfKind(t *testing.T, mails []mailDetail, kind string) mailDetail {
	t.Helper()
	for _, m := range mails {
		if mailKind(m.Subject) == kind {
			return m
		}
	}
	t.Errorf("no %q mail among %v", kind, kindsOf(mails))
	return mailDetail{}
}

func wantText(t *testing.T, m mailDetail, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(m.Text, p) {
			t.Errorf("mail %q lacks %q:\n%s", m.Subject, p, m.Text)
		}
	}
}

// checkoutTo places an order for qty items, with the e-mail address typed at checkout.
func checkoutTo(t *testing.T, sku string, qty int, typedEmail string, headers map[string]string) string {
	t.Helper()
	code, _, q := call(t, http.MethodPost, pricingURL+"/v1/quotes", map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": qty}}}, nil)
	if code != http.StatusCreated {
		t.Fatalf("quote: %d %v", code, q)
	}
	h := map[string]string{"Idempotency-Key": "e2e-" + randomHex(8)}
	for k, v := range headers {
		h[k] = v
	}
	body := map[string]any{"quoteId": q["id"], "email": typedEmail,
		"shippingAddress": map[string]any{"name": "Ada Lovelace", "line1": "Istiklal Cad. 1", "city": "Istanbul", "postalCode": "34430", "country": "TR"}}
	code, _, o := call(t, http.MethodPost, orderURL+"/v1/orders", body, h)
	if code != http.StatusAccepted || o["status"] != "PENDING" {
		t.Fatalf("place order: %d %v", code, o)
	}
	return o["orderId"].(string)
}

// republish produces a record again with the same key, value and headers, so the same event id.
func republish(t *testing.T, recs ...*kgo.Record) {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	for _, r := range recs {
		again := &kgo.Record{Topic: r.Topic, Key: r.Key, Value: r.Value, Headers: r.Headers}
		if err := cl.ProduceSync(context.Background(), again).FirstErr(); err != nil {
			t.Fatalf("republish to %s: %v", r.Topic, err)
		}
	}
}

func eventTypeOf(r *kgo.Record) string {
	for _, h := range r.Headers {
		if h.Key == "eventType" {
			return string(h.Value)
		}
	}
	return ""
}

// TestNotificationMails runs the cases side by side; each has its own products and orders.
func TestNotificationMails(t *testing.T) {
	me := customerURL + "/v1/customers/me"
	as := func(t *testing.T) map[string]string { return bearer(t, "-a") }
	code, _, profile := call(t, http.MethodPost, me, nil, as(t))
	account, _ := profile["email"].(string)
	if (code != http.StatusCreated && code != http.StatusOK) || account == "" {
		t.Fatalf("register the customer: %d %v", code, profile)
	}
	typed := func() string { return "typed-" + randomHex(6) + "@checkout.example" } // never the account address
	customerOrder := func(qty int) func(t *testing.T, sku string) string {
		return func(t *testing.T, sku string) string { return checkoutTo(t, sku, qty, typed(), as(t)) }
	}

	// Cases 1, 4, 5 and 6 share one flow, so that one sentinel order serves both the duplicate
	// and the guest check.
	t.Run("delivery, duplicate event, guest order", func(t *testing.T) {
		t.Parallel()
		typedA, guestAddr := typed(), "guest-"+randomHex(6)+"@checkout.example"
		skuA, skuG := stockedProduct(t, 3, cancelOrderUnit), stockedProduct(t, 1, cancelOrderUnit)
		a := checkoutTo(t, skuA, 2, typedA, as(t))
		g := checkoutTo(t, skuG, 1, guestAddr, nil)

		// case 1: confirmed, dispatched, delivered, to the account address
		mails := awaitMails(t, a, account, mailConfirmed, mailDispatched, mailDelivered)
		exactMails(t, a, mailConfirmed, mailDispatched, mailDelivered)
		wantText(t, mailOfKind(t, mails, mailConfirmed), skuA, "2 x ", "100.00 TRY each", "Total: 200.00 TRY")
		shipment, _ := readOrder(t, a)["shipment"].(map[string]any)
		carrier, _ := shipment["carrier"].(string)
		tracking, _ := shipment["trackingNumber"].(string)
		if carrier == "" || tracking == "" {
			t.Fatalf("delivered order without carrier or tracking number: %v", shipment)
		}
		wantText(t, mailOfKind(t, mails, mailDispatched), "Carrier: "+carrier, "Tracking number: "+tracking)
		if n := mailsTo(t, typedA); n != 0 {
			t.Errorf("%d mails went to the address typed at checkout (%s)", n, typedA)
		}

		// the guest order runs through the same events; wait until it is delivered
		waitFor(t, 120*time.Second, "guest order "+g+" to be DELIVERED", func() bool { return shipmentStatus(readOrder(t, g)) == "DELIVERED" })

		// case 4: the real OrderConfirmed and ShipmentDelivered of order A, published again
		var again []*kgo.Record
		for _, r := range orderRecords(t, a, topicOrder, topicShipment) {
			if et := eventTypeOf(r); et == "OrderConfirmed" || et == "ShipmentDelivered" {
				again = append(again, r)
			}
		}
		if len(again) != 2 {
			t.Fatalf("found %d of the two records to publish again", len(again))
		}
		republish(t, again...)

		// sentinel: a later order of the customer, mailed all the way to "delivered". Its events
		// follow the guest's delivery and the republished records, so what was going to arrive
		// from them has arrived by now.
		s := checkoutTo(t, stockedProduct(t, 1, cancelOrderUnit), 1, typed(), as(t))
		awaitMails(t, s, account, mailConfirmed, mailDispatched, mailDelivered)

		exactMails(t, a, mailConfirmed, mailDispatched, mailDelivered) // case 4
		if m := mailsOfOrder(t, g); len(m) != 0 {                      // case 5
			t.Errorf("guest order %s got mails: %v", g, kindsOf(m))
		}
		if n := mailsTo(t, guestAddr); n != 0 {
			t.Errorf("%d mails went to the guest address %s", n, guestAddr)
		}
	})

	t.Run("rejected order", func(t *testing.T) {
		t.Parallel()
		// 2 x 6 000.00 is above the fake payment limit (ADR-0013)
		r1 := customerOrder(2)(t, stockedProduct(t, 5, 600_000))
		mails := awaitMails(t, r1, account, mailRejected)
		wantText(t, mails[0], "could not be completed", "The payment did not go through.")

		// sentinel: a second, out-of-stock rejection that comes later
		r2 := customerOrder(2)(t, stockedProduct(t, 1, cancelOrderUnit))
		wantText(t, awaitMails(t, r2, account, mailRejected)[0], "out of stock")

		exactMails(t, r1, mailRejected)
	})

	t.Run("cancelled order", func(t *testing.T) {
		t.Parallel()
		run := cancelInTime(t, 5, customerOrder(2), as(t), nil, nil)
		mails := awaitMails(t, run.id, account, mailConfirmed, mailCancelled, mailRefunded)
		wantText(t, mailOfKind(t, mails, mailRefunded), "Amount: 200.00 TRY")
		wantText(t, mailOfKind(t, mails, mailCancelled), "has been cancelled", "A refund of your payment follows")
		// the carrier would have dispatched the parcel by now; wait for a pass of it, then count
		carrierPass(t)
		exactMails(t, run.id, mailConfirmed, mailCancelled, mailRefunded)
	})
}
