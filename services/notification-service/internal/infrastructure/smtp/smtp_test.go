package smtp

import (
	"context"
	"errors"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
)

const orderID = "0190d1c4-6b8c-7c3e-9f5e-000000000001"

func TestRenderEveryType(t *testing.T) {
	data := domain.Data{
		Lines: []domain.Line{{SKU: "SKU-A", Quantity: 2, UnitPrice: domain.Money{AmountMinor: 129_900, Currency: "TRY"}}},
		Total: &domain.Money{AmountMinor: 259_800, Currency: "TRY"}, Amount: &domain.Money{AmountMinor: 500, Currency: "JPY"},
		Reason: "PAYMENT_FAILED", Carrier: "Fake\r\nBcc: eve@example.com", TrackingNumber: "FC123",
	}
	want := map[domain.Type][]string{
		domain.OrderConfirmed:     {"Order confirmed", "2 x SKU-A at 1,299.00 TRY each", "Total: 2,598.00 TRY"},
		domain.OrderRejected:      {"Order could not be completed", "The payment did not go through."},
		domain.OrderCancelled:     {"Order cancelled", "A refund of your payment follows."},
		domain.PaymentRefunded:    {"Refund issued", "Amount: 500 JPY"},
		domain.ShipmentDispatched: {"on its way", "Carrier: FakeBcc: eve@example.com", "Tracking number: FC123"},
		domain.ShipmentDelivered:  {"has been delivered"},
	}
	for typ, parts := range want {
		subject, body, err := Render(typ, orderID, data)
		if err != nil {
			t.Fatal(typ, err)
		}
		all := subject + "\n" + body
		for _, p := range append(parts, "(order 0190d1c4)") {
			if !strings.Contains(all, p) {
				t.Errorf("%s: %q missing in\n%s", typ, p, all)
			}
		}
		if strings.Contains(all, orderID) || strings.Contains(all, "http") || strings.Contains(subject, "Fake") {
			t.Errorf("%s: full order id, link or event text where it must not be:\n%s", typ, all)
		}
	}
	for _, reason := range []string{"OUT_OF_STOCK", "TIMEOUT", "UNKNOWN", "SOMETHING_NEW"} {
		_, body, err := Render(domain.OrderRejected, orderID, domain.Data{Reason: reason})
		if err != nil || strings.Contains(body, reason) || !strings.Contains(body, ".") {
			t.Error(reason, err, body)
		}
	}
	if _, _, err := Render(domain.OrderConfirmed, orderID, domain.Data{}); err != nil {
		t.Error("empty data:", err)
	}
	if _, _, err := Render("NOPE", orderID, data); err == nil {
		t.Error("an unknown type has no template")
	}
}

func mailer(t *testing.T, addr string, plaintext bool) *Mailer {
	t.Helper()
	m, err := NewMailer(Config{Addr: addr, From: mail.Address{Name: "CommerceFlow", Address: "no-reply@commerceflow.local"}, Plaintext: plaintext})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func claim(to string) application.Claim {
	return application.Claim{ID: "n-1", OrderID: orderID, Recipient: to, Type: domain.ShipmentDelivered}
}

func send(t *testing.T, m *Mailer, to string, timeout time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.Send(ctx, claim(to))
}

func TestSend(t *testing.T) {
	t.Parallel()
	s := testsupport.NewSMTPServer(t)
	if err := send(t, mailer(t, s.Addr, true), "ada@example.com", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	mails := s.Mails()
	if len(mails) != 1 || len(mails[0].Rcpt) != 1 || mails[0].Rcpt[0] != "ada@example.com" {
		t.Fatal(mails)
	}
	msg, err := mail.ReadMessage(strings.NewReader(mails[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	h := msg.Header
	if h.Get("Message-Id") != "<n-1@commerceflow.local>" || h.Get("To") != "<ada@example.com>" || h.Get("Cc") != "" ||
		h.Get("Bcc") != "" || h.Get("User-Agent") != "" || h.Get("X-Mailer") != "" || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") || h.Get("Date") == "" {
		t.Fatal(h)
	}
}

func TestSendFailures(t *testing.T) {
	tests := []struct {
		name, stage, reply, class string
		code                      int
		permanent                 bool
	}{
		{"greeting 554 is about the server", "GREETING", "554 go away ada@example.com", "connection", 554, false},
		{"ehlo refused", "EHLO", "421 busy", "connection", 0, false},
		{"mail from 451", "MAIL", "451 later", "smtp_deferred", 451, false},
		{"mail from 550 is our configuration", "MAIL", "550 sender refused", "smtp_refused", 550, false},
		{"mail from 530 is our configuration", "MAIL", "530 authentication required", "smtp_refused", 530, false},
		{"recipient 450", "RCPT", "450 mailbox busy ada@example.com", "smtp_deferred", 450, false},
		{"recipient 550", "RCPT", "550 5.1.1 <ada@example.com> unknown", "smtp_rejected", 550, true},
		{"data 554", "DATA", "554 no", "smtp_rejected", 554, true},
		{"body 452", "BODY", "452 full", "smtp_deferred", 452, false},
		{"body 552", "BODY", "552 too big", "smtp_rejected", 552, true},
		{"connection lost after the message", "BODY", testsupport.Drop, "connection", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := testsupport.NewSMTPServer(t)
			s.Reply(tt.stage, tt.reply)
			err := send(t, mailer(t, s.Addr, true), "ada@example.com", 10*time.Second)
			var d *application.DeliveryError
			if !errors.As(err, &d) {
				t.Fatalf("err = %v", err)
			}
			if d.Class != tt.class || d.Permanent != tt.permanent || (tt.code != 0 && tt.stage != "GREETING" && d.Code != tt.code) {
				t.Fatalf("%+v", d)
			}
			if strings.Contains(err.Error(), "ada@") {
				t.Fatalf("the error repeats the address: %v", err)
			}
		})
	}
}

// Once the server accepted the message, trouble with RSET or QUIT must not cause a repeat.
func TestFailureAfterAcceptanceIsSuccess(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"RSET", "QUIT"} {
		s := testsupport.NewSMTPServer(t)
		s.Reply(stage, testsupport.Drop)
		if err := send(t, mailer(t, s.Addr, true), "ada@example.com", 10*time.Second); err != nil || len(s.Mails()) != 1 {
			t.Fatal(stage, err, len(s.Mails()))
		}
	}
}

func TestSendIsBoundedByTheContext(t *testing.T) {
	t.Parallel()
	s := testsupport.NewSMTPServer(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.BeforeAccept(func() { <-release })
	start := time.Now()
	err := send(t, mailer(t, s.Addr, true), "ada@example.com", 500*time.Millisecond)
	var d *application.DeliveryError
	if !errors.As(err, &d) || d.Permanent || d.Class != "timeout" || time.Since(start) > 5*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

func TestUnreachableServerAndMandatoryTLS(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	var d *application.DeliveryError
	if err := send(t, mailer(t, addr, true), "ada@example.com", 5*time.Second); !errors.As(err, &d) || d.Permanent {
		t.Fatal("unreachable:", err)
	}
	s := testsupport.NewSMTPServer(t) // offers no STARTTLS
	if err := send(t, mailer(t, s.Addr, false), "ada@example.com", 5*time.Second); !errors.As(err, &d) || d.Permanent || len(s.Mails()) != 0 {
		t.Fatal("plaintext must not be used:", err)
	}
}

func TestHostileAddressNeverReachesTheServer(t *testing.T) {
	t.Parallel()
	s := testsupport.NewSMTPServer(t)
	m := mailer(t, s.Addr, true)
	for _, to := range []string{"ada@example.com\r\nRCPT TO:<eve@example.com>", "ada@example.com,eve@example.com", "Eve <eve@example.com>", `"a b"@example.com`, ""} {
		err := send(t, m, to, 5*time.Second)
		var d *application.DeliveryError
		if !errors.As(err, &d) || !d.Permanent || d.Class != "invalid_address" {
			t.Errorf("%q: %v", to, err)
		}
	}
	if len(s.Mails()) != 0 {
		t.Fatal(s.Mails())
	}
}

func TestNewMailerChecksTheAddress(t *testing.T) {
	for _, addr := range []string{"", "host", ":25", "host:0", "host:x"} {
		if _, err := NewMailer(Config{Addr: addr, From: mail.Address{Address: "a@b.c"}}); err == nil {
			t.Errorf("%q accepted", addr)
		}
	}
}
