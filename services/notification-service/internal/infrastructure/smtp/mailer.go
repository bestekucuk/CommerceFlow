package smtp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Config says where and as whom to send.
type Config struct {
	Addr string // host:port
	From mail.Address
	// Plaintext turns TLS off (local mail catcher only); otherwise STARTTLS is mandatory.
	Plaintext bool
}

// Mailer implements application.Mailer over SMTP, one connection per mail.
type Mailer struct {
	cfg    Config
	host   string
	port   int
	domain string // of the sender; used for HELO and Message-ID
}

// NewMailer checks the configuration.
func NewMailer(cfg Config) (*Mailer, error) {
	host, p, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("SMTP address: %w", err)
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 || host == "" {
		return nil, fmt.Errorf("SMTP address %q: want host:port", cfg.Addr)
	}
	_, dom, ok := strings.Cut(cfg.From.Address, "@")
	if !ok {
		return nil, errors.New("sender address has no domain")
	}
	return &Mailer{cfg: cfg, host: host, port: port, domain: dom}, nil
}

// MessageID is stable for a notification, so a repeated mail is recognisable as one.
func (m *Mailer) MessageID(notificationID string) string { return notificationID + "@" + m.domain }

// Send delivers one claimed notification within ctx. Errors are *application.DeliveryError:
// the library's and the server's texts repeat the address and are dropped here.
func (m *Mailer) Send(ctx context.Context, c application.Claim) (err error) {
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier{"traceparent": c.TraceParent})
	ctx, span := otel.Tracer("notification-service/smtp").Start(ctx, "smtp send", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("server.address", m.host),
			attribute.String("commerceflow.notification_id", c.ID),
			attribute.String("commerceflow.notification_type", string(c.Type)),
		))
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	msg, err := m.message(c)
	if err != nil {
		return err
	}

	// The library bounds single steps only; closing the connection when ctx ends bounds the whole.
	var stop func() bool
	policy := gomail.TLSMandatory
	if m.cfg.Plaintext {
		policy = gomail.NoTLS
	}
	timeout := 15 * time.Second
	if d, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(d), time.Millisecond)
	}
	client, err := gomail.NewClient(m.host, gomail.WithPort(m.port), gomail.WithTimeout(timeout),
		gomail.WithTLSPolicy(policy), gomail.WithHELO(m.domain),
		gomail.WithDialContextFunc(func(dialCtx context.Context, network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
			if err == nil {
				stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
			}
			return conn, err
		}))
	if err != nil {
		return &application.DeliveryError{Class: "client_setup"}
	}
	defer func() {
		if stop != nil {
			stop()
		}
	}()

	session, err := client.DialToSMTPClientWithContext(ctx)
	if err != nil {
		// Greeting, TLS or login: about the server or our configuration, not about this mail.
		return &application.DeliveryError{Class: transportClass(ctx, "connection"), Code: replyCode(err)}
	}
	defer func() { _ = client.CloseWithSMTPClient(session) }()

	sendErr := client.SendWithSMTPClient(session, msg)
	// Accepted is accepted: a failing RSET or QUIT afterwards must not send the mail again.
	if sendErr == nil || msg.IsDelivered() {
		return nil
	}
	code, aboutThisMail := 0, false
	var se *gomail.SendError
	if errors.As(sendErr, &se) {
		code = se.ErrorCode()
		// A refused sender (MAIL FROM) is our configuration and can be corrected; only a
		// refused recipient or message is final.
		switch se.Reason {
		case gomail.ErrSMTPRcptTo, gomail.ErrSMTPData, gomail.ErrSMTPDataClose:
			aboutThisMail = true
		}
	}
	switch {
	case code >= 500 && aboutThisMail:
		return &application.DeliveryError{Class: "smtp_rejected", Code: code, Permanent: true}
	case code >= 500:
		return &application.DeliveryError{Class: "smtp_refused", Code: code}
	case code >= 400:
		return &application.DeliveryError{Class: "smtp_deferred", Code: code}
	}
	return &application.DeliveryError{Class: transportClass(ctx, "connection")}
}

// message builds the mail. The address is parsed here, immediately before sending.
func (m *Mailer) message(c application.Claim) (*gomail.Msg, error) {
	to, err := domain.ParseRecipient(c.Recipient)
	if err != nil {
		return nil, &application.DeliveryError{Class: "invalid_address", Permanent: true}
	}
	subject, body, err := Render(c.Type, c.OrderID, c.Data)
	if err != nil {
		return nil, &application.DeliveryError{Class: "render", Permanent: true}
	}
	msg := gomail.NewMsg(gomail.WithNoDefaultUserAgent()) // do not name the library
	from := m.cfg.From
	msg.SetAddrHeaderFromMailAddress(gomail.HeaderFrom, &from)
	msg.ToMailAddress(&mail.Address{Address: to})
	msg.Subject(subject)
	msg.SetMessageIDWithValue(m.MessageID(c.ID))
	msg.SetDate()
	msg.SetBodyString(gomail.TypeTextPlain, body)
	return msg, nil
}

func transportClass(ctx context.Context, fallback string) string {
	if ctx.Err() != nil {
		return "timeout"
	}
	return fallback
}

func replyCode(err error) int {
	var tp *textproto.Error
	if errors.As(err, &tp) {
		return tp.Code
	}
	return 0
}
