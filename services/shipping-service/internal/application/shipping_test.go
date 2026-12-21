package application

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

const (
	orderID = "0190d1c4-6b8c-7c3e-9f5e-000000000001"
	event1  = "0190d1c4-6b8c-7c3e-9f5e-000000000011"
	event2  = "0190d1c4-6b8c-7c3e-9f5e-000000000012"
	event3  = "0190d1c4-6b8c-7c3e-9f5e-000000000013"
)

var now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

// memory is a Store whose transaction keeps its writes only when fn succeeds.
type memory struct {
	inbox     map[string]bool
	cancelled map[string]time.Time       // orders whose cancellation is on record, with its time
	shipments map[string]domain.Shipment // by tracking number
	events    []OutgoingEvent
	failWrite error
}

func newMemory() *memory {
	return &memory{inbox: map[string]bool{}, cancelled: map[string]time.Time{}, shipments: map[string]domain.Shipment{}}
}

func (m *memory) InTx(_ context.Context, fn func(Tx) error) error {
	c := newMemory()
	c.failWrite = m.failWrite
	for k := range m.inbox {
		c.inbox[k] = true
	}
	for k, v := range m.cancelled {
		c.cancelled[k] = v
	}
	for k, v := range m.shipments {
		c.shipments[k] = v
	}
	c.events = slices.Clone(m.events)
	if err := fn(c); err != nil {
		return err
	}
	*m = *c
	return nil
}

func (m *memory) RecordInbox(_ context.Context, id, consumer string) (bool, error) {
	seen := m.inbox[id+consumer]
	m.inbox[id+consumer] = true
	return !seen, nil
}

func (m *memory) AddShipment(_ context.Context, s domain.Shipment) (bool, error) {
	if _, ok := m.shipments[s.Booking.TrackingNumber]; ok {
		return false, nil
	}
	m.shipments[s.Booking.TrackingNumber] = s
	return true, nil
}

func (m *memory) LockOrder(context.Context, string) error { return nil }

func (m *memory) MarkOrderCancelled(_ context.Context, orderID string, at time.Time) (time.Time, error) {
	if first, ok := m.cancelled[orderID]; ok {
		return first, nil
	}
	m.cancelled[orderID] = at
	return at, nil
}

func (m *memory) IsOrderCancelled(_ context.Context, orderID string) (bool, error) {
	_, ok := m.cancelled[orderID]
	return ok, nil
}

func (m *memory) LockByOrder(_ context.Context, orderID string) (domain.Shipment, error) {
	for _, s := range m.shipments {
		if s.OrderID == orderID {
			return s, nil
		}
	}
	return domain.Shipment{}, ErrNotFound
}

func (m *memory) LockByTracking(_ context.Context, n string) (domain.Shipment, error) {
	s, ok := m.shipments[n]
	if !ok {
		return s, ErrNotFound
	}
	return s, nil
}

func (m *memory) SetStatus(_ context.Context, id string, status domain.Status) error {
	for k, s := range m.shipments {
		if s.ID == id {
			s.Status = status
			m.shipments[k] = s
		}
	}
	return nil
}

func (m *memory) Publish(_ context.Context, e OutgoingEvent) error {
	if m.failWrite != nil {
		return m.failWrite
	}
	m.events = append(m.events, e)
	return nil
}

func (m *memory) types() []string {
	var out []string
	for _, e := range m.events {
		out = append(out, e.Type)
	}
	return out
}

type stubCarrier struct {
	err error
	// onBook runs while booking, as a cancellation arriving meanwhile would
	onBook func()
	// cancelled collects the withdrawn bookings; cancelErr makes withdrawing fail
	cancelled *[]string
	cancelErr error
	booked    *int
}

func (c stubCarrier) Book(_ context.Context, id string) (domain.Booking, error) {
	if c.booked != nil {
		*c.booked++
	}
	if c.onBook != nil {
		c.onBook()
	}
	return domain.Booking{Carrier: "Stub", TrackingNumber: "T-" + id}, c.err
}

func (c stubCarrier) CancelBooking(_ context.Context, id string) error {
	if c.cancelled != nil {
		*c.cancelled = append(*c.cancelled, id)
	}
	return c.cancelErr
}

func confirmed(eventID string) OrderConfirmed {
	return OrderConfirmed{Meta: Meta{EventID: eventID, EventType: "OrderConfirmed", AggregateID: orderID, CorrelationID: "corr", SchemaVersion: 1},
		OrderID: orderID, Lines: []domain.Line{{SKU: "A", Quantity: 1}}}
}

func service(m *memory) *Shipping { return New(m, stubCarrier{}, func() time.Time { return now }) }

func TestCreateShipment_OncePerOrder(t *testing.T) {
	m := newMemory()
	s := service(m)
	for i, step := range []struct {
		event string
		want  Outcome
	}{{event1, Processed}, {event1, Duplicate}, {event2, Duplicate}} { // redelivery, then a second event for the order
		if got, err := s.CreateShipment(context.Background(), confirmed(step.event)); err != nil || got != step.want {
			t.Fatalf("step %d: %s, %v", i, got, err)
		}
	}
	if len(m.shipments) != 1 || !slices.Equal(m.types(), []string{"ShipmentCreated"}) {
		t.Fatalf("shipments = %d, events = %v", len(m.shipments), m.types())
	}
	e := m.events[0]
	if e.OrderID != orderID || e.CausationID != event1 || e.CorrelationID != "corr" || e.Payload["shipmentId"] != DerivedID("shipment:"+orderID) {
		t.Fatalf("event = %+v", e)
	}
}

func TestCreateShipment_Refuses(t *testing.T) {
	for name, change := range map[string]func(*OrderConfirmed){
		"other type":      func(e *OrderConfirmed) { e.EventType = "OrderCreated" },
		"other version":   func(e *OrderConfirmed) { e.SchemaVersion = 2 },
		"bad event id":    func(e *OrderConfirmed) { e.EventID = "x" },
		"other aggregate": func(e *OrderConfirmed) { e.AggregateID = event1 },
		"no lines":        func(e *OrderConfirmed) { e.Lines = nil },
	} {
		e := confirmed(event1)
		change(&e)
		m := newMemory()
		if _, err := service(m).CreateShipment(context.Background(), e); !errors.Is(err, ErrInvalid) || len(m.inbox) != 0 {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCreateShipment_TransientFailuresAreRetried(t *testing.T) {
	down := errors.New("down")
	m := newMemory()
	if _, err := New(m, stubCarrier{err: down}, time.Now).CreateShipment(context.Background(), confirmed(event1)); !errors.Is(err, down) || errors.Is(err, ErrInvalid) {
		t.Fatalf("carrier down: %v", err)
	}
	m.failWrite = down
	if _, err := service(m).CreateShipment(context.Background(), confirmed(event1)); !errors.Is(err, down) || len(m.inbox)+len(m.shipments) != 0 {
		t.Fatalf("outbox down: err = %v, state kept", err)
	}
	m.failWrite = nil
	if got, err := service(m).CreateShipment(context.Background(), confirmed(event1)); err != nil || got != Processed {
		t.Fatalf("retry: %s, %v", got, err)
	}
}

func TestTrack(t *testing.T) {
	m := newMemory()
	s := service(m)
	if _, err := s.CreateShipment(context.Background(), confirmed(event1)); err != nil {
		t.Fatal(err)
	}
	number := m.events[0].Payload["trackingNumber"].(string)
	update := func(n int, status domain.Status) CarrierUpdate {
		return CarrierUpdate{EventID: DerivedID(string(rune('a' + n))), TrackingNumber: number, Status: status, OccurredAt: now}
	}
	for i, step := range []struct {
		u    CarrierUpdate
		want Outcome
	}{
		{update(1, domain.Dispatched), Processed},
		{update(1, domain.Dispatched), Duplicate}, // same webhook again
		{update(2, domain.Dispatched), Duplicate}, // same news, new id
		{update(3, domain.Delivered), Processed},
		{update(4, domain.Dispatched), Duplicate}, // late
	} {
		if got, err := s.Track(context.Background(), step.u); err != nil || got != step.want {
			t.Fatalf("step %d: %s, %v", i, got, err)
		}
	}
	if want := []string{"ShipmentCreated", "ShipmentDispatched", "ShipmentDelivered"}; !slices.Equal(m.types(), want) {
		t.Fatalf("events = %v", m.types())
	}

	unknown := update(5, domain.Delivered)
	unknown.TrackingNumber = "nope"
	if _, err := s.Track(context.Background(), unknown); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown number: %v", err)
	}
	future := update(6, domain.Delivered)
	future.OccurredAt = now.Add(time.Hour)
	nul, long := update(8, domain.Delivered), update(9, domain.Delivered)
	nul.TrackingNumber, long.TrackingNumber = "FC\x00X", strings.Repeat("T", maxTrackingNumber+1)
	for name, bad := range map[string]CarrierUpdate{"nul in tracking number": nul, "tracking number too long": long, "future": future, "status": update(7, domain.Created), "id": {EventID: "x"}} {
		if _, err := s.Track(context.Background(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func cancellation(eventID string) OrderCancellationRequested {
	return OrderCancellationRequested{Meta: Meta{EventID: eventID, EventType: "OrderCancellationRequested", AggregateID: orderID, CorrelationID: "corr", SchemaVersion: 1}, OrderID: orderID}
}

func (m *memory) status() domain.Status {
	for _, s := range m.shipments {
		return s.Status
	}
	return ""
}

func TestCancelShipment_BeforeDispatch(t *testing.T) {
	m := newMemory()
	s := service(m)
	ctx := context.Background()
	if _, err := s.CreateShipment(ctx, confirmed(event1)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CancelShipment(ctx, cancellation(event2)); err != nil || got != Processed {
		t.Fatalf("cancel: %s, %v", got, err)
	}
	if m.status() != domain.Cancelled || !slices.Equal(m.types(), []string{"ShipmentCreated", "ShipmentCancelled"}) {
		t.Fatalf("status = %s, events = %v", m.status(), m.types())
	}
	e := m.events[1]
	if e.OrderID != orderID || e.CausationID != event2 || e.Payload["shipmentId"] != DerivedID("shipment:"+orderID) || e.Payload["cancelledAt"] != now {
		t.Fatalf("event = %+v", e)
	}
}

func TestCancelShipment_RepeatedRequests(t *testing.T) {
	m := newMemory()
	s := service(m)
	ctx := context.Background()
	_, _ = s.CreateShipment(ctx, confirmed(event1))
	for i, step := range []struct {
		event string
		want  Outcome
	}{{event2, Processed}, {event2, Duplicate}, {event3, Processed}} { // same id again, then a new id
		if got, err := s.CancelShipment(ctx, cancellation(step.event)); err != nil || got != step.want {
			t.Fatalf("step %d: %s, %v", i, got, err)
		}
	}
	// the same id adds nothing; a new id repeats the answer, with the same shipment id
	if want := []string{"ShipmentCreated", "ShipmentCancelled", "ShipmentCancelled"}; !slices.Equal(m.types(), want) {
		t.Fatalf("events = %v", m.types())
	}
	if m.events[1].Payload["shipmentId"] != m.events[2].Payload["shipmentId"] || m.status() != domain.Cancelled {
		t.Fatalf("events = %+v, status = %s", m.events, m.status())
	}
}

func TestCancelShipment_TooLate(t *testing.T) {
	for _, status := range []domain.Status{domain.Dispatched, domain.Delivered} {
		t.Run(string(status), func(t *testing.T) {
			m := newMemory()
			s := service(m)
			ctx := context.Background()
			_, _ = s.CreateShipment(ctx, confirmed(event1))
			if _, err := s.Track(ctx, CarrierUpdate{EventID: event2, TrackingNumber: "T-" + DerivedID("shipment:"+orderID), Status: status, OccurredAt: now}); err != nil {
				t.Fatal(err)
			}
			before := len(m.events)
			if got, err := s.CancelShipment(ctx, cancellation(event3)); err != nil || got != TooLate {
				t.Fatalf("cancel: %s, %v", got, err)
			}
			if len(m.events) != before || m.status() != status || len(m.cancelled) != 0 {
				t.Fatalf("nothing may change, no marker either: events = %v, status = %s", m.types(), m.status())
			}
		})
	}
}

func TestCancelShipment_WithoutShipmentLeavesAMarker(t *testing.T) {
	m := newMemory()
	s := service(m)
	ctx := context.Background()
	if got, err := s.CancelShipment(ctx, cancellation(event1)); err != nil || got != Processed {
		t.Fatalf("cancel: %s, %v", got, err)
	}
	if len(m.events) != 1 || m.events[0].Type != "ShipmentCancelled" || m.events[0].Payload["shipmentId"] != nil {
		t.Fatalf("events = %+v, want ShipmentCancelled without a shipment id", m.events)
	}
	// the confirmation arrives late (or again): it ships nothing and sends nothing
	if got, err := s.CreateShipment(ctx, confirmed(event2)); err != nil || got != Cancelled {
		t.Fatalf("late OrderConfirmed: %s, %v", got, err)
	}
	if len(m.shipments) != 0 || len(m.events) != 1 {
		t.Fatalf("shipments = %d, events = %v", len(m.shipments), m.types())
	}
}

func TestCancelShipment_Refuses(t *testing.T) {
	for name, change := range map[string]func(*OrderCancellationRequested){
		"other type":      func(e *OrderCancellationRequested) { e.EventType = "OrderCancelled" },
		"other version":   func(e *OrderCancellationRequested) { e.SchemaVersion = 2 },
		"bad event id":    func(e *OrderCancellationRequested) { e.EventID = "x" },
		"bad order id":    func(e *OrderCancellationRequested) { e.OrderID, e.AggregateID = "x", "x" },
		"other aggregate": func(e *OrderCancellationRequested) { e.AggregateID = event1 },
	} {
		e := cancellation(event1)
		change(&e)
		m := newMemory()
		if _, err := service(m).CancelShipment(context.Background(), e); !errors.Is(err, ErrInvalid) || len(m.inbox) != 0 || len(m.cancelled) != 0 {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestTrack_CancelledShipmentIsLeftAlone(t *testing.T) {
	m := newMemory()
	s := service(m)
	ctx := context.Background()
	_, _ = s.CreateShipment(ctx, confirmed(event1))
	_, _ = s.CancelShipment(ctx, cancellation(event2))
	before, inbox := len(m.events), len(m.inbox)
	u := CarrierUpdate{EventID: event3, TrackingNumber: "T-" + DerivedID("shipment:"+orderID), Status: domain.Delivered, OccurredAt: now}
	if got, err := s.Track(ctx, u); err != nil || got != Cancelled {
		t.Fatalf("track: %s, %v", got, err)
	}
	if len(m.events) != before || len(m.inbox) != inbox || m.status() != domain.Cancelled {
		t.Fatalf("a carrier message must not change a cancelled shipment: events = %v, status = %s", m.types(), m.status())
	}
}

func TestCancelShipment_RepeatedAnswerKeepsTheOriginalTime(t *testing.T) {
	m := newMemory()
	clock := now
	s := New(m, stubCarrier{}, func() time.Time { return clock })
	ctx := context.Background()
	_, _ = s.CreateShipment(ctx, confirmed(event1))
	_, _ = s.CancelShipment(ctx, cancellation(event2))
	clock = now.Add(time.Hour)
	if _, err := s.CancelShipment(ctx, cancellation(event3)); err != nil {
		t.Fatal(err)
	}
	if first, again := m.events[1].Payload["cancelledAt"], m.events[2].Payload["cancelledAt"]; first != now || again != now {
		t.Fatalf("cancelledAt = %v and %v, want both %v", first, again, now)
	}
}

func TestCreateShipment_NoBookingForACancelledOrder(t *testing.T) {
	m := newMemory()
	m.cancelled[orderID] = now
	booked := 0
	got, err := New(m, stubCarrier{booked: &booked}, func() time.Time { return now }).CreateShipment(context.Background(), confirmed(event1))
	if err != nil || got != Cancelled || booked != 0 || len(m.shipments) != 0 {
		t.Fatalf("got %s, %v, booked %d, shipments %d", got, err, booked, len(m.shipments))
	}
}

func TestCreateShipment_CancellationDuringBookingWithdrawsIt(t *testing.T) {
	id := DerivedID("shipment:" + orderID)
	for name, cancelErr := range map[string]error{"withdrawn": nil, "withdrawing fails": errors.New("carrier down")} {
		t.Run(name, func(t *testing.T) {
			m := newMemory()
			var withdrawn []string
			c := stubCarrier{cancelled: &withdrawn, cancelErr: cancelErr, onBook: func() { m.cancelled[orderID] = now }}
			got, err := New(m, c, func() time.Time { return now }).CreateShipment(context.Background(), confirmed(event1))
			// the record is handled either way: a failing withdrawal is only logged
			if err != nil || got != Cancelled || len(m.shipments) != 0 || len(m.events) != 0 || !slices.Equal(withdrawn, []string{id}) {
				t.Fatalf("got %s, %v, shipments %d, events %v, withdrawn %v", got, err, len(m.shipments), m.types(), withdrawn)
			}
			if len(m.inbox) == 0 {
				t.Fatal("the event must be recorded in the inbox")
			}
		})
	}
}

func TestUnknownShipmentStatusIsAnError(t *testing.T) {
	m := newMemory()
	s := service(m)
	ctx := context.Background()
	_, _ = s.CreateShipment(ctx, confirmed(event1))
	tracking := "T-" + DerivedID("shipment:"+orderID)
	sh := m.shipments[tracking]
	sh.Status = "LOST"
	m.shipments[tracking] = sh

	if _, err := s.CancelShipment(ctx, cancellation(event2)); !errors.Is(err, ErrInternal) || len(m.cancelled) != 0 {
		t.Errorf("cancel: err = %v", err)
	}
	if _, err := s.Track(ctx, CarrierUpdate{EventID: event3, TrackingNumber: tracking, Status: domain.Dispatched, OccurredAt: now}); !errors.Is(err, ErrInternal) {
		t.Errorf("track: err = %v", err)
	}
}
