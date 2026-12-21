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
)

var now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

// memory is a Store whose transaction keeps its writes only when fn succeeds.
type memory struct {
	inbox     map[string]bool
	shipments map[string]domain.Shipment // by tracking number
	events    []OutgoingEvent
	failWrite error
}

func newMemory() *memory {
	return &memory{inbox: map[string]bool{}, shipments: map[string]domain.Shipment{}}
}

func (m *memory) InTx(_ context.Context, fn func(Tx) error) error {
	c := newMemory()
	c.failWrite = m.failWrite
	for k := range m.inbox {
		c.inbox[k] = true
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

type stubCarrier struct{ err error }

func (c stubCarrier) Book(_ context.Context, id string) (domain.Booking, error) {
	return domain.Booking{Carrier: "Stub", TrackingNumber: "T-" + id}, c.err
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
