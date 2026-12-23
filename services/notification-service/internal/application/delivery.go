package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Claim is a due notification leased to this sender. Recipient is looked up at claim time.
type Claim struct {
	ID, OrderID, Recipient, TraceParent string
	Type                                domain.Type
	Data                                domain.Data
	Attempts                            int
}

// Closed is a notification the housekeeping finished without sending.
type Closed struct {
	ID     string
	Type   domain.Type
	Status domain.Status
	Reason string
}

// Backlog describes the unfinished mails.
type Backlog struct {
	Due                 int // recipient known, not sent yet (including those waiting for a retry)
	WaitingForRecipient int
	OldestDue           time.Duration
}

// Retention is how long finished data is kept.
type Retention struct {
	Notifications, Inbox, OrderRefs time.Duration
}

// DefaultRetention is 30 days of delivery log and inbox and 90 days of order references.
var DefaultRetention = Retention{Notifications: 30 * 24 * time.Hour, Inbox: 30 * 24 * time.Hour, OrderRefs: 90 * 24 * time.Hour}

// Queue is the notification table as the sender and the housekeeping see it. The result
// methods return false when the row is no longer leased to that attempt.
type Queue interface {
	Claim(ctx context.Context, lease time.Duration, maxAttempts int) (Claim, bool, error)
	MarkSent(ctx context.Context, id string, attempts int) (bool, error)
	MarkRetry(ctx context.Context, id string, attempts int, delay time.Duration, lastError string) (bool, error)
	MarkFailed(ctx context.Context, id string, attempts int, lastError string) (bool, error)
	// CloseDead finishes rows that can no longer be sent: expired, without a possible
	// recipient, or out of attempts with no result recorded.
	CloseDead(ctx context.Context, maxAttempts int) ([]Closed, error)
	Backlog(ctx context.Context) (Backlog, error)
	// Purge deletes one batch of data past its retention and returns the number of rows.
	Purge(ctx context.Context, r Retention) (int, error)
}

// Mailer sends one mail. A failure is a *DeliveryError.
type Mailer interface {
	Send(ctx context.Context, c Claim) error
}

// DeliveryError is a send failure reduced to what may be stored and logged.
type DeliveryError struct {
	Class     string // such as "smtp_rejected", "connection", "invalid_address"
	Code      int    // SMTP reply code, 0 when there was none
	Permanent bool
}

func (e *DeliveryError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("%s %d", e.Class, e.Code)
	}
	return e.Class
}

// Recorder receives the sending metrics.
type Recorder interface {
	Attempt(t domain.Type, result string)
	Finished(t domain.Type, status domain.Status)
	Backlog(b Backlog)
}

// SenderConfig tunes the send loop and the housekeeping. Zero values get the defaults.
type SenderConfig struct {
	Retry       domain.Retry
	Lease       time.Duration // default 2m; must stay well above SendTimeout
	SendTimeout time.Duration // default 15s
	// RecordTimeout bounds claiming and writing down a result, default 5s. A shutdown waits
	// at most SendTimeout + RecordTimeout for the sender: a claim is cancelled by it.
	RecordTimeout time.Duration
	// HousekeepTimeout bounds one sweep and one purge batch, default 30s.
	HousekeepTimeout time.Duration
	Poll             time.Duration // pause when nothing is due, default 1s
	Sweep            time.Duration // default 5s
	PurgeEvery       time.Duration // default 1h
	Retention        Retention
}

func (c SenderConfig) withDefaults() SenderConfig {
	or := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	if c.Retry == (domain.Retry{}) {
		c.Retry = domain.DefaultRetry
	}
	or(&c.Lease, 2*time.Minute)
	or(&c.SendTimeout, 15*time.Second)
	or(&c.RecordTimeout, 5*time.Second)
	or(&c.HousekeepTimeout, 30*time.Second)
	or(&c.Poll, time.Second)
	or(&c.Sweep, 5*time.Second)
	or(&c.PurgeEvery, time.Hour)
	if c.Retention == (Retention{}) {
		c.Retention = DefaultRetention
	}
	return c
}

// Sender sends due notifications, one at a time. Several instances may run in parallel:
// a claim skips rows another one holds. Delivery is at least once.
type Sender struct {
	queue  Queue
	mailer Mailer
	rec    Recorder
	log    *slog.Logger
	cfg    SenderConfig
}

// NewSender returns the use case.
func NewSender(q Queue, m Mailer, rec Recorder, log *slog.Logger, cfg SenderConfig) *Sender {
	return &Sender{queue: q, mailer: m, rec: rec, log: log, cfg: cfg.withDefaults()}
}

// Run claims and sends until ctx is cancelled. A mail in flight is finished and its result
// recorded before it returns.
func (s *Sender) Run(ctx context.Context) {
	for ctx.Err() == nil {
		sent, err := s.SendOne(ctx)
		if err != nil {
			s.log.WarnContext(ctx, "sending: database unavailable", "err", domain.Redact(err.Error(), 500))
		}
		if sent && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.cfg.Poll):
		}
	}
}

// SendOne claims one due notification and sends it. It returns false when none is due.
// Cancelling ctx cancels a claim; once claimed, the attempt is not cut short by it.
func (s *Sender) SendOne(ctx context.Context) (bool, error) {
	if ctx.Err() != nil {
		return false, nil
	}
	base := context.WithoutCancel(ctx)
	// A claim cut off after it committed only costs that row one attempt and a lease.
	claimCtx, cancel := context.WithTimeout(ctx, s.cfg.RecordTimeout)
	c, ok, err := s.queue.Claim(claimCtx, s.cfg.Lease, s.cfg.Retry.MaxAttempts)
	cancel()
	if err != nil && ctx.Err() != nil {
		return false, nil // shutting down
	}
	if err != nil || !ok {
		return false, err
	}

	sendCtx, cancel := context.WithTimeout(base, s.cfg.SendTimeout)
	sendErr := s.mailer.Send(sendCtx, c)
	cancel()

	recordCtx, cancel := context.WithTimeout(base, s.cfg.RecordTimeout)
	defer cancel()
	log := s.log.With("notification_id", c.ID, "type", c.Type, "attempt", c.Attempts)
	var recorded bool
	var status domain.Status
	switch failure := classify(sendErr); {
	case failure == nil:
		s.rec.Attempt(c.Type, "sent")
		status = domain.Sent
		recorded, err = s.queue.MarkSent(recordCtx, c.ID, c.Attempts)
		log.InfoContext(ctx, "mail sent")
	case failure.Permanent || s.cfg.Retry.Exhausted(c.Attempts):
		result := "transient"
		if failure.Permanent {
			result = "permanent"
		}
		s.rec.Attempt(c.Type, result)
		status = domain.Failed
		recorded, err = s.queue.MarkFailed(recordCtx, c.ID, c.Attempts, failure.Error())
		log.ErrorContext(ctx, "mail failed", "error_class", failure.Error())
	default:
		s.rec.Attempt(c.Type, "transient")
		delay := s.cfg.Retry.Delay(c.Attempts, rand.Float64())
		recorded, err = s.queue.MarkRetry(recordCtx, c.ID, c.Attempts, delay, failure.Error())
		log.WarnContext(ctx, "mail not sent, will retry", "error_class", failure.Error(), "retry_in", delay.String())
	}
	if err != nil {
		// The lease runs out and the mail is attempted again: after a success it is sent twice.
		return true, fmt.Errorf("record result of notification %s: %w", c.ID, err)
	}
	if !recorded {
		log.WarnContext(ctx, "result not recorded: the lease was lost")
	} else if status != "" {
		s.rec.Finished(c.Type, status)
	}
	return true, nil
}

func classify(err error) *DeliveryError {
	if err == nil {
		return nil
	}
	var d *DeliveryError
	if errors.As(err, &d) {
		return d
	}
	return &DeliveryError{Class: "unknown"} // never the text: it may hold an address
}

// Housekeep closes dead rows, publishes the backlog and applies retention until ctx ends.
func (s *Sender) Housekeep(ctx context.Context) {
	sweep := time.NewTicker(s.cfg.Sweep)
	defer sweep.Stop()
	var purged time.Time
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "housekeeping failed", "err", domain.Redact(err.Error(), 500))
		}
		if time.Since(purged) >= s.cfg.PurgeEvery {
			if err := s.Purge(ctx); err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "retention failed", "err", domain.Redact(err.Error(), 500))
			} else {
				purged = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
		}
	}
}

// Sweep is one round of closing dead rows and measuring the backlog.
func (s *Sender) Sweep(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.HousekeepTimeout)
	defer cancel()
	closed, err := s.queue.CloseDead(ctx, s.cfg.Retry.MaxAttempts)
	for _, c := range closed {
		s.rec.Finished(c.Type, c.Status)
		log := s.log.With("notification_id", c.ID, "type", c.Type, "reason", c.Reason)
		switch c.Status {
		case domain.Failed:
			log.ErrorContext(ctx, "mail failed", "error_class", c.Reason)
		case domain.Expired:
			log.WarnContext(ctx, "mail expired unsent")
		default:
			log.InfoContext(ctx, "no mail: the order has no reachable recipient")
		}
	}
	if err != nil {
		return err
	}
	b, err := s.queue.Backlog(ctx)
	if err != nil {
		return err
	}
	s.rec.Backlog(b)
	return nil
}

// Purge applies retention, batch by batch.
func (s *Sender) Purge(ctx context.Context) error {
	for ctx.Err() == nil {
		batchCtx, cancel := context.WithTimeout(ctx, s.cfg.HousekeepTimeout)
		n, err := s.queue.Purge(batchCtx, s.cfg.Retention)
		cancel()
		if err != nil || n == 0 {
			return err
		}
	}
	return ctx.Err()
}
