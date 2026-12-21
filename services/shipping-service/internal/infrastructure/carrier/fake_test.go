package carrier

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

type world struct {
	failFor string // shipment tracking number whose update fails
	before  time.Time
	open    []domain.Shipment
	updates []application.CarrierUpdate
}

func (w *world) OpenShipments(_ context.Context, before time.Time, _ int) ([]domain.Shipment, error) {
	w.before = before
	return w.open, nil
}

func (w *world) Track(_ context.Context, u application.CarrierUpdate) (application.Outcome, error) {
	w.updates = append(w.updates, u)
	if u.TrackingNumber == w.failFor {
		return "", errors.New("boom")
	}
	return application.Processed, nil
}

func TestFake(t *testing.T) {
	a, _ := Fake{}.Book(context.Background(), "0190d1c4-6b8c-7c3e-9f5e-000000000001")
	b, _ := Fake{}.Book(context.Background(), "0190d1c4-6b8c-7c3e-9f5e-000000000001")
	if a != b || a.TrackingNumber == "" {
		t.Fatalf("bookings differ: %+v %+v", a, b)
	}

	w := &world{open: []domain.Shipment{{ID: "1", Status: domain.Created, Booking: a}, {ID: "2", Status: domain.Dispatched, Booking: a}}}
	now := time.Now()
	for range 2 {
		if err := advance(context.Background(), now, time.Minute, w, w); err != nil {
			t.Fatal(err)
		}
	}
	if !w.before.Equal(now.Add(-time.Minute)) {
		t.Errorf("before = %s", w.before)
	}
	if w.updates[0].Status != domain.Dispatched || w.updates[1].Status != domain.Delivered {
		t.Errorf("updates = %+v", w.updates)
	}
	if w.updates[0].EventID != w.updates[2].EventID || w.updates[0].EventID == w.updates[1].EventID {
		t.Error("event ids must be stable per shipment and status")
	}
}

func TestAdvanceGoesOnAfterAFailure(t *testing.T) {
	w := &world{failFor: "T1", open: []domain.Shipment{
		{ID: "1", Status: domain.Created, Booking: domain.Booking{TrackingNumber: "T1"}},
		{ID: "2", Status: domain.Created, Booking: domain.Booking{TrackingNumber: "T2"}},
	}}
	err := advance(context.Background(), time.Now(), time.Minute, w, w)
	if err == nil {
		t.Fatal("the failure must be reported")
	}
	if len(w.updates) != 2 {
		t.Fatalf("updates = %d, want both shipments tried", len(w.updates))
	}
}

func TestSimulateIsOffWithoutAStep(t *testing.T) {
	w := &world{}
	done := make(chan struct{})
	go func() { Fake{}.Simulate(context.Background(), 0, w, w); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Simulate with step 0 must return at once")
	}
}
