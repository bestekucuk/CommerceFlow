package domain

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestMoney(t *testing.T) {
	tests := map[string]Money{
		"2,598.00 TRY":                   {259_800, "TRY"},
		"0.05 EUR":                       {5, "EUR"},
		"0.00 EUR":                       {0, "EUR"},
		"-12.34 EUR":                     {-1234, "EUR"},
		"1,234,567 JPY":                  {1_234_567, "JPY"},
		"0 JPY":                          {0, "JPY"},
		"1.234 KWD":                      {1234, "KWD"},
		"0.001 KWD":                      {1, "KWD"},
		"92,233,720,368,547,758.07 USD":  {math.MaxInt64, "USD"},
		"-92,233,720,368,547,758.08 USD": {math.MinInt64, "USD"},
	}
	for want, m := range tests {
		if got := m.String(); got != want {
			t.Errorf("%d %s = %q, want %q", m.AmountMinor, m.Currency, got, want)
		}
	}
}

func TestParseRecipient(t *testing.T) {
	for _, ok := range []string{"ada@example.com", "a.b+tag@sub.example.co.uk", "o'brien@example.com"} {
		if got, err := ParseRecipient(ok); err != nil || got != ok {
			t.Errorf("%q: %q, %v", ok, got, err)
		}
	}
	hostile := map[string]string{
		"empty":            "",
		"no at":            "ada.example.com",
		"line break":       "ada@example.com\r\nBcc: eve@example.com",
		"newline only":     "ada@example.com\n",
		"two addresses":    "ada@example.com, eve@example.com",
		"semicolon":        "ada@example.com;eve@example.com",
		"display name":     "Ada <ada@example.com>",
		"angle brackets":   "<ada@example.com>",
		"quoted local":     `"ada lovelace"@example.com`,
		"quoted plain":     `"ada"@example.com`,
		"leading space":    " ada@example.com",
		"comment":          "ada@example.com (Ada)",
		"group":            "friends: ada@example.com;",
		"nul":              "ada\x00@example.com",
		"bidi override":    "ada\u202e@example.com",
		"line separator":   "ada\u2028@example.com",
		"invalid utf-8":    "ada\xff@example.com",
		"two ats":          "a@b@example.com",
		"too long":         strings.Repeat("a", 250) + "@example.com",
		"route":            "@relay.example.com:ada@example.com",
		"percent encoding": "=?utf-8?q?ada?= <ada@example.com>",
	}
	for name, s := range hostile {
		if got, err := ParseRecipient(s); err == nil {
			t.Errorf("%s: %q accepted as %q", name, s, got)
		} else if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("%s: the error repeats the address", name)
		}
	}
}

func TestRedactAndClean(t *testing.T) {
	for _, s := range []string{
		"550 <ada@example.com>: unknown", "rcpt ada@example.com,eve@example.org failed",
		`invalid "ada lovelace"@example.com`, "x=ada@example.com\ny", "ada@xn--bcher-kva.example", "ada@localhost",
	} {
		if got := Redact(s, 500); strings.Contains(got, "@") || strings.ContainsAny(got, "\r\n") {
			t.Errorf("Redact(%q) = %q", s, got)
		}
	}
	if got := Redact(strings.Repeat("x", 100), 10); len(got) != 10 {
		t.Errorf("not bounded: %q", got)
	}
	if got := Clean("a\r\nb\x00c\u202ed\u2028é", 5); got != "abcdé" {
		t.Errorf("Clean = %q", got)
	}
}

func TestRetry(t *testing.T) {
	r := DefaultRetry
	var total time.Duration
	for attempt := 1; attempt < r.MaxAttempts; attempt++ {
		total += r.Delay(attempt, 0)
	}
	if r.Delay(1, 0) != 30*time.Second || r.Delay(2, 0) != time.Minute || r.Delay(11, 0) != 4*time.Hour || r.Delay(1000, 0) != 4*time.Hour {
		t.Errorf("delays: %v %v %v", r.Delay(1, 0), r.Delay(2, 0), r.Delay(11, 0))
	}
	if total < 12*time.Hour || total > 13*time.Hour {
		t.Errorf("all attempts span %v, want about 12h", total)
	}
	if d := r.Delay(1, 0.999); d <= 30*time.Second || d >= 33*time.Second {
		t.Errorf("jitter: %v", d)
	}
	if r.Exhausted(11) || !r.Exhausted(12) {
		t.Error("12 attempts are allowed")
	}
}

func TestAgeOf(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	activated := now.Add(-100 * time.Hour)
	tests := []struct {
		name            string
		occurred, since time.Time
		want            Age
	}{
		{"fresh", now, activated, Fresh},
		{"just under 72h", now.Add(-MaxAge + time.Second), activated, Fresh},
		{"72h old", now.Add(-MaxAge), activated, ExpiredOnArrival},
		{"before activation", now.Add(-2 * time.Hour), now.Add(-time.Hour), BeforeActivation},
		{"before activation and old", activated.Add(-time.Hour), activated, BeforeActivation},
		{"exactly activation", now.Add(-time.Hour), now.Add(-time.Hour), Fresh},
	}
	for _, tt := range tests {
		if got := AgeOf(tt.occurred, tt.since, now); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

func TestSanitizedData(t *testing.T) {
	lines := make([]Line, MaxLines+3)
	lines[0] = Line{SKU: "A\r\nSubject: x" + strings.Repeat("y", 200)}
	in := Data{Lines: lines, Carrier: "C\n", TrackingNumber: "T\x00", Total: &Money{1, "EUR\n"}}
	d := in.Sanitized()
	if len(d.Lines) != MaxLines || d.OmittedLines != 3 || strings.ContainsAny(d.Lines[0].SKU, "\r\n") || len(d.Lines[0].SKU) != 64 {
		t.Errorf("lines: %d omitted %d sku %q", len(d.Lines), d.OmittedLines, d.Lines[0].SKU)
	}
	if d.Carrier != "C" || d.TrackingNumber != "T" || d.Total.Currency != "EUR" || in.Total.Currency != "EUR\n" {
		t.Errorf("%+v", d)
	}
}
