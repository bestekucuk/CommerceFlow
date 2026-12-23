//go:build e2e

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/sr"
)

// Cancelling a confirmed order (CF-062, ADR-0016) on the Compose stack with every service real:
//
//	POST /v1/orders/{id}/cancellation -> order-service (REQUESTED, OrderCancellationRequested)
//	  -> shipping-service decides under the shipment's row lock
//	       not dispatched: ShipmentCancelled -> order CANCELLED + OrderCancelled
//	                         -> payment-service PaymentRefunded, inventory-service StockReleased(ORDER_CANCELLED)
//	       dispatched:     nothing new; order-service answers 409 / REFUSED
//
// FAKE_CARRIER_STEP is 10s in Compose, so a cancellation has to follow CONFIRMED at once. When the
// carrier was faster anyway (REFUSED or 409 order-already-dispatched) the case places a new
// order, at most three times, instead of relying on timing.

const (
	problemBase     = "https://commerceflow.dev/problems/"
	topicOrder      = "cf.order.events.v1"
	topicShipment   = "cf.shipment.events.v1"
	topicPayment    = "cf.payment.events.v1"
	topicInventory  = "cf.inventory.events.v1"
	cancelAttempts  = 3
	cancelOrderUnit = 10_000 // minor units per item, well below the fake payment limit
)

func cancelURL(id string) string { return orderURL + "/v1/orders/" + id + "/cancellation" }

func cancelOrder(t *testing.T, id string, headers map[string]string) (int, http.Header, map[string]any) {
	t.Helper()
	return call(t, http.MethodPost, cancelURL(id), nil, headers)
}

func readOrder(t *testing.T, id string) map[string]any {
	t.Helper()
	_, _, o := call(t, http.MethodGet, orderURL+"/v1/orders/"+id, nil, staff(t, nil))
	return o
}

// pollOrder reads the order (as staff, who may read every order) every 250 ms until cond holds.
func pollOrder(t *testing.T, id string, timeout time.Duration, what string, cond func(o map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		o := readOrder(t, id)
		if cond(o) {
			return o
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s of order %s; last: %v", timeout, what, id, o)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func cancellationStatus(o map[string]any) string {
	c, _ := o["cancellation"].(map[string]any)
	s, _ := c["status"].(string)
	return s
}

func shipmentStatus(o map[string]any) string {
	s, _ := o["shipment"].(map[string]any)
	v, _ := s["status"].(string)
	return v
}

func problemType(b map[string]any) string { s, _ := b["type"].(string); return s }

// endOffsets returns the next offset of every partition of the topics.
func endOffsets(ctx context.Context, t *testing.T, cl *kgo.Client, topics []string) map[string]map[int32]int64 {
	t.Helper()
	meta := kmsg.NewPtrMetadataRequest()
	for _, tp := range topics {
		rt := kmsg.NewMetadataRequestTopic()
		rt.Topic = kmsg.StringPtr(tp)
		meta.Topics = append(meta.Topics, rt)
	}
	mresp, err := meta.RequestWith(ctx, cl)
	if err != nil {
		t.Fatalf("topic metadata: %v", err)
	}
	list := kmsg.NewPtrListOffsetsRequest()
	list.ReplicaID = -1
	for _, mt := range mresp.Topics {
		lt := kmsg.NewListOffsetsRequestTopic()
		lt.Topic = *mt.Topic
		for _, mp := range mt.Partitions {
			lp := kmsg.NewListOffsetsRequestTopicPartition()
			lp.Partition = mp.Partition
			lp.CurrentLeaderEpoch = -1
			lp.Timestamp = -1 // latest
			lt.Partitions = append(lt.Partitions, lp)
		}
		list.Topics = append(list.Topics, lt)
	}
	lresp, err := list.RequestWith(ctx, cl)
	if err != nil {
		t.Fatalf("list offsets: %v", err)
	}
	ends := map[string]map[int32]int64{}
	for _, lt := range lresp.Topics {
		ends[lt.Topic] = map[int32]int64{}
		for _, lp := range lt.Partitions {
			if lp.ErrorCode != 0 {
				t.Fatalf("list offsets %s/%d: error code %d", lt.Topic, lp.Partition, lp.ErrorCode)
			}
			ends[lt.Topic][lp.Partition] = lp.Offset
		}
	}
	return ends
}

// orderRecords reads the topics from the start up to their current end and returns the records
// with the order id as key. It does not wait for anything: call it after the outcome (or a
// sentinel) was seen.
func orderRecords(t *testing.T, orderID string, topics ...string) []*kgo.Record {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topics...),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ends := endOffsets(ctx, t, cl, topics)
	pending := map[string]map[int32]bool{}
	for tp, parts := range ends {
		pending[tp] = map[int32]bool{}
		for p, end := range parts {
			if end > 0 {
				pending[tp][p] = true
			}
		}
	}
	open := func() int {
		n := 0
		for _, p := range pending {
			n += len(p)
		}
		return n
	}
	var out []*kgo.Record
	for open() > 0 {
		if ctx.Err() != nil {
			t.Fatalf("reading %v up to their end offsets timed out", topics)
		}
		pollCtx, pollCancel := context.WithTimeout(ctx, 5*time.Second)
		fetches := cl.PollFetches(pollCtx)
		pollCancel()
		fetches.EachRecord(func(r *kgo.Record) {
			if string(r.Key) == orderID {
				out = append(out, r)
			}
			if r.Offset+1 >= ends[r.Topic][r.Partition] {
				delete(pending[r.Topic], r.Partition)
			}
		})
	}
	return out
}

// eventCounts counts, per "<topic> <eventType>", the records of orderRecords.
func eventCounts(t *testing.T, orderID string, topics ...string) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, r := range orderRecords(t, orderID, topics...) {
		for _, h := range r.Headers {
			if h.Key == "eventType" {
				counts[r.Topic+" "+string(h.Value)]++
			}
		}
	}
	return counts
}

func wantCounts(t *testing.T, got map[string]int, want map[string]int) {
	t.Helper()
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s: %d records, want %d (all: %v)", k, got[k], n, got)
		}
	}
}

// carrierPass is the sentinel for "nothing happens later": it places a fresh order and waits
// until the fake carrier has dispatched its shipment. The carrier looks at every open shipment
// in each step, so an older shipment that was not cancelled would have left by then.
func carrierPass(t *testing.T) {
	t.Helper()
	id := checkout(t, stockedProduct(t, 1, cancelOrderUnit), 1, "")
	waitFor(t, 120*time.Second, "sentinel order "+id+" to be dispatched", func() bool {
		s := shipmentStatus(readOrder(t, id))
		return s == "DISPATCHED" || s == "DELIVERED"
	})
}

type cancelRun struct {
	id, sku     string
	firstCode   int
	firstHeader http.Header
	first       map[string]any
	order       map[string]any // the cancelled order
}

// cancelInTime places an order with place, waits for CONFIRMED and sends the cancellation as
// actor at once. before runs just before that request, during right after it. It waits for the
// decision and returns when the order is CANCELLED; if the carrier was faster it tries again
// with a new product and order.
func cancelInTime(t *testing.T, stock int, place func(t *testing.T, sku string) string, actor map[string]string, before, during func(id string)) cancelRun {
	t.Helper()
	for attempt := 1; attempt <= cancelAttempts; attempt++ {
		sku := stockedProduct(t, stock, cancelOrderUnit)
		id := place(t, sku)
		o := pollOrder(t, id, 90*time.Second, "CONFIRMED", func(o map[string]any) bool {
			return o["status"] == "CONFIRMED" || o["status"] == "REJECTED"
		})
		if o["status"] != "CONFIRMED" {
			t.Fatalf("order %s: %v", id, o)
		}
		if before != nil {
			before(id)
		}
		code, h, body := cancelOrder(t, id, actor)
		if code == http.StatusConflict && problemType(body) == problemBase+"order-already-dispatched" {
			t.Logf("attempt %d: the parcel of order %s had already left (409), trying a new order", attempt, id)
			continue
		}
		if code != http.StatusAccepted {
			t.Fatalf("cancel order %s: %d %v", id, code, body)
		}
		if during != nil {
			during(id)
		}
		o = pollOrder(t, id, 90*time.Second, "cancellation to be decided", func(o map[string]any) bool {
			s := cancellationStatus(o)
			return s == "ACCEPTED" || s == "REFUSED"
		})
		if cancellationStatus(o) == "REFUSED" {
			t.Logf("attempt %d: shipping refused the cancellation of order %s (parcel left first), trying a new order", attempt, id)
			continue
		}
		if o["status"] != "CANCELLED" {
			t.Fatalf("cancellation ACCEPTED but order is not CANCELLED: %v", o)
		}
		return cancelRun{id: id, sku: sku, firstCode: code, firstHeader: h, first: body, order: o}
	}
	t.Fatalf("the carrier dispatched before the cancellation reached shipping in %d attempts in a row", cancelAttempts)
	return cancelRun{}
}

// verifyCancelledOnce checks the whole outcome of a cancellation that was accepted: refund done,
// stock returned, nothing dispatched later, and every event exactly once.
func verifyCancelledOnce(t *testing.T, run cancelRun, stock, qty int) {
	t.Helper()
	reg, err := sr.NewClient(sr.URLs(registryURL))
	if err != nil {
		t.Fatal(err)
	}
	id := run.id

	// the response to the first request: accepted, not yet decided
	if loc := run.firstHeader.Get("Location"); !strings.HasSuffix(loc, "/v1/orders/"+id) {
		t.Errorf("Location = %q", loc)
	}
	if run.first["status"] != "CONFIRMED" || cancellationStatus(run.first) != "REQUESTED" {
		t.Errorf("first response should show CONFIRMED with cancellation REQUESTED: %v", run.first)
	}

	// refund: order-service learns it from PaymentRefunded
	o := pollOrder(t, id, 90*time.Second, "refundedAt", func(o map[string]any) bool {
		c, _ := o["cancellation"].(map[string]any)
		return c["refundedAt"] != nil
	})
	if o["status"] != "CANCELLED" || cancellationStatus(o) != "ACCEPTED" || o["shipment"] != nil {
		t.Errorf("cancelled order: %v", o)
	}
	refunded, _ := awaitReply(t, reg, topicPayment, id, "PaymentRefunded")
	if p := refunded["payload"].(map[string]any); p["orderId"] != id ||
		p["amount"].(map[string]any)["amountMinor"] != int64(qty*cancelOrderUnit) {
		t.Errorf("PaymentRefunded: %v", refunded)
	}

	// stock: the release of the reservation says why, and on-hand is back at the start. The
	// release event is the proof; on-hand alone would also look right if nothing had happened yet.
	released, _ := awaitReply(t, reg, topicInventory, id, "StockReleased")
	if r := released["payload"].(map[string]any)["reason"]; r != "ORDER_CANCELLED" {
		t.Errorf("StockReleased reason = %v", r)
	}
	waitFor(t, 60*time.Second, "stock back at the start", func() bool {
		v, _, _ := getStock(t, run.sku)
		return v.OnHand == stock && v.Reserved == 0
	})

	// nothing leaves later: wait for a carrier pass, then count
	carrierPass(t)
	counts := eventCounts(t, id, topicOrder, topicShipment, topicPayment, topicInventory)
	wantCounts(t, counts, map[string]int{
		topicOrder + " OrderConfirmed":             1,
		topicOrder + " OrderCancellationRequested": 1,
		topicOrder + " OrderCancelled":             1,
		topicShipment + " ShipmentCancelled":       1,
		topicShipment + " ShipmentDispatched":      0,
		topicShipment + " ShipmentDelivered":       0,
		topicPayment + " PaymentAuthorized":        1,
		topicPayment + " PaymentRefunded":          1,
		topicInventory + " StockReleased":          1,
	})
	final := readOrder(t, id)
	if final["status"] != "CANCELLED" || final["shipment"] != nil {
		t.Errorf("after the carrier pass: %v", final)
	}
	if v, _, _ := getStock(t, run.sku); v.OnHand != stock || v.Reserved != 0 {
		t.Errorf("stock after the carrier pass: %+v, want onHand %d", v, stock)
	}
}

func bearer(t *testing.T, suffix string) map[string]string {
	t.Helper()
	return map[string]string{"Authorization": "Bearer " + clientToken(t, suffix)}
}

// TestOrderCancellation runs the cases side by side: each has its own products and orders.
func TestOrderCancellation(t *testing.T) {
	guest := func(qty int) func(t *testing.T, sku string) string {
		return func(t *testing.T, sku string) string { return checkout(t, sku, qty, "") }
	}
	customer := func(suffix string, qty int) func(t *testing.T, sku string) string {
		return func(t *testing.T, sku string) string {
			return checkoutAs(t, sku, qty, bearer(t, suffix))
		}
	}

	t.Run("cancelled before dispatch", func(t *testing.T) {
		t.Parallel()
		run := cancelInTime(t, 5, guest(2), nil, nil, nil)
		verifyCancelledOnce(t, run, 5, 2)
		t.Logf("order %s CANCELLED, refunded, stock back to 5", run.id)
	})

	t.Run("repeated cancellation", func(t *testing.T) {
		t.Parallel()
		// the second request follows the first at once (REQUESTED), the third comes after CANCELLED
		var second struct {
			code int
			body map[string]any
		}
		run := cancelInTime(t, 5, guest(1), nil, nil, func(id string) {
			second.code, _, second.body = cancelOrder(t, id, nil)
		})
		if second.code != http.StatusAccepted {
			t.Errorf("second request: %d %v", second.code, second.body)
		}
		code, _, third := cancelOrder(t, run.id, nil)
		if code != http.StatusAccepted || third["status"] != "CANCELLED" || cancellationStatus(third) != "ACCEPTED" {
			t.Errorf("request after CANCELLED: %d %v", code, third)
		}
		verifyCancelledOnce(t, run, 5, 1)
		// the repeat after the refund changes nothing either
		if code, _, again := cancelOrder(t, run.id, nil); code != http.StatusAccepted || again["status"] != "CANCELLED" {
			t.Errorf("request after the refund: %d %v", code, again)
		}
	})

	t.Run("refused after dispatch", func(t *testing.T) {
		t.Parallel()
		const stock, qty = 4, 2
		sku := stockedProduct(t, stock, cancelOrderUnit)
		id := checkout(t, sku, qty, "")
		waitFor(t, 90*time.Second, "stock committed", func() bool { v, _, _ := getStock(t, sku); return v.OnHand == stock-qty && v.Reserved == 0 })
		waitFor(t, 120*time.Second, "shipment of "+id+" to be DISPATCHED", func() bool {
			s := shipmentStatus(readOrder(t, id))
			return s == "DISPATCHED" || s == "DELIVERED"
		})
		code, _, body := cancelOrder(t, id, nil)
		if code != http.StatusConflict || problemType(body) != problemBase+"order-already-dispatched" {
			t.Fatalf("cancel after dispatch: %d %v", code, body)
		}
		// let the parcel arrive: a bounded, condition-based pause in which a wrong refund would show
		waitFor(t, 120*time.Second, "shipment of "+id+" to be DELIVERED", func() bool { return shipmentStatus(readOrder(t, id)) == "DELIVERED" })
		if code, _, body := cancelOrder(t, id, nil); code != http.StatusConflict || problemType(body) != problemBase+"order-already-dispatched" {
			t.Errorf("cancel after delivery: %d %v", code, body)
		}
		o := readOrder(t, id)
		if o["status"] != "CONFIRMED" || o["cancellation"] != nil {
			t.Errorf("order after the refused request: %v", o)
		}
		wantCounts(t, eventCounts(t, id, topicOrder, topicShipment, topicPayment, topicInventory), map[string]int{
			topicOrder + " OrderCancellationRequested": 0,
			topicOrder + " OrderCancelled":             0,
			topicShipment + " ShipmentCancelled":       0,
			topicShipment + " ShipmentDispatched":      1,
			topicPayment + " PaymentRefunded":          0,
			topicInventory + " StockReleased":          0,
		})
		if v, _, _ := getStock(t, sku); v.OnHand != stock-qty || v.Reserved != 0 {
			t.Errorf("stock changed: %+v, want onHand %d", v, stock-qty)
		}
	})

	t.Run("not confirmed", func(t *testing.T) {
		t.Parallel()
		sku := stockedProduct(t, 1, cancelOrderUnit)
		id := checkout(t, sku, 2, "") // more than in stock
		if o := awaitOrder(t, id); o["status"] != "REJECTED" {
			t.Fatalf("order: %v", o)
		}
		code, _, body := cancelOrder(t, id, nil)
		if code != http.StatusConflict || problemType(body) != problemBase+"order-not-cancellable" {
			t.Errorf("cancel a REJECTED order: %d %v", code, body)
		}
		if o := readOrder(t, id); o["status"] != "REJECTED" || o["cancellation"] != nil {
			t.Errorf("rejected order changed: %v", o)
		}
	})

	t.Run("access", func(t *testing.T) {
		t.Parallel() // so that its parallel children start together with the other cases
		// every case ends with an accepted cancellation, so check who the event says cancelled
		cancelledBy := func(t *testing.T, id, reason, by string) {
			t.Helper()
			reg, err := sr.NewClient(sr.URLs(registryURL))
			if err != nil {
				t.Fatal(err)
			}
			ev, _ := awaitReply(t, reg, topicOrder, id, "OrderCancelled")
			if p := ev["payload"].(map[string]any); p["reason"] != reason || p["cancelledBy"] != by {
				t.Errorf("OrderCancelled of %s: %v, want %s by %s", id, p, reason, by)
			}
		}

		t.Run("owner, others refused first", func(t *testing.T) {
			t.Parallel()
			run := cancelInTime(t, 2, customer("-a", 1), bearer(t, "-a"), func(id string) {
				for _, w := range []struct {
					who     string
					headers map[string]string
					want    int
				}{
					{"another customer", bearer(t, "-b"), http.StatusNotFound},
					{"nobody signed in", nil, http.StatusNotFound},
					{"an invalid token", map[string]string{"Authorization": "Bearer not-a-token"}, http.StatusUnauthorized},
				} {
					if code, _, b := cancelOrder(t, id, w.headers); code != w.want {
						t.Errorf("cancel by %s: %d %v, want %d", w.who, code, b, w.want)
					}
				}
				if o := readOrder(t, id); o["status"] != "CONFIRMED" || o["cancellation"] != nil {
					t.Errorf("a refused request left a trace: %v", o)
				}
			}, nil)
			cancelledBy(t, run.id, "CUSTOMER_REQUEST", "CUSTOMER")
		})

		t.Run("staff on a customer's order", func(t *testing.T) {
			t.Parallel()
			run := cancelInTime(t, 2, customer("-a", 1), staff(t, nil), nil, nil)
			cancelledBy(t, run.id, "STAFF_ACTION", "STAFF")
		})

		t.Run("guest order with only the id", func(t *testing.T) {
			t.Parallel()
			run := cancelInTime(t, 2, guest(1), nil, nil, nil)
			cancelledBy(t, run.id, "CUSTOMER_REQUEST", "CUSTOMER")
		})

		t.Run("staff on a guest order", func(t *testing.T) {
			t.Parallel()
			run := cancelInTime(t, 2, guest(1), staff(t, nil), nil, nil)
			cancelledBy(t, run.id, "STAFF_ACTION", "STAFF")
		})

		t.Run("unknown and malformed ids", func(t *testing.T) {
			t.Parallel()
			if code, _, b := cancelOrder(t, uuidV4(), nil); code != http.StatusNotFound {
				t.Errorf("unknown id as guest: %d %v", code, b)
			}
			if code, _, b := cancelOrder(t, uuidV4(), staff(t, nil)); code != http.StatusNotFound {
				t.Errorf("unknown id as staff: %d %v", code, b)
			}
			if code, _, b := cancelOrder(t, "not-a-uuid", nil); code != http.StatusBadRequest {
				t.Errorf("malformed id: %d %v", code, b)
			}
		})
	})
}
