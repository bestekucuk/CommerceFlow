// Package smtp renders the mails and sends them.
package smtp

import (
	"bytes"
	"embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

//go:embed templates/*.tmpl
var files embed.FS

var templates = template.Must(template.New("").Option("missingkey=error").ParseFS(files, "templates/*.tmpl"))

// subjects holds the fixed subject text per type. No event text ever reaches a header.
var subjects = map[domain.Type]string{
	domain.OrderConfirmed:     "Order confirmed",
	domain.OrderRejected:      "Order could not be completed",
	domain.OrderCancelled:     "Order cancelled",
	domain.PaymentRefunded:    "Refund issued",
	domain.ShipmentDispatched: "Your order is on its way",
	domain.ShipmentDelivered:  "Your order has been delivered",
}

var rejectionReasons = map[string]string{
	"OUT_OF_STOCK":   "An item of your order is out of stock.",
	"PAYMENT_FAILED": "The payment did not go through.",
	"TIMEOUT":        "We could not process your order in time.",
}

// Render returns the subject and the plain-text body. The order appears only as a short
// reference: its full id would give access to a guest order (ADR-0016).
func Render(t domain.Type, orderID string, d domain.Data) (subject, body string, err error) {
	title, ok := subjects[t]
	if !ok {
		return "", "", fmt.Errorf("no template for %q", t)
	}
	ref := domain.Clean(orderID, 8)
	d = d.Sanitized()
	reason, known := rejectionReasons[d.Reason]
	if !known {
		reason = "We could not complete your order."
	}
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, strings.ToLower(string(t))+".tmpl", struct {
		Ref, ReasonText string
		domain.Data
	}{ref, reason, d}); err != nil {
		return "", "", fmt.Errorf("render %s: %w", t, err)
	}
	return fmt.Sprintf("%s (order %s)", title, ref), b.String(), nil
}
