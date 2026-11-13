package domain

import (
	"errors"
	"testing"
)

func TestParseLines(t *testing.T) {
	ok, err := ParseLines([]Line{{"SHOE-43", 1}, {"SHOE-42", 2}})
	if err != nil || len(ok) != 2 || ok[0].SKU != "SHOE-42" {
		t.Fatalf("ParseLines() = %v, %v; want sorted lines", ok, err)
	}
	many := make([]Line, MaxLines+1)
	for i := range many {
		many[i] = Line{SKU: SKU("SKU-" + string(rune('A'+i%26)) + string(rune('A'+i/26))), Quantity: 1}
	}
	bad := map[string][]Line{
		"empty":     nil,
		"too many":  many,
		"duplicate": {{"SHOE-42", 1}, {"SHOE-42", 1}},
		"zero":      {{"SHOE-42", 0}},
		"too much":  {{"SHOE-42", MaxQuantity + 1}},
		"bad sku":   {{"bad sku", 1}},
	}
	for name, lines := range bad {
		if _, err := ParseLines(lines); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestCheckAvailability(t *testing.T) {
	stock := map[SKU]StockItem{
		"SHOE-42": {SKU: "SHOE-42", OnHand: 5, Reserved: 3},
		"SHOE-43": {SKU: "SHOE-43", OnHand: 1},
	}
	if reason, short := CheckAvailability(stock, []Line{{"SHOE-42", 2}, {"SHOE-43", 1}}); reason != "" || short != nil {
		t.Fatalf("exact fit rejected: %s %v", reason, short)
	}
	reason, short := CheckAvailability(stock, []Line{{"SHOE-42", 3}, {"SHOE-43", 1}})
	if reason != ShortageInsufficient || len(short) != 1 || short[0].Available != 2 || short[0].Requested != 3 {
		t.Fatalf("insufficient: %s %+v", reason, short)
	}
	reason, short = CheckAvailability(stock, []Line{{"SHOE-42", 9}, {"NOPE-1", 1}})
	if reason != ShortageUnknownSKU || len(short) != 2 {
		t.Fatalf("unknown sku must win: %s %+v", reason, short)
	}
}

func TestSetOnHand(t *testing.T) {
	item := StockItem{SKU: "SHOE-42", OnHand: 5, Reserved: 3}
	if _, err := item.SetOnHand(2); !errors.Is(err, ErrBelowReserved) {
		t.Fatalf("below reserved: err = %v", err)
	}
	if _, err := item.SetOnHand(-1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("negative: err = %v", err)
	}
	if got, err := item.SetOnHand(3); err != nil || got.OnHand != 3 || got.Available() != 0 {
		t.Fatalf("SetOnHand(3) = %+v, %v", got, err)
	}
}
