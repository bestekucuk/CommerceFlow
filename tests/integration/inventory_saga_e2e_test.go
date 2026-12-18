//go:build e2e

package integration

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iskorotkov/avro/v2"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sr"
)

func uuidV4() string {
	h := randomHex(16)
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

// latestSchema returns the registered schema and id of a subject.
func latestSchema(t *testing.T, reg *sr.Client, subject string) (avro.Schema, int) {
	t.Helper()
	s, err := reg.SchemaByVersion(context.Background(), subject, -1)
	if err != nil {
		t.Fatalf("subject %s: %v (run infrastructure/scripts/register-schemas.ps1)", subject, err)
	}
	parsed, err := avro.ParseWithCache(s.Schema.Schema, "", &avro.SchemaCache{})
	if err != nil {
		t.Fatal(err)
	}
	return parsed, s.ID
}

// sendCommand encodes a saga command with its registered schema and produces it, as
// order-service will. topic is cf.<aggregate>.commands.v1.
func sendCommand(t *testing.T, reg *sr.Client, topic, eventType, orderID string, payload map[string]any) string {
	t.Helper()
	aggregate := strings.Split(topic, ".")[1]
	schema, id := latestSchema(t, reg, topic+"-com.commerceflow.events."+aggregate+"."+eventType)
	eventID := uuidV4()
	payload["orderId"] = orderID
	body, err := avro.Marshal(schema, map[string]any{
		"metadata": map[string]any{
			"eventId": eventID, "eventType": eventType, "aggregateType": "order", "aggregateId": orderID,
			"occurredAt": time.Now().UTC().Truncate(time.Millisecond), "schemaVersion": 1, "correlationId": orderID,
			"causationId": nil, "producer": "e2e-test",
		},
		"payload": payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	value := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(value[1:], uint32(id))
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	rec := &kgo.Record{Topic: topic, Key: []byte(orderID), Value: append(value, body...),
		Headers: []kgo.RecordHeader{{Key: "id", Value: []byte(eventID)}, {Key: "eventType", Value: []byte(eventType)}}}
	if err := cl.ProduceSync(context.Background(), rec).FirstErr(); err != nil {
		t.Fatal(err)
	}
	return eventID
}

// awaitReply reads a reply topic until the reply for the order arrives and decodes it with
// the writer schema the registry holds for its id.
func awaitReply(t *testing.T, reg *sr.Client, topic, orderID, eventType string) (map[string]any, map[string]string) {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		fetches := cl.PollFetches(ctx)
		cancel()
		var found *kgo.Record
		fetches.EachRecord(func(r *kgo.Record) {
			h := map[string]string{}
			for _, x := range r.Headers {
				h[x.Key] = string(x.Value)
			}
			if string(r.Key) == orderID && h["eventType"] == eventType {
				found = r
			}
		})
		if found == nil {
			continue
		}
		headers := map[string]string{}
		for _, x := range found.Headers {
			headers[x.Key] = string(x.Value)
		}
		id := int(binary.BigEndian.Uint32(found.Value[1:5]))
		s, err := reg.SchemaByID(context.Background(), id)
		if err != nil {
			t.Fatalf("writer schema %d: %v", id, err)
		}
		parsed, err := avro.ParseWithCache(s.Schema, "", &avro.SchemaCache{})
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := avro.Unmarshal(parsed, found.Value[5:], &out); err != nil {
			t.Fatalf("decode %s: %v", eventType, err)
		}
		return out, headers
	}
	t.Fatalf("no %s for order %s on %s", eventType, orderID, topic)
	return nil, nil
}

type stockView struct {
	OnHand   int   `json:"onHand"`
	Reserved int   `json:"reserved"`
	Version  int64 `json:"version"`
}

func getStock(t *testing.T, sku string) (stockView, string, int) {
	t.Helper()
	r, err := http.Get(inventoryURL + "/v1/stock/" + sku)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var v stockView
	if r.StatusCode == http.StatusOK {
		_ = json.NewDecoder(r.Body).Decode(&v)
	}
	return v, r.Header.Get("ETag"), r.StatusCode
}

// TestInventoryReservationOverKafka verifies on the running stack: stock count over HTTP
// with ETag, then ReserveInventory -> inventory-service (inbox, row locks, outbox) ->
// Debezium -> StockReserved encoded with the REGISTERED schema id (pinned lookup), and the
// compensation path ReleaseInventory -> StockReleased.
func TestInventoryReservationOverKafka(t *testing.T) {
	reg, err := sr.NewClient(sr.URLs(registryURL))
	if err != nil {
		t.Fatal(err)
	}
	sku := "E2E-" + strings.ToUpper(randomHex(4))
	body := fmt.Sprintf(`{"name":"Saga Shoe","skus":[{"sku":"%s","name":"Size 42"}]}`, sku)
	create, _ := http.NewRequest(http.MethodPost, productURL+"/v1/products", strings.NewReader(body))
	create.Header.Set("Content-Type", "application/json")
	create.Header.Set("Authorization", "Bearer "+staffToken(t))
	resp, err := http.DefaultClient.Do(create)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create product: %d %s", resp.StatusCode, b)
	}
	var etag string
	waitFor(t, 60*time.Second, "stock item", func() bool {
		_, e, code := getStock(t, sku)
		etag = e
		return code == http.StatusOK
	})

	// count 5 items with the ETag; a second write with the old ETag loses
	put := func(onHand int, ifMatch string) int {
		req, _ := http.NewRequest(http.MethodPut, inventoryURL+"/v1/stock/"+sku+"/on-hand", strings.NewReader(fmt.Sprintf(`{"onHand":%d}`, onHand)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", ifMatch)
		req.Header.Set("Authorization", "Bearer "+staffToken(t))
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if code := put(5, etag); code != http.StatusOK {
		t.Fatalf("set on-hand: %d", code)
	}
	if code := put(6, etag); code != http.StatusPreconditionFailed {
		t.Fatalf("stale ETag: %d, want 412", code)
	}

	order := uuidV4()
	cmdID := sendCommand(t, reg, "cf.inventory.commands.v1", "ReserveInventory", order, map[string]any{"lines": []map[string]any{{"sku": sku, "quantity": 2}}})
	reserved, headers := awaitReply(t, reg, "cf.inventory.events.v1", order, "StockReserved")
	meta := reserved["metadata"].(map[string]any)
	payload := reserved["payload"].(map[string]any)
	if meta["causationId"] != cmdID || meta["correlationId"] != order || meta["producer"] != "inventory-service" ||
		headers["id"] != meta["eventId"] || payload["reservationId"] == nil {
		t.Fatalf("StockReserved: headers=%v record=%v", headers, reserved)
	}
	t.Logf("StockReserved ok: eventId=%v reservationId=%v traceparent=%q", meta["eventId"], payload["reservationId"], headers["traceparent"])
	if v, _, _ := getStock(t, sku); v.OnHand != 5 || v.Reserved != 2 {
		t.Fatalf("after reserve: %+v", v)
	}

	sendCommand(t, reg, "cf.inventory.commands.v1", "ReleaseInventory", order, map[string]any{"reason": "SAGA_COMPENSATION"})
	released, _ := awaitReply(t, reg, "cf.inventory.events.v1", order, "StockReleased")
	if released["payload"].(map[string]any)["reservationId"] != payload["reservationId"] {
		t.Fatalf("StockReleased: %v", released)
	}
	waitFor(t, 30*time.Second, "stock released", func() bool { v, _, _ := getStock(t, sku); return v.Reserved == 0 && v.OnHand == 5 })
}
