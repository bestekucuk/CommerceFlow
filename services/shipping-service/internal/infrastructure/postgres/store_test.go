package postgres

import "testing"

func TestPermanentCode(t *testing.T) {
	tests := []struct {
		code string
		want bool
	}{
		{"22001", true},  // string too long
		{"22003", true},  // numeric out of range
		{"23502", true},  // not null
		{"23503", true},  // foreign key
		{"23514", true},  // check
		{"23505", false}, // unique: a rebalance overlap, the retry finds the row
		{"54000", true},  // program limit exceeded
		{"54001", true},  // statement too complex
		{"40001", false}, // serialization failure
		{"40P01", false}, // deadlock
		{"53300", false}, // too many connections
		{"57014", false}, // query cancelled
		{"08006", false}, // connection failure
		{"", false},
	}
	for _, tt := range tests {
		if got := permanentCode(tt.code); got != tt.want {
			t.Errorf("permanentCode(%q) = %v, want %v", tt.code, got, tt.want)
		}
	}
}
