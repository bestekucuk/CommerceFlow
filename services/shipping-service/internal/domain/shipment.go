// Package domain holds the shipment and its rules. Standard library only.
package domain

import (
	"errors"
	"fmt"
)

// ErrInvalidShipment marks data no shipment can be built from.
var ErrInvalidShipment = errors.New("invalid shipment")

// Limits of a shipment. They sit well above what the contracts allow (an order has at most
// 50 lines of quantity 99), and well below what a database column or int4 can hold, so a
// message beyond them is refused here and goes to the dead-letter topic instead of failing
// in the database on every retry.
const (
	MaxLines          = 100    // lines in one event
	MaxQuantityPerSKU = 10_000 // summed over the lines of one SKU
	MaxSKULength      = 100    // bytes
	MaxCorrelationLen = 200    // bytes
)

// Status of a shipment. It only moves forward.
type Status string

const (
	Created    Status = "CREATED"
	Dispatched Status = "DISPATCHED"
	Delivered  Status = "DELIVERED"
	// Cancelled is final and not part of the forward order below: Advance can never leave it,
	// and a carrier message can never revive it. Only Cancel enters it, and only from Created.
	Cancelled Status = "CANCELLED"
)

var order = []Status{Created, Dispatched, Delivered}

func (s Status) rank() int {
	for i, o := range order {
		if o == s {
			return i
		}
	}
	return -1
}

// Line is one SKU to pack.
type Line struct {
	SKU      string
	Quantity int
}

// Booking is the carrier's answer to a new parcel.
type Booking struct {
	Carrier        string
	TrackingNumber string
}

// Shipment is the parcel of one order.
type Shipment struct {
	ID            string
	OrderID       string
	Booking       Booking
	Status        Status
	CorrelationID string
	Lines         []Line
}

// NewShipment returns a shipment in status CREATED; lines of the same SKU are added up.
func NewShipment(id, orderID, correlationID string, b Booking, lines []Line) (Shipment, error) {
	if id == "" || orderID == "" || b.Carrier == "" || b.TrackingNumber == "" {
		return Shipment{}, fmt.Errorf("%w: id, order, carrier and tracking number are required", ErrInvalidShipment)
	}
	if len(lines) == 0 {
		return Shipment{}, fmt.Errorf("%w: nothing to ship", ErrInvalidShipment)
	}
	if len(lines) > MaxLines || len(correlationID) > MaxCorrelationLen {
		return Shipment{}, fmt.Errorf("%w: more than %d lines or a correlation id longer than %d", ErrInvalidShipment, MaxLines, MaxCorrelationLen)
	}
	at := map[string]int{}
	var packed []Line
	for _, l := range lines {
		if l.SKU == "" || len(l.SKU) > MaxSKULength || l.Quantity < 1 || l.Quantity > MaxQuantityPerSKU {
			return Shipment{}, fmt.Errorf("%w: line of %d x quantity %d", ErrInvalidShipment, len(l.SKU), l.Quantity)
		}
		if i, ok := at[l.SKU]; ok {
			if packed[i].Quantity+l.Quantity > MaxQuantityPerSKU {
				return Shipment{}, fmt.Errorf("%w: quantity of one SKU above %d", ErrInvalidShipment, MaxQuantityPerSKU)
			}
			packed[i].Quantity += l.Quantity
			continue
		}
		at[l.SKU] = len(packed)
		packed = append(packed, l)
	}
	return Shipment{ID: id, OrderID: orderID, Booking: b, Status: Created, CorrelationID: correlationID, Lines: packed}, nil
}

// Advance moves the shipment to target and returns every status it passed, in order.
// Carrier messages may come late, twice or out of order: a status already reached returns
// nothing, and a delivery without a seen dispatch passes both.
func (s *Shipment) Advance(target Status) []Status {
	from, to := s.Status.rank(), target.rank()
	if from < 0 || to <= from {
		return nil
	}
	s.Status = target
	return append([]Status(nil), order[from+1:to+1]...)
}

// Cancel stops a shipment that has not left. It returns false, and changes nothing, once the
// shipment is dispatched or delivered, and also when it is already cancelled.
func (s *Shipment) Cancel() bool {
	if s.Status != Created {
		return false
	}
	s.Status = Cancelled
	return true
}
