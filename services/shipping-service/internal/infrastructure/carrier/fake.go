// Package carrier contains the carrier adapters. Only a fake one exists: no parcel is sent.
package carrier

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/domain"
)

// Fake books every parcel at once and, through Simulate, moves it to the customer.
type Fake struct{}

// Book derives the tracking number from the shipment id, so booking again changes nothing.
func (Fake) Book(_ context.Context, shipmentID string) (domain.Booking, error) {
	return domain.Booking{Carrier: "Fake Carrier", TrackingNumber: "FC" + strings.ToUpper(strings.ReplaceAll(shipmentID, "-", ""))}, nil
}

// CancelBooking does nothing: the fake carrier keeps no bookings.
func (Fake) CancelBooking(context.Context, string) error { return nil }

// OpenShipments lists undelivered shipments whose last change is older than before.
type OpenShipments interface {
	OpenShipments(ctx context.Context, before time.Time, limit int) ([]domain.Shipment, error)
}

// Tracker receives the simulated carrier messages, as the webhook does for a real carrier.
type Tracker interface {
	Track(ctx context.Context, u application.CarrierUpdate) (application.Outcome, error)
}

// Simulate dispatches each parcel `step` after its creation and delivers it `step` later,
// until ctx ends. A step of zero or less does nothing: the simulator is off.
func (Fake) Simulate(ctx context.Context, step time.Duration, open OpenShipments, tracker Tracker) {
	if step <= 0 {
		return
	}
	ticker := time.NewTicker(max(step/4, 100*time.Millisecond))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := advance(ctx, time.Now(), step, open, tracker); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "fake carrier update failed", "err", err)
			}
		}
	}
}

func advance(ctx context.Context, now time.Time, step time.Duration, open OpenShipments, tracker Tracker) error {
	shipments, err := open.OpenShipments(ctx, now.Add(-step), 100)
	if err != nil {
		return err
	}
	// One failing shipment must not hold back the others: go on and report all failures.
	var errs []error
	for _, s := range shipments {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		next := domain.Dispatched
		if s.Status == domain.Dispatched {
			next = domain.Delivered
		}
		u := application.CarrierUpdate{EventID: application.DerivedID("fake-carrier:" + s.ID + ":" + string(next)),
			TrackingNumber: s.Booking.TrackingNumber, Status: next, OccurredAt: now}
		// A span per update: the outbox rows keep its trace, so the events can be followed.
		uctx, span := otel.Tracer("shipping-service/carrier").Start(ctx, "fake carrier "+string(next))
		if _, err := tracker.Track(uctx, u); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "update failed")
			errs = append(errs, fmt.Errorf("shipment %s: %w", s.ID, err))
		}
		span.End()
	}
	return errors.Join(errs...)
}
