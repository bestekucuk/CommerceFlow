package domain

import "time"

// Type says which fact of an order a mail reports.
type Type string

const (
	OrderConfirmed     Type = "ORDER_CONFIRMED"
	OrderRejected      Type = "ORDER_REJECTED"
	OrderCancelled     Type = "ORDER_CANCELLED"
	PaymentRefunded    Type = "PAYMENT_REFUNDED"
	ShipmentDispatched Type = "SHIPMENT_DISPATCHED"
	ShipmentDelivered  Type = "SHIPMENT_DELIVERED"
)

// Status is the state of a notification. Only PENDING changes; there is no SENDING state,
// a claim is a lease on a PENDING row.
type Status string

const (
	Pending Status = "PENDING"
	Sent    Status = "SENT"
	Failed  Status = "FAILED"
	Expired Status = "EXPIRED"
	// NoRecipient: the order has no customer account (guest checkout), so there is nobody
	// this service can write to.
	NoRecipient Status = "NO_RECIPIENT"
)

// MaxAge is how long after its event a mail may still be sent.
const MaxAge = 72 * time.Hour

// Data are the values of a mail's template. It never holds an address.
type Data struct {
	Lines          []Line `json:"lines,omitempty"`
	OmittedLines   int    `json:"omittedLines,omitempty"`
	Total          *Money `json:"total,omitempty"`
	Amount         *Money `json:"amount,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Carrier        string `json:"carrier,omitempty"`
	TrackingNumber string `json:"trackingNumber,omitempty"`
}

// Line is one item of an order.
type Line struct {
	SKU       string `json:"sku"`
	Quantity  int    `json:"quantity"`
	UnitPrice Money  `json:"unitPrice"`
}

// MaxLines bounds the items listed in one mail.
const MaxLines = 100

// Sanitized returns the data with every text cleaned for a mail body and the list bounded.
func (d Data) Sanitized() Data {
	if n := len(d.Lines); n > MaxLines {
		d.OmittedLines, d.Lines = n-MaxLines, d.Lines[:MaxLines]
	}
	lines := make([]Line, len(d.Lines))
	for i, l := range d.Lines {
		l.SKU = Clean(l.SKU, 64)
		l.UnitPrice.Currency = Clean(l.UnitPrice.Currency, 3)
		lines[i] = l
	}
	d.Lines = lines
	for _, m := range []**Money{&d.Total, &d.Amount} {
		if *m != nil {
			c := **m
			c.Currency = Clean(c.Currency, 3)
			*m = &c
		}
	}
	d.Reason = Clean(d.Reason, 32)
	d.Carrier = Clean(d.Carrier, 64)
	d.TrackingNumber = Clean(d.TrackingNumber, 100)
	return d
}

// MaxClockSkew is how far in the future an event's time may be.
const MaxClockSkew = 5 * time.Minute

// Age says whether an event may still be written about.
type Age int

const (
	Fresh Age = iota
	// BeforeActivation: history from before this service went live.
	BeforeActivation
	// ExpiredOnArrival: after activation, but already MaxAge old when consumed.
	ExpiredOnArrival
)

// AgeOf classifies an event.
func AgeOf(occurredAt, activatedAt, now time.Time) Age {
	switch {
	case occurredAt.Before(activatedAt):
		return BeforeActivation
	case now.Sub(occurredAt) >= MaxAge:
		return ExpiredOnArrival
	}
	return Fresh
}
