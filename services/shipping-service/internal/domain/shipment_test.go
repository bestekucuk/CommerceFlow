package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var booking = Booking{Carrier: "C", TrackingNumber: "T"}

func TestNewShipment(t *testing.T) {
	s, err := NewShipment("s", "o", "c", booking, []Line{{"A", 1}, {"B", 2}, {"A", 3}})
	if err != nil || s.Status != Created || !slices.Equal(s.Lines, []Line{{"A", 4}, {"B", 2}}) {
		t.Fatalf("shipment = %+v, err = %v", s, err)
	}
	for name, lines := range map[string][]Line{"no lines": nil, "no sku": {{"", 1}}, "no quantity": {{"A", 0}}} {
		if _, err := NewShipment("s", "o", "c", booking, lines); !errors.Is(err, ErrInvalidShipment) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := NewShipment("s", "o", "c", Booking{}, []Line{{"A", 1}}); !errors.Is(err, ErrInvalidShipment) {
		t.Errorf("without booking: err = %v", err)
	}
}

func TestNewShipmentLimits(t *testing.T) {
	many := make([]Line, MaxLines+1)
	for i := range many {
		many[i] = Line{SKU: fmt.Sprintf("SKU-%d", i), Quantity: 1}
	}
	tests := []struct {
		name  string
		lines []Line
		corr  string
		ok    bool
	}{
		{"50 lines of 99 (the contract maximum)", fiftyLines(), "c", true},
		{"exactly the line limit", many[:MaxLines], "c", true},
		{"one line too many", many, "c", false},
		{"quantity at the limit", []Line{{"A", MaxQuantityPerSKU}}, "c", true},
		{"quantity above the limit", []Line{{"A", MaxQuantityPerSKU + 1}}, "c", false},
		{"huge quantity (int4 overflow)", []Line{{"A", 1 << 40}}, "c", false},
		{"summed quantity above the limit", []Line{{"A", MaxQuantityPerSKU}, {"A", 1}}, "c", false},
		{"sku at the limit", []Line{{strings.Repeat("A", MaxSKULength), 1}}, "c", true},
		{"sku too long", []Line{{strings.Repeat("A", MaxSKULength+1), 1}}, "c", false},
		{"correlation id at the limit", []Line{{"A", 1}}, strings.Repeat("c", MaxCorrelationLen), true},
		{"correlation id too long", []Line{{"A", 1}}, strings.Repeat("c", MaxCorrelationLen+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewShipment("s", "o", tt.corr, booking, tt.lines)
			if tt.ok && err != nil || !tt.ok && !errors.Is(err, ErrInvalidShipment) {
				t.Fatalf("err = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func fiftyLines() []Line {
	lines := make([]Line, 50)
	for i := range lines {
		lines[i] = Line{SKU: fmt.Sprintf("SKU-%d", i), Quantity: 99}
	}
	return lines
}

func TestAdvance(t *testing.T) {
	tests := []struct {
		name     string
		from, to Status
		passed   []Status
		end      Status
	}{
		{"dispatch", Created, Dispatched, []Status{Dispatched}, Dispatched},
		{"deliver", Dispatched, Delivered, []Status{Delivered}, Delivered},
		{"delivery overtakes dispatch", Created, Delivered, []Status{Dispatched, Delivered}, Delivered},
		{"late dispatch", Delivered, Dispatched, nil, Delivered},
		{"twice", Delivered, Delivered, nil, Delivered},
		{"unknown", Created, "LOST", nil, Created},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Shipment{Status: tt.from}
			if got := s.Advance(tt.to); !slices.Equal(got, tt.passed) || s.Status != tt.end {
				t.Fatalf("passed %v, status %s", got, s.Status)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	tests := []struct {
		from   Status
		want   bool
		wantTo Status
	}{
		{Created, true, Cancelled},
		{Dispatched, false, Dispatched},
		{Delivered, false, Delivered},
		{Cancelled, false, Cancelled},
	}
	for _, tt := range tests {
		t.Run(string(tt.from), func(t *testing.T) {
			s := Shipment{Status: tt.from}
			if got := s.Cancel(); got != tt.want || s.Status != tt.wantTo {
				t.Fatalf("Cancel() = %v, status %s; want %v, %s", got, s.Status, tt.want, tt.wantTo)
			}
		})
	}
}

func TestACancelledShipmentNeverAdvances(t *testing.T) {
	for _, target := range []Status{Created, Dispatched, Delivered, Cancelled} {
		s := Shipment{Status: Cancelled}
		if passed := s.Advance(target); passed != nil || s.Status != Cancelled {
			t.Errorf("Advance(%s) = %v, status %s", target, passed, s.Status)
		}
	}
}
