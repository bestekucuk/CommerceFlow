package kafka

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
)

const (
	orderID    = "0190d1c4-6b8c-7c3e-9f5e-000000000001"
	eventID    = "0190d1c4-6b8c-7c3e-9f5e-000000000011"
	customerID = "0190d1c4-6b8c-7c3e-9f5e-000000000021"
)

// recorder is a Store that records what a route did.
type recorder struct {
	contact, orderCustomer string
	added                  string
	notifications          []application.NewNotification
}

func (r *recorder) AddOrderCustomer(_ context.Context, o, c string) error {
	r.added = o + " " + c
	return nil
}

func (r *recorder) InTx(_ context.Context, fn func(application.Tx) error) error { return fn(r) }
func (r *recorder) RecordInbox(context.Context, string, string) (bool, error)   { return true, nil }
func (r *recorder) ActivatedAt(context.Context) (time.Time, error)              { return time.Time{}, nil }
func (r *recorder) UpsertContact(_ context.Context, c, e string, _ time.Time) error {
	r.contact = c + " " + e
	return nil
}

func (r *recorder) SetOrderCustomer(_ context.Context, o string, c *string) error {
	r.orderCustomer = o + " guest"
	if c != nil {
		r.orderCustomer = o + " " + *c
	}
	return nil
}

func (r *recorder) AddNotification(_ context.Context, n application.NewNotification) error {
	r.notifications = append(r.notifications, n)
	return nil
}

func message(t *testing.T, reg *testsupport.Registry, e testsupport.Event) Message {
	t.Helper()
	v, err := reg.Encode(e)
	if err != nil {
		t.Fatal(err)
	}
	return Message{Key: e.Key, Value: v, Headers: map[string]string{"id": e.ID, "eventType": e.Type}}
}

func registry(t *testing.T) *testsupport.Registry {
	t.Helper()
	reg, err := testsupport.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// source is the event type on the topic of its contract folder.
func source(eventType string) Source {
	t := DefaultTopics()
	folder, _, _ := strings.Cut(testsupport.Events[eventType], "/")
	topic := map[string]string{"customer": t.Customer, "order": t.Order, "payment": t.Payment, "shipment": t.Shipment}[folder]
	return Source{Topic: topic, EventType: eventType}
}

func handle(t *testing.T, reg *testsupport.Registry, m Message) (*recorder, application.Outcome, error) {
	t.Helper()
	r := &recorder{}
	routes := NotificationRoutes(DefaultTopics(), NewDecoder(reg), application.NewIngest(r, time.Now))
	out, _, err := routes[source(m.Headers["eventType"])](context.Background(), m)
	return r, out, err
}

// Which event leads to which mail, decoded from the real contracts.
func TestEventToMail(t *testing.T) {
	reg := registry(t)
	mails := map[string]domain.Type{
		"OrderConfirmed":     domain.OrderConfirmed,
		"OrderRejected":      domain.OrderRejected,
		"OrderCancelled":     domain.OrderCancelled,
		"PaymentRefunded":    domain.PaymentRefunded,
		"ShipmentDispatched": domain.ShipmentDispatched,
		"ShipmentDelivered":  domain.ShipmentDelivered,
	}
	for name, want := range mails {
		t.Run(name, func(t *testing.T) {
			r, out, err := handle(t, reg, message(t, reg, testsupport.OrderEvent(name, eventID, orderID, customerID)))
			if err != nil || out != application.Processed || len(r.notifications) != 1 {
				t.Fatal(out, err, r.notifications)
			}
			n := r.notifications[0]
			if n.Type != want || n.OrderID != orderID || n.EventID != eventID || time.Until(n.ExpiresAt) > domain.MaxAge {
				t.Fatalf("%+v", n)
			}
			switch want {
			case domain.OrderConfirmed:
				if len(n.Data.Lines) != 1 || n.Data.Lines[0].Quantity != 2 || n.Data.Lines[0].UnitPrice.String() != "1,299.00 TRY" || n.Data.Total.String() != "2,598.00 TRY" {
					t.Fatalf("%+v", n.Data)
				}
			case domain.OrderRejected:
				if n.Data.Reason != "OUT_OF_STOCK" {
					t.Fatalf("%+v", n.Data)
				}
			case domain.PaymentRefunded:
				if n.Data.Amount == nil || n.Data.Amount.AmountMinor != 259_800 {
					t.Fatalf("%+v", n.Data)
				}
			case domain.ShipmentDispatched:
				if n.Data.Carrier != "Fake Carrier" || n.Data.TrackingNumber != "FC123" {
					t.Fatalf("%+v", n.Data)
				}
			}
		})
	}
	routes := NotificationRoutes(DefaultTopics(), NewDecoder(reg), nil)
	for skipped := range testsupport.Events {
		if _, ok := routes[source(skipped)]; ok == (skipped == "PaymentFailed") {
			t.Errorf("%s: routed = %v", skipped, ok)
		}
	}
	// a type is handled only on its own topic
	for key := range routes {
		for _, topic := range DefaultTopics().List() {
			if _, ok := routes[Source{topic, key.EventType}]; ok != (topic == key.Topic) {
				t.Errorf("%s on %s: routed = %v", key.EventType, topic, ok)
			}
		}
	}
	for _, internal := range []string{"PaymentAuthorized", "PaymentVoided", "OrderCancellationRequested", "ShipmentCreated", "ShipmentCancelled"} {
		for _, topic := range DefaultTopics().List() {
			if _, ok := routes[Source{topic, internal}]; ok {
				t.Errorf("%s must send nothing", internal)
			}
		}
	}
}

// OrderConfirmed names the buyer too, in case OrderCreated is missing; a guest is not
// recorded from it.
func TestOrderConfirmedRecordsTheCustomer(t *testing.T) {
	reg := registry(t)
	for customer, want := range map[string]string{customerID: orderID + " " + customerID, "": ""} {
		r, _, err := handle(t, reg, message(t, reg, testsupport.OrderEvent("OrderConfirmed", eventID, orderID, customer)))
		if err != nil || r.added != want || r.orderCustomer != "" || len(r.notifications) != 1 {
			t.Fatal(customer, err, r)
		}
	}
}

func TestOldAndFutureEvents(t *testing.T) {
	reg := registry(t)
	e := testsupport.OrderEvent("ShipmentDelivered", eventID, orderID, "")
	e.OccurredAt = time.Now().Add(-domain.MaxAge)
	if r, out, err := handle(t, reg, message(t, reg, e)); err != nil || out != application.ExpiredOnArrival || r.notifications != nil {
		t.Fatal(out, err)
	}
	e.OccurredAt = time.Now().Add(domain.MaxClockSkew + time.Minute)
	if _, _, err := handle(t, reg, message(t, reg, e)); !isPermanent(err) {
		t.Fatal(err)
	}
}

func TestProjectionEvents(t *testing.T) {
	reg := registry(t)
	for _, name := range []string{"CustomerRegistered", "CustomerContactChanged"} {
		r, _, err := handle(t, reg, message(t, reg, testsupport.ContactEvent(name, eventID, customerID, "ada@example.com")))
		if err != nil || r.contact != customerID+" ada@example.com" || r.notifications != nil {
			t.Fatal(name, err, r)
		}
	}
	for customer, want := range map[string]string{customerID: orderID + " " + customerID, "": orderID + " guest"} {
		r, _, err := handle(t, reg, message(t, reg, testsupport.OrderEvent("OrderCreated", eventID, orderID, customer)))
		if err != nil || r.orderCustomer != want || r.notifications != nil {
			t.Fatal(err, r)
		}
	}
}

// A newer producer may add an enum symbol; the mail is still created.
func TestUnknownEnumValue(t *testing.T) {
	reg := registry(t)
	schema, err := testsupport.Contract("OrderRejected")
	if err != nil {
		t.Fatal(err)
	}
	reg.Register("OrderRejected", strings.Replace(schema, `"OUT_OF_STOCK"`, `"OUT_OF_STOCK", "SOMETHING_NEW"`, 1))
	e := testsupport.OrderEvent("OrderRejected", eventID, orderID, "")
	e.Payload["reason"] = "SOMETHING_NEW"
	r, _, err := handle(t, reg, message(t, reg, e))
	if err != nil || len(r.notifications) != 1 || r.notifications[0].Data.Reason != "SOMETHING_NEW" {
		t.Fatal(err, r.notifications)
	}
}

func TestBadRecordsArePermanent(t *testing.T) {
	reg := registry(t)
	good := func() Message {
		return message(t, reg, testsupport.ContactEvent("CustomerRegistered", eventID, customerID, "ada@example.com"))
	}
	tests := map[string]func(*Message){
		"not avro":            func(m *Message) { m.Value = []byte("ada@example.com") },
		"unknown schema":      func(m *Message) { m.Value = append([]byte{0, 0, 0, 3, 231}, m.Value[5:]...) },
		"truncated":           func(m *Message) { m.Value = m.Value[:len(m.Value)-4] },
		"other id header":     func(m *Message) { m.Headers["id"] = orderID },
		"other key":           func(m *Message) { m.Key = "ada@example.com" },
		"other type in value": func(m *Message) { m.Headers["eventType"] = "CustomerContactChanged" },
	}
	for name, break_ := range tests {
		t.Run(name, func(t *testing.T) {
			m := good()
			break_(&m)
			_, _, err := handle(t, reg, m)
			if !isPermanent(err) {
				t.Fatalf("err = %v, want permanent", err)
			}
			if strings.Contains(err.Error(), "ada@") {
				t.Fatalf("the error quotes the data: %v", err)
			}
		})
	}
}

func TestDLTTopicAndBounds(t *testing.T) {
	if got := DLTTopic("cf.order.events.v1"); got != "cf.order.events.v1.notification-service.dlt" {
		t.Fatal(got)
	}
	if got := boundBytes(strings.Repeat("é", 600), maxDLTErrorLen); len(got) > maxDLTErrorLen || !strings.HasSuffix(got, "é") {
		t.Fatal(len(got))
	}
	if isPermanent(errors.New("database away")) {
		t.Fatal("an unknown error is retried")
	}
}
