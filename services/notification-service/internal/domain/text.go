package domain

import (
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrUnusableAddress is returned for a stored address that is not exactly one plain address.
// It deliberately says nothing about the address.
var ErrUnusableAddress = errors.New("unusable recipient address")

// maxAddress is the longest address SMTP can carry (RFC 5321).
const maxAddress = 254

// ParseRecipient accepts stored text only if it is exactly one address, without a display
// name, angle brackets, quoting or control characters, so it can never add a recipient or a
// header.
func ParseRecipient(stored string) (string, error) {
	if len(stored) > maxAddress || !utf8.ValidString(stored) || strings.ContainsFunc(stored, unprintable) {
		return "", ErrUnusableAddress
	}
	a, err := mail.ParseAddress(stored)
	if err != nil || a.Name != "" || a.Address != stored {
		return "", ErrUnusableAddress
	}
	return a.Address, nil
}

// unprintable covers control and format characters and line or paragraph separators.
func unprintable(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// Clean makes text from an event safe for one line: no control characters, at most max runes.
func Clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unprintable(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

var addressLike = regexp.MustCompile(`[^\s<>()\[\],;:="']*("[^"]*")?[^\s<>()\[\],;:="']*@[^\s<>(),;:"']+`)

// Redact cleans text that goes to a log, a span, a header or a column: anything that looks
// like an address is removed, and the length is bounded.
func Redact(s string, max int) string {
	return Clean(addressLike.ReplaceAllString(strings.ReplaceAll(s, "\n", " "), "[redacted]"), max)
}
