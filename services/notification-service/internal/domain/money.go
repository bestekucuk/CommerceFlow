package domain

import (
	"strconv"
	"strings"
)

// Money is an amount in the currency's minor unit.
type Money struct {
	AmountMinor int64  `json:"amountMinor"`
	Currency    string `json:"currency"`
}

// fractionDigits lists the ISO 4217 currencies that do not have two decimals.
var fractionDigits = map[string]int{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0,
	"RWF": 0, "UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// String formats the amount like "2,598.00 TRY", with integer arithmetic only.
func (m Money) String() string {
	digits, ok := fractionDigits[m.Currency]
	if !ok {
		digits = 2
	}
	sign, abs := "", uint64(m.AmountMinor)
	if m.AmountMinor < 0 {
		sign, abs = "-", -abs // also right for the smallest int64
	}
	s := strconv.FormatUint(abs, 10)
	if pad := digits + 1 - len(s); pad > 0 {
		s = strings.Repeat("0", pad) + s
	}
	whole, fraction := s[:len(s)-digits], s[len(s)-digits:]
	var b strings.Builder
	b.WriteString(sign)
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if digits > 0 {
		b.WriteString("." + fraction)
	}
	b.WriteString(" " + m.Currency)
	return b.String()
}
