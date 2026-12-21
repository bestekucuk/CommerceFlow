package application

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/domain"
)

const (
	orderA = "0190d1c4-6b8c-7c3e-9f5e-00000000a001"
	orderB = "0190d1c4-6b8c-7c3e-9f5e-00000000b001"
)

// memStock is an in-memory StockStore; a failed transaction leaves no trace.
type memStock struct {
	stock        map[domain.SKU]domain.StockItem
	reservations map[string]domain.Reservation
	inbox        map[string]bool
	published    []OutgoingEvent
}

func newMemStock(items ...domain.StockItem) *memStock {
	m := &memStock{stock: map[domain.SKU]domain.StockItem{}, reservations: map[string]domain.Reservation{}, inbox: map[string]bool{}}
	for _, it := range items {
		m.stock[it.SKU] = it
	}
	return m
}

func (m *memStock) InStockTx(_ context.Context, fn func(StockTx) error) error {
	tx := &memTx{m: m, stock: map[domain.SKU]domain.StockItem{}, reservations: map[string]domain.Reservation{}, inbox: map[string]bool{}}
	for k, v := range m.stock {
		tx.stock[k] = v
	}
	for k, v := range m.reservations {
		tx.reservations[k] = v
	}
	for k, v := range m.inbox {
		tx.inbox[k] = v
	}
	if err := fn(tx); err != nil {
		return err
	}
	m.stock, m.reservations, m.inbox = tx.stock, tx.reservations, tx.inbox
	m.published = append(m.published, tx.published...)
	return nil
}

type memTx struct {
	m            *memStock
	stock        map[domain.SKU]domain.StockItem
	reservations map[string]domain.Reservation
	inbox        map[string]bool
	published    []OutgoingEvent
}

func (t *memTx) RecordInbox(_ context.Context, id, consumer string) (bool, error) {
	k := consumer + "/" + id
	if t.inbox[k] {
		return true, nil
	}
	t.inbox[k] = true
	return false, nil
}

func (t *memTx) LockStock(_ context.Context, skus []domain.SKU) (map[domain.SKU]domain.StockItem, error) {
	out := map[domain.SKU]domain.StockItem{}
	for _, s := range skus {
		if it, ok := t.stock[s]; ok {
			out[s] = it
		}
	}
	return out, nil
}

func (t *memTx) SaveStock(_ context.Context, it domain.StockItem) error {
	if t.stock[it.SKU].Version != it.Version {
		return errors.New("version moved")
	}
	it.Version++
	t.stock[it.SKU] = it
	return nil
}

func (t *memTx) FindReservation(_ context.Context, orderID string) (*domain.Reservation, error) {
	for _, r := range t.reservations {
		if r.OrderID == orderID {
			return &r, nil
		}
	}
	return nil, nil
}

func (t *memTx) InsertReservation(_ context.Context, r domain.Reservation) error {
	t.reservations[r.ID] = r
	return nil
}

func (t *memTx) SetReservationStatus(_ context.Context, id string, s domain.ReservationStatus) error {
	r := t.reservations[id]
	r.Status = s
	t.reservations[id] = r
	return nil
}

func (t *memTx) DueReservations(_ context.Context, now time.Time, limit int) ([]string, error) {
	var out []string
	for _, r := range t.reservations {
		if r.Status == domain.ReservationActive && r.ExpiresAt.Before(now) && len(out) < limit {
			out = append(out, r.OrderID)
		}
	}
	return out, nil
}

func (t *memTx) Publish(_ context.Context, e OutgoingEvent) error {
	t.published = append(t.published, e)
	return nil
}

var fixedNow = time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)

func uc(m *memStock) *Reservations {
	return NewReservations(m, func() time.Time { return fixedNow }, 15*time.Minute)
}

func meta(id, typ, order string) MessageMeta {
	return MessageMeta{EventID: id, EventType: typ, AggregateID: order, SchemaVersion: 1, CorrelationID: order}
}

func reserve(id, order string, lines ...domain.Line) ReserveInventory {
	return ReserveInventory{MessageMeta: meta(id, "ReserveInventory", order), OrderID: order, Lines: lines}
}

func eid(n byte) string {
	return "0190d1c4-6b8c-7c3e-9f5e-0000000000" + string([]byte{'0' + n/10, '0' + n%10})
}

func TestReserve_AllOrNothingAndReplies(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 3}, domain.StockItem{SKU: "SHOE-43", OnHand: 1})
	u := uc(m)

	out, err := u.Reserve(context.Background(), reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}, domain.Line{SKU: "SHOE-43", Quantity: 1}))
	if err != nil || out != OutcomeProcessed {
		t.Fatalf("reserve: %v %v", out, err)
	}
	if m.stock["SHOE-42"].Reserved != 2 || m.stock["SHOE-43"].Reserved != 1 {
		t.Fatalf("reserved not applied: %+v", m.stock)
	}
	ev := m.published[0]
	if ev.EventType != "StockReserved" || ev.Key != orderA || ev.CausationID != eid(1) || ev.Topic != EventsTopic ||
		ev.Payload["expiresAt"] != fixedNow.Add(15*time.Minute) || len(ev.Payload["lines"].([]map[string]any)) != 2 {
		t.Fatalf("unexpected reply: %+v", ev)
	}

	// order B wants more than what is left: nothing changes, failure reply names the line
	out, err = u.Reserve(context.Background(), reserve(eid(2), orderB, domain.Line{SKU: "SHOE-42", Quantity: 2}, domain.Line{SKU: "SHOE-43", Quantity: 0 + 1}))
	if err != nil || out != OutcomeProcessed {
		t.Fatalf("reserve B: %v %v", out, err)
	}
	fail := m.published[1]
	if fail.EventType != "StockReservationFailed" || fail.Payload["reason"] != "INSUFFICIENT_STOCK" ||
		len(fail.Payload["unavailable"].([]map[string]any)) != 2 {
		t.Fatalf("unexpected failure reply: %+v", fail)
	}
	if m.stock["SHOE-42"].Reserved != 2 || len(m.reservations) != 1 {
		t.Fatal("a failed reservation must not change stock")
	}
}

func TestReserve_DuplicatesAndRetries(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	cmd := reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2})
	if _, err := u.Reserve(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	if out, _ := u.Reserve(context.Background(), cmd); out != OutcomeDuplicate || len(m.published) != 1 {
		t.Fatalf("same command twice: outcome %v, %d replies", out, len(m.published))
	}
	// the saga retries with a new command id: same answer, no second reservation
	retry := reserve(eid(2), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2})
	if _, err := u.Reserve(context.Background(), retry); err != nil {
		t.Fatal(err)
	}
	if m.stock["SHOE-42"].Reserved != 2 || len(m.published) != 2 || m.published[1].EventType != "StockReserved" ||
		m.published[1].Payload["reservationId"] != m.published[0].Payload["reservationId"] {
		t.Fatalf("retry must repeat the answer: %+v", m.published)
	}
}

func TestReserve_UnknownSKUAndInvalidCommands(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	if _, err := u.Reserve(context.Background(), reserve(eid(1), orderA, domain.Line{SKU: "NOPE-1", Quantity: 1})); err != nil {
		t.Fatal(err)
	}
	if m.published[0].Payload["reason"] != "UNKNOWN_SKU" {
		t.Fatalf("reason = %v", m.published[0].Payload["reason"])
	}
	invalid := map[string]ReserveInventory{
		"no lines":     reserve(eid(2), orderA),
		"bad order id": reserve(eid(3), "o-1", domain.Line{SKU: "SHOE-42", Quantity: 1}),
		"key mismatch": {MessageMeta: meta(eid(4), "ReserveInventory", orderB), OrderID: orderA, Lines: []domain.Line{{SKU: "SHOE-42", Quantity: 1}}},
		"wrong type":   {MessageMeta: meta(eid(5), "ReleaseInventory", orderA), OrderID: orderA, Lines: []domain.Line{{SKU: "SHOE-42", Quantity: 1}}},
		"bad quantity": reserve(eid(6), orderA, domain.Line{SKU: "SHOE-42", Quantity: 100}),
		"bad event id": {MessageMeta: meta("e-1", "ReserveInventory", orderA), OrderID: orderA, Lines: []domain.Line{{SKU: "SHOE-42", Quantity: 1}}},
	}
	for name, c := range invalid {
		if _, err := u.Reserve(context.Background(), c); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%s: err = %v, want ErrInvalidEvent", name, err)
		}
	}
}

func TestRelease_GivesBackAndAlwaysReplies(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	release := func(id, order string) ReleaseInventory {
		return ReleaseInventory{MessageMeta: meta(id, "ReleaseInventory", order), OrderID: order, Reason: "SAGA_COMPENSATION"}
	}
	// nothing reserved yet: still a reply, with no reservation id
	if _, err := u.Release(context.Background(), release(eid(1), orderA)); err != nil {
		t.Fatal(err)
	}
	if ev := m.published[0]; ev.EventType != "StockReleased" || ev.Payload["reservationId"] != nil {
		t.Fatalf("empty release reply: %+v", ev)
	}
	_, _ = u.Reserve(context.Background(), reserve(eid(2), orderB, domain.Line{SKU: "SHOE-42", Quantity: 4}))
	if _, err := u.Release(context.Background(), release(eid(3), orderB)); err != nil {
		t.Fatal(err)
	}
	if m.stock["SHOE-42"].Reserved != 0 || m.published[2].Payload["reservationId"] == nil {
		t.Fatalf("release did not give stock back: %+v %+v", m.stock, m.published[2])
	}
	// a late retry of the reservation must not revive it
	_, _ = u.Reserve(context.Background(), reserve(eid(4), orderB, domain.Line{SKU: "SHOE-42", Quantity: 4}))
	if m.stock["SHOE-42"].Reserved != 0 || m.published[3].EventType != "StockReservationFailed" {
		t.Fatalf("released reservation revived: %+v", m.published[3])
	}
}

func TestCommit_DecrementsStockOnce(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	_, _ = u.Reserve(context.Background(), reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}))
	confirmed := OrderConfirmed{MessageMeta: meta(eid(2), "OrderConfirmed", orderA), OrderID: orderA}
	for i := 0; i < 2; i++ {
		if _, err := u.Commit(context.Background(), confirmed); err != nil {
			t.Fatal(err)
		}
	}
	if it := m.stock["SHOE-42"]; it.OnHand != 3 || it.Reserved != 0 {
		t.Fatalf("after commit: %+v", it)
	}
	// unknown order: no-op, no error
	if _, err := u.Commit(context.Background(), OrderConfirmed{MessageMeta: meta(eid(3), "OrderConfirmed", orderB), OrderID: orderB}); err != nil {
		t.Fatal(err)
	}
	// release after commit does not put stock back
	_, _ = u.Release(context.Background(), ReleaseInventory{MessageMeta: meta(eid(4), "ReleaseInventory", orderA), OrderID: orderA})
	if it := m.stock["SHOE-42"]; it.OnHand != 3 || it.Reserved != 0 {
		t.Fatalf("committed stock changed by release: %+v", it)
	}
}

func TestSetOnHand(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5, Version: 3})
	u := uc(m)
	v := int64(3)
	if _, err := u.SetOnHand(context.Background(), "SHOE-42", 7, nil); !errors.Is(err, ErrPreconditionRequired) {
		t.Fatalf("missing If-Match: %v", err)
	}
	stale := int64(2)
	if _, err := u.SetOnHand(context.Background(), "SHOE-42", 7, &stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale: %v", err)
	}
	got, err := u.SetOnHand(context.Background(), "SHOE-42", 7, &v)
	if err != nil || got.OnHand != 7 || got.Version != 4 || m.stock["SHOE-42"].Version != 4 {
		t.Fatalf("SetOnHand = %+v, %v", got, err)
	}
	if _, err := u.SetOnHand(context.Background(), "NOPE-1", 1, &v); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown sku: %v", err)
	}
}

func TestExpireDue_ReleasesAbandonedReservations(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	now := fixedNow
	u := NewReservations(m, func() time.Time { return now }, 15*time.Minute)
	_, _ = u.Reserve(context.Background(), reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}))

	if n, err := u.ExpireDue(context.Background(), 10); err != nil || n != 0 {
		t.Fatalf("nothing is due yet: %d %v", n, err)
	}
	now = fixedNow.Add(16 * time.Minute)
	if n, err := u.ExpireDue(context.Background(), 10); err != nil || n != 1 {
		t.Fatalf("ExpireDue = %d, %v", n, err)
	}
	ev := m.published[len(m.published)-1]
	if ev.EventType != "StockReleased" || ev.Payload["reason"] != "EXPIRED" || ev.Payload["reservationId"] == nil || ev.Key != orderA {
		t.Fatalf("expiry reply: %+v", ev)
	}
	if m.stock["SHOE-42"].Reserved != 0 {
		t.Fatal("expired stock not given back")
	}
	// the late confirmation cannot take stock it no longer holds
	out, err := u.Commit(context.Background(), OrderConfirmed{MessageMeta: meta(eid(2), "OrderConfirmed", orderA), OrderID: orderA})
	if err != nil || out != OutcomeInconsistent || m.stock["SHOE-42"].OnHand != 5 {
		t.Fatalf("confirm after expiry: %v %v %+v", out, err, m.stock["SHOE-42"])
	}
}

func TestInconsistentSagaMessagesAreAnsweredAndFlagged(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5}, domain.StockItem{SKU: "SHOE-43", OnHand: 5})
	u := uc(m)
	_, _ = u.Reserve(context.Background(), reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}))

	// retry for the same order with different lines: the first answer stands
	out, err := u.Reserve(context.Background(), reserve(eid(2), orderA, domain.Line{SKU: "SHOE-43", Quantity: 1}))
	if err != nil || out != OutcomeInconsistent || m.stock["SHOE-43"].Reserved != 0 || m.published[1].EventType != "StockReserved" {
		t.Fatalf("mismatched retry: %v %v", out, err)
	}

	// release after confirmation: nothing is released, reply says so
	_, _ = u.Commit(context.Background(), OrderConfirmed{MessageMeta: meta(eid(3), "OrderConfirmed", orderA), OrderID: orderA})
	out, err = u.Release(context.Background(), ReleaseInventory{MessageMeta: meta(eid(4), "ReleaseInventory", orderA), OrderID: orderA, Reason: "SAGA_COMPENSATION"})
	last := m.published[len(m.published)-1]
	if err != nil || out != OutcomeInconsistent || last.Payload["reservationId"] != nil || last.Payload["reason"] != "UNKNOWN" {
		t.Fatalf("release of committed stock: %v %v %+v", out, err, last)
	}
	if it := m.stock["SHOE-42"]; it.OnHand != 3 || it.Reserved != 0 {
		t.Fatalf("committed stock changed: %+v", it)
	}

	// a second confirmation of a committed order is fine, not inconsistent
	if out, _ := u.Commit(context.Background(), OrderConfirmed{MessageMeta: meta(eid(5), "OrderConfirmed", orderA), OrderID: orderA}); out != OutcomeProcessed {
		t.Fatalf("second confirm: %v", out)
	}
}

func TestRelease_PassesTheRequestedReason(t *testing.T) {
	m := newMemStock()
	u := uc(m)
	_, _ = u.Release(context.Background(), ReleaseInventory{MessageMeta: meta(eid(1), "ReleaseInventory", orderA), OrderID: orderA, Reason: "UNKNOWN"})
	_, _ = u.Release(context.Background(), ReleaseInventory{MessageMeta: meta(eid(2), "ReleaseInventory", orderB), OrderID: orderB, Reason: "ORDER_CANCELLED"})
	if m.published[0].Payload["reason"] != "UNKNOWN" || m.published[1].Payload["reason"] != "ORDER_CANCELLED" {
		t.Fatalf("reasons: %v %v", m.published[0].Payload["reason"], m.published[1].Payload["reason"])
	}
}

func cancelled(id, order string) OrderCancelled {
	return OrderCancelled{MessageMeta: meta(id, "OrderCancelled", order), OrderID: order}
}

func TestReturnStock_CommittedStockComesBackOnce(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5}, domain.StockItem{SKU: "SHOE-43", OnHand: 2})
	u := uc(m)
	ctx := context.Background()
	_, _ = u.Reserve(ctx, reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}, domain.Line{SKU: "SHOE-43", Quantity: 1}))
	_, _ = u.Commit(ctx, OrderConfirmed{MessageMeta: meta(eid(2), "OrderConfirmed", orderA), OrderID: orderA})
	if m.stock["SHOE-42"].OnHand != 3 || m.stock["SHOE-43"].OnHand != 1 {
		t.Fatalf("after commit: %+v", m.stock)
	}
	before := len(m.published)

	cases := []struct {
		name string
		id   string
		want Outcome
	}{
		{"first delivery", eid(3), OutcomeProcessed},
		{"same event id again", eid(3), OutcomeDuplicate},
		{"new event id", eid(4), OutcomeProcessed},
	}
	for _, c := range cases {
		out, err := u.ReturnStock(ctx, cancelled(c.id, orderA))
		if err != nil || out != c.want {
			t.Fatalf("%s: %v %v, want %v", c.name, out, err, c.want)
		}
		if m.stock["SHOE-42"].OnHand != 5 || m.stock["SHOE-43"].OnHand != 2 || m.stock["SHOE-42"].Reserved != 0 {
			t.Fatalf("%s: stock %+v", c.name, m.stock)
		}
	}
	// first and third delivery answer; the duplicate does not
	if got := m.published[before:]; len(got) != 2 {
		t.Fatalf("replies = %d, want 2", len(got))
	}
	ev := m.published[before]
	if ev.EventType != "StockReleased" || ev.Topic != EventsTopic || ev.Key != orderA || ev.CausationID != eid(3) ||
		ev.Payload["reason"] != "ORDER_CANCELLED" || ev.Payload["reservationId"] == nil || ev.Payload["orderId"] != orderA {
		t.Fatalf("reply: %+v", ev)
	}
	for _, r := range m.reservations {
		if r.Status != domain.ReservationReleased {
			t.Fatalf("reservation status %s", r.Status)
		}
	}
	// a confirmation replayed after the cancellation takes nothing
	if out, _ := u.Commit(ctx, OrderConfirmed{MessageMeta: meta(eid(5), "OrderConfirmed", orderA), OrderID: orderA}); out != OutcomeInconsistent ||
		m.stock["SHOE-42"].OnHand != 5 {
		t.Fatalf("late confirm: %v %+v", out, m.stock["SHOE-42"])
	}
}

func TestReturnStock_BeforeConfirmationReleasesTheHold(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	ctx := context.Background()
	_, _ = u.Reserve(ctx, reserve(eid(1), orderA, domain.Line{SKU: "SHOE-42", Quantity: 2}))
	if out, err := u.ReturnStock(ctx, cancelled(eid(2), orderA)); err != nil || out != OutcomeInconsistent {
		t.Fatalf("cancel of an active reservation: %v %v", out, err)
	}
	if it := m.stock["SHOE-42"]; it.OnHand != 5 || it.Reserved != 0 {
		t.Fatalf("after cancel of an active reservation: %+v", it)
	}
	// OrderConfirmed arrives late: stock stays, flagged
	out, err := u.Commit(ctx, OrderConfirmed{MessageMeta: meta(eid(3), "OrderConfirmed", orderA), OrderID: orderA})
	if err != nil || out != OutcomeInconsistent || m.stock["SHOE-42"].OnHand != 5 {
		t.Fatalf("late confirm: %v %v %+v", out, err, m.stock["SHOE-42"])
	}
	// a second cancel changes nothing and is no longer flagged
	if out, err := u.ReturnStock(ctx, cancelled(eid(4), orderA)); err != nil || out != OutcomeProcessed || m.stock["SHOE-42"].OnHand != 5 || m.stock["SHOE-42"].Reserved != 0 {
		t.Fatalf("second cancel: %v %+v", err, m.stock["SHOE-42"])
	}
}

func TestReturnStock_WithoutReservationStillAnswers(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: 5})
	u := uc(m)
	if out, err := u.ReturnStock(context.Background(), cancelled(eid(1), orderA)); err != nil || out != OutcomeInconsistent {
		t.Fatalf("%v %v", out, err)
	}
	ev := m.published[0]
	if ev.EventType != "StockReleased" || ev.Payload["reservationId"] != nil || ev.Payload["reason"] != "ORDER_CANCELLED" || m.stock["SHOE-42"].OnHand != 5 {
		t.Fatalf("reply: %+v", ev)
	}
}

func TestReturnStock_InvalidMessages(t *testing.T) {
	u := uc(newMemStock())
	invalid := map[string]OrderCancelled{
		"wrong type":   {MessageMeta: meta(eid(1), "OrderConfirmed", orderA), OrderID: orderA},
		"key mismatch": {MessageMeta: meta(eid(2), "OrderCancelled", orderB), OrderID: orderA},
		"bad order id": cancelled(eid(3), "o-1"),
		"bad event id": cancelled("e-1", orderA),
	}
	for name, c := range invalid {
		if _, err := u.ReturnStock(context.Background(), c); !errors.Is(err, ErrInvalidEvent) {
			t.Errorf("%s: err = %v, want ErrInvalidEvent", name, err)
		}
	}
}

func TestReturnStock_OverflowIsPermanentAndChangesNothing(t *testing.T) {
	m := newMemStock(domain.StockItem{SKU: "SHOE-42", OnHand: math.MaxInt32 - 1})
	m.reservations["r1"] = domain.Reservation{ID: "r1", OrderID: orderA, Status: domain.ReservationCommitted,
		Lines: []domain.Line{{SKU: "SHOE-42", Quantity: 2}}}
	_, err := uc(m).ReturnStock(context.Background(), cancelled(eid(1), orderA))
	if !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("err = %v, want ErrInvalidEvent", err)
	}
	if m.stock["SHOE-42"].OnHand != math.MaxInt32-1 || m.reservations["r1"].Status != domain.ReservationCommitted ||
		len(m.published) != 0 || len(m.inbox) != 0 {
		t.Fatalf("a failed return must leave no trace: %+v %+v %d %d", m.stock, m.reservations, len(m.published), len(m.inbox))
	}
}
