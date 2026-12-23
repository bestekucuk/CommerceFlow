package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

type fakeQueue struct {
	Queue
	claim  Claim
	lost   bool
	result string
	ctxErr error
}

func (q *fakeQueue) Claim(context.Context, time.Duration, int) (Claim, bool, error) {
	return q.claim, true, nil
}

func (q *fakeQueue) set(ctx context.Context, r string) (bool, error) {
	q.result, q.ctxErr = r, ctx.Err()
	return !q.lost, nil
}

func (q *fakeQueue) MarkSent(ctx context.Context, _ string, _ int) (bool, error) {
	return q.set(ctx, "sent")
}

func (q *fakeQueue) MarkRetry(ctx context.Context, _ string, _ int, d time.Duration, e string) (bool, error) {
	return q.set(ctx, "retry "+e+" "+d.Truncate(10*time.Second).String())
}

func (q *fakeQueue) MarkFailed(ctx context.Context, _ string, _ int, e string) (bool, error) {
	return q.set(ctx, "failed "+e)
}

type mailerFunc func(context.Context, Claim) error

func (f mailerFunc) Send(ctx context.Context, c Claim) error { return f(ctx, c) }

type counts map[string]int

func (c counts) Attempt(_ domain.Type, result string)    { c["attempt "+result]++ }
func (c counts) Finished(_ domain.Type, s domain.Status) { c["finished "+string(s)]++ }
func (c counts) Backlog(Backlog)                         {}

func TestSendOneRecordsTheResult(t *testing.T) {
	transient := &DeliveryError{Class: "smtp_deferred", Code: 451}
	tests := []struct {
		name     string
		attempts int
		err      error
		lost     bool
		want     string
		counted  []string
	}{
		{"accepted", 1, nil, false, "sent", []string{"attempt sent", "finished SENT"}},
		{"transient", 2, transient, false, "retry smtp_deferred 451 1m0s", []string{"attempt transient"}},
		{"permanent", 1, &DeliveryError{Class: "smtp_rejected", Code: 550, Permanent: true}, false, "failed smtp_rejected 550", []string{"attempt permanent", "finished FAILED"}},
		{"attempts used up", 12, transient, false, "failed smtp_deferred 451", []string{"attempt transient", "finished FAILED"}},
		{"foreign error is not stored as text", 1, errors.New("550 ada@example.com"), false, "retry unknown 30s", []string{"attempt transient"}},
		{"lease lost", 1, nil, true, "sent", []string{"attempt sent"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQueue{claim: Claim{ID: "n", Attempts: tt.attempts}, lost: tt.lost}
			c := counts{}
			s := NewSender(q, mailerFunc(func(context.Context, Claim) error { return tt.err }), c, slog.New(slog.DiscardHandler), SenderConfig{})
			if sent, err := s.SendOne(context.Background()); !sent || err != nil {
				t.Fatal(sent, err)
			}
			if q.result != tt.want {
				t.Errorf("result = %q, want %q", q.result, tt.want)
			}
			if len(c) != len(tt.counted) {
				t.Errorf("counts = %v, want %v", c, tt.counted)
			}
			for _, k := range tt.counted {
				if c[k] != 1 {
					t.Errorf("counts = %v, want %v", c, tt.counted)
				}
			}
		})
	}
}

// Shutdown starting during a send cancels neither the send nor the recording of its result.
func TestSendFinishesAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := &fakeQueue{claim: Claim{ID: "n", Attempts: 1}}
	s := NewSender(q, mailerFunc(func(sendCtx context.Context, _ Claim) error {
		cancel()
		return sendCtx.Err()
	}), counts{}, slog.New(slog.DiscardHandler), SenderConfig{})
	s.Run(ctx) // returns: the context is cancelled
	if q.result != "sent" || q.ctxErr != nil {
		t.Fatalf("result = %q, ctx err = %v", q.result, q.ctxErr)
	}
}

func TestIngestRejectsBadIdsWithoutQuotingThem(t *testing.T) {
	i := NewIngest(nil, time.Now)
	const id = "0190d1c4-6b8c-7c3e-9f5e-000000000001"
	meta := Meta{EventID: id, AggregateID: "ada@example.com", SchemaVersion: 1}
	_, err := i.Contact(context.Background(), Contact{Meta: meta, CustomerID: "ada@example.com"})
	if !errors.Is(err, ErrInvalid) || errors.Is(err, ErrInternal) || contains(err.Error(), "ada") {
		t.Fatalf("err = %v", err)
	}
	meta.AggregateID = id
	meta.SchemaVersion = 2
	if _, err := i.Notify(context.Background(), Notice{Meta: meta, OrderID: id}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("version 2: %v", err)
	}
	meta.SchemaVersion = 1
	bad := "nope"
	if _, err := i.OrderPlaced(context.Background(), OrderPlaced{Meta: meta, OrderID: id, CustomerID: &bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("customer id: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// blockingQueue waits for the context in every call, as a hanging database would.
type blockingQueue struct{ Queue }

func (blockingQueue) Claim(ctx context.Context, _ time.Duration, _ int) (Claim, bool, error) {
	<-ctx.Done()
	return Claim{}, false, ctx.Err()
}

func (blockingQueue) CloseDead(ctx context.Context, _ int) ([]Closed, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (blockingQueue) Purge(ctx context.Context, _ Retention) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestShutdownCancelsAClaim(t *testing.T) {
	s := NewSender(blockingQueue{}, nil, counts{}, slog.New(slog.DiscardHandler), SenderConfig{RecordTimeout: time.Hour})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if sent, err := s.SendOne(ctx); sent || err != nil {
		t.Fatal(sent, err)
	}
}

func TestHousekeepingIsBounded(t *testing.T) {
	s := NewSender(blockingQueue{}, nil, counts{}, slog.New(slog.DiscardHandler), SenderConfig{HousekeepTimeout: 10 * time.Millisecond})
	for name, run := range map[string]func(context.Context) error{"sweep": s.Sweep, "purge": s.Purge} {
		if err := run(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(name, err)
		}
	}
}

func TestFutureEventsAreInvalid(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	i := NewIngest(nil, func() time.Time { return now })
	const id = "0190d1c4-6b8c-7c3e-9f5e-000000000001"
	m := Meta{EventID: id, AggregateID: id, SchemaVersion: 1, OccurredAt: now.Add(domain.MaxClockSkew)}
	if err := i.check(m, "orderId", id); err != nil {
		t.Fatal("within the skew:", err)
	}
	m.OccurredAt = m.OccurredAt.Add(time.Millisecond)
	if _, err := i.Notify(context.Background(), Notice{Meta: m, OrderID: id}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := i.Contact(context.Background(), Contact{Meta: m, CustomerID: id}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
