//go:build e2e

package integration

import (
	"testing"

	"github.com/twmb/franz-go/pkg/sr"
)

// TestPaymentAuthorizationOverKafka verifies on the running stack: AuthorizePayment ->
// payment-service (inbox, fake provider, outbox) -> Debezium -> PaymentAuthorized on
// cf.payment.events.v1 with the registered schema; VoidPayment -> PaymentVoided; and an
// amount over the fake limit (ADR-0013) -> PaymentFailed.
func TestPaymentAuthorizationOverKafka(t *testing.T) {
	reg, err := sr.NewClient(sr.URLs(registryURL))
	if err != nil {
		t.Fatal(err)
	}
	money := func(minor int64) map[string]any { return map[string]any{"amountMinor": minor, "currency": "TRY"} }

	order := uuidV4()
	cmdID := sendCommand(t, reg, "cf.payment.commands.v1", "AuthorizePayment", order, map[string]any{"amount": money(129_900)})
	authorized, headers := awaitReply(t, reg, "cf.payment.events.v1", order, "PaymentAuthorized")
	meta := authorized["metadata"].(map[string]any)
	payload := authorized["payload"].(map[string]any)
	if meta["causationId"] != cmdID || meta["producer"] != "payment-service" || headers["id"] != meta["eventId"] ||
		payload["amount"].(map[string]any)["amountMinor"] != int64(129_900) {
		t.Fatalf("PaymentAuthorized: headers=%v record=%v", headers, authorized)
	}
	t.Logf("PaymentAuthorized ok: paymentId=%v traceparent=%q", payload["paymentId"], headers["traceparent"])

	sendCommand(t, reg, "cf.payment.commands.v1", "VoidPayment", order, map[string]any{"paymentId": payload["paymentId"]})
	voided, _ := awaitReply(t, reg, "cf.payment.events.v1", order, "PaymentVoided")
	if voided["payload"].(map[string]any)["paymentId"] != payload["paymentId"] {
		t.Fatalf("PaymentVoided: %v", voided)
	}

	big := uuidV4()
	sendCommand(t, reg, "cf.payment.commands.v1", "AuthorizePayment", big, map[string]any{"amount": money(1_000_001)})
	failed, _ := awaitReply(t, reg, "cf.payment.events.v1", big, "PaymentFailed")
	if failed["payload"].(map[string]any)["reason"] != "DECLINED" {
		t.Fatalf("PaymentFailed: %v", failed)
	}
}
