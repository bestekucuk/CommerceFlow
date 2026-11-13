package domain

import (
	"fmt"
	"sort"
	"time"
)

// MaxLines and MaxQuantity bound one reservation (same limits as a price quote).
const (
	MaxLines    = 50
	MaxQuantity = 99
)

// ReservationStatus is the lifecycle of a reservation.
type ReservationStatus string

const (
	ReservationActive    ReservationStatus = "ACTIVE"    // stock held for the order
	ReservationReleased  ReservationStatus = "RELEASED"  // given back (compensation)
	ReservationCommitted ReservationStatus = "COMMITTED" // order confirmed; stock left the warehouse count
)

// Line is a quantity of one SKU.
type Line struct {
	SKU      SKU
	Quantity int
}

// ParseLines validates request lines: 1..MaxLines lines, each SKU once, quantity 1..MaxQuantity.
// Lines are returned sorted by SKU so locks are always taken in the same order.
func ParseLines(raw []Line) ([]Line, error) {
	if len(raw) == 0 || len(raw) > MaxLines {
		return nil, fmt.Errorf("%w: a reservation needs 1..%d lines", ErrInvalid, MaxLines)
	}
	seen := make(map[SKU]bool, len(raw))
	out := make([]Line, 0, len(raw))
	for _, l := range raw {
		sku, err := ParseSKU(string(l.SKU))
		if err != nil {
			return nil, err
		}
		if seen[sku] {
			return nil, fmt.Errorf("%w: SKU %s appears twice", ErrInvalid, sku)
		}
		seen[sku] = true
		if l.Quantity < 1 || l.Quantity > MaxQuantity {
			return nil, fmt.Errorf("%w: quantity for %s must be 1..%d", ErrInvalid, sku, MaxQuantity)
		}
		out = append(out, Line{SKU: sku, Quantity: l.Quantity})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SKU < out[j].SKU })
	return out, nil
}

// Reservation holds stock for one order.
type Reservation struct {
	ID        string
	OrderID   string
	Status    ReservationStatus
	Lines     []Line
	ExpiresAt time.Time
}

// ShortageReason explains why stock could not be reserved.
type ShortageReason string

const (
	ShortageInsufficient ShortageReason = "INSUFFICIENT_STOCK"
	ShortageUnknownSKU   ShortageReason = "UNKNOWN_SKU"
)

// Shortage is one line that cannot be reserved.
type Shortage struct {
	SKU       SKU
	Requested int
	Available int
}

// CheckAvailability decides all-or-nothing whether lines fit the given stock. Unknown SKUs
// take precedence as the reason because no restock can fix them.
func CheckAvailability(stock map[SKU]StockItem, lines []Line) (ShortageReason, []Shortage) {
	var reason ShortageReason
	var short []Shortage
	for _, l := range lines {
		item, ok := stock[l.SKU]
		switch {
		case !ok:
			reason = ShortageUnknownSKU
			short = append(short, Shortage{SKU: l.SKU, Requested: l.Quantity})
		case item.Available() < l.Quantity:
			if reason == "" {
				reason = ShortageInsufficient
			}
			short = append(short, Shortage{SKU: l.SKU, Requested: l.Quantity, Available: item.Available()})
		}
	}
	return reason, short
}

// SetOnHand changes the counted stock. It may never drop below what is reserved.
func (s StockItem) SetOnHand(onHand int) (StockItem, error) {
	if onHand < 0 {
		return s, fmt.Errorf("%w: on-hand must not be negative", ErrInvalid)
	}
	if onHand < s.Reserved {
		return s, fmt.Errorf("%w: on-hand %d is below the reserved %d", ErrBelowReserved, onHand, s.Reserved)
	}
	s.OnHand = onHand
	return s, nil
}

// ErrBelowReserved rejects an on-hand count that would break existing reservations.
var ErrBelowReserved = fmt.Errorf("stock below reserved")
