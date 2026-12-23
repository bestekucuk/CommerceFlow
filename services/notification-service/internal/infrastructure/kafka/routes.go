package kafka

import (
	"context"
	"fmt"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Message is one Kafka record as the routes see it.
type Message struct {
	Key     string
	Value   []byte
	Headers map[string]string
}

// Route decodes and handles one event type. Errors wrapping application.ErrInvalid,
// ErrInternal or ErrUndecodable are permanent (dead letter); others are retried.
type Route func(ctx context.Context, m Message) (application.Outcome, application.Meta, error)

// Source is where a record comes from: its topic and its eventType header.
type Source struct{ Topic, EventType string }

// Routes maps a source to its route; records of other sources are skipped and committed.
type Routes map[Source]Route

// checkEnvelope verifies that headers and key agree with the decoded metadata.
func checkEnvelope(m Message, meta application.Meta) error {
	switch {
	case m.Headers["id"] != "" && m.Headers["id"] != meta.EventID:
		return fmt.Errorf("%w: header id differs from metadata.eventId", application.ErrInvalid)
	case m.Headers["eventType"] != meta.EventType:
		return fmt.Errorf("%w: header eventType differs from metadata.eventType", application.ErrInvalid)
	case m.Key != meta.AggregateID:
		return fmt.Errorf("%w: key differs from aggregateId", application.ErrInvalid)
	}
	return nil
}

// route decodes payload type P, checks the envelope and hands both to handle.
func route[P any](d *Decoder, handle func(context.Context, application.Meta, P) (application.Outcome, error)) Route {
	return func(ctx context.Context, m Message) (application.Outcome, application.Meta, error) {
		var e envelope[P]
		if err := d.decode(ctx, m.Value, &e); err != nil {
			return "", application.Meta{}, err
		}
		meta := e.Metadata.meta()
		if err := checkEnvelope(m, meta); err != nil {
			return "", meta, err
		}
		out, err := handle(ctx, meta, e.Payload)
		return out, meta, err
	}
}

// NotificationRoutes wires the consumed events to the use case. Every other event type on
// these topics (PaymentFailed, ShipmentCreated and so on) has no route and is skipped.
func NotificationRoutes(t Topics, d *Decoder, in *application.Ingest) Routes {
	contact := route(d, func(ctx context.Context, m application.Meta, p contactPayload) (application.Outcome, error) {
		return in.Contact(ctx, application.Contact{Meta: m, CustomerID: p.CustomerID, Email: p.Email})
	})
	notify := func(ctx context.Context, m application.Meta, orderID string, t domain.Type, data domain.Data) (application.Outcome, error) {
		return in.Notify(ctx, application.Notice{Meta: m, OrderID: orderID, Type: t, Data: data})
	}
	// orderOnly is for mails that need nothing but the order.
	orderOnly := func(t domain.Type) Route {
		return route(d, func(ctx context.Context, m application.Meta, p orderPayload) (application.Outcome, error) {
			return notify(ctx, m, p.OrderID, t, domain.Data{})
		})
	}
	return Routes{
		{t.Customer, "CustomerRegistered"}:     contact,
		{t.Customer, "CustomerContactChanged"}: contact,
		{t.Order, "OrderCreated"}: route(d, func(ctx context.Context, m application.Meta, p orderCreatedPayload) (application.Outcome, error) {
			return in.OrderPlaced(ctx, application.OrderPlaced{Meta: m, OrderID: p.OrderID, CustomerID: p.CustomerID})
		}),
		{t.Order, "OrderConfirmed"}: route(d, func(ctx context.Context, m application.Meta, p orderConfirmedPayload) (application.Outcome, error) {
			total := domain.Money(p.Total)
			data := domain.Data{Total: &total}
			for _, l := range p.Lines {
				data.Lines = append(data.Lines, domain.Line{SKU: l.SKU, Quantity: l.Quantity, UnitPrice: domain.Money(l.UnitPrice)})
			}
			return in.Notify(ctx, application.Notice{Meta: m, OrderID: p.OrderID, Type: domain.OrderConfirmed,
				Data: data, CustomerID: p.CustomerID})
		}),
		{t.Order, "OrderRejected"}: route(d, func(ctx context.Context, m application.Meta, p orderRejectedPayload) (application.Outcome, error) {
			return notify(ctx, m, p.OrderID, domain.OrderRejected, domain.Data{Reason: p.Reason})
		}),
		{t.Order, "OrderCancelled"}: orderOnly(domain.OrderCancelled),
		{t.Payment, "PaymentRefunded"}: route(d, func(ctx context.Context, m application.Meta, p paymentRefundedPayload) (application.Outcome, error) {
			amount := domain.Money(p.Amount)
			return notify(ctx, m, p.OrderID, domain.PaymentRefunded, domain.Data{Amount: &amount})
		}),
		{t.Shipment, "ShipmentDispatched"}: route(d, func(ctx context.Context, m application.Meta, p shipmentDispatchedPayload) (application.Outcome, error) {
			return notify(ctx, m, p.OrderID, domain.ShipmentDispatched, domain.Data{Carrier: p.Carrier, TrackingNumber: p.TrackingNumber})
		}),
		{t.Shipment, "ShipmentDelivered"}: orderOnly(domain.ShipmentDelivered),
	}
}
