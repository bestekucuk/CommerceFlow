package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
)

// Topic, consumer group and dead-letter topic of this service.
const (
	OrderTopic = "cf.order.events.v1"
	Group      = "shipping-service"
	DLTTopic   = OrderTopic + "." + Group + ".dlt"
)

const (
	// maxPollRecords bounds one batch, so a rebalance never waits long for processing.
	maxPollRecords = 100
	// maxDLTErrorLen bounds the dlt-error header; a cause can contain a whole database error.
	maxDLTErrorLen = 1024
	// dltTimeout is how long publishing to the dead-letter topic may take.
	dltTimeout = 10 * time.Second
)

// errPartitionLost means the partition was taken away while a record was being retried.
var errPartitionLost = errors.New("partition revoked or lost")

type partition struct {
	topic string
	id    int32
}

// Message is one Kafka record as the routes see it.
type Message struct {
	Key     string
	Value   []byte
	Headers map[string]string
}

// Route decodes and handles one message type and returns the decoded envelope (for logs
// and spans). Errors wrapping application.ErrInvalid, ErrInternal or ErrUndecodable are permanent
// (dead letter); others are retried.
type Route func(ctx context.Context, m Message) (application.Outcome, application.Meta, error)

// Routes maps the eventType header to its route; other types are skipped and committed.
type Routes map[string]Route

// Config tunes the consumer.
type Config struct {
	Brokers []string
	// Backoff for transient failures: first wait, doubled up to MaxBackoff. Retries go on
	// until the failure clears or shutdown begins; the record is never skipped.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// ShutdownGrace bounds the finishing of an in-flight record after shutdown starts.
	ShutdownGrace time.Duration
	// UnhealthyAfter is how long failures (a record that cannot be handled, a fetch that
	// fails, no broker reachable) must last before Healthy turns false. Default 30s.
	UnhealthyAfter time.Duration
	// IdlePoll is how long to wait for records before checking that a broker answers.
	// Default 10s.
	IdlePoll time.Duration
}

// Consumer reads the order topic with at-least-once delivery: offsets are committed only
// after the database transaction committed. The inbox removes duplicates, so the effects
// happen once.
type Consumer struct {
	cfg     Config
	client  *kgo.Client
	routes  Routes
	metrics *Metrics
	log     *slog.Logger
	tracer  trace.Tracer
	// failingSince is the unix time in nanoseconds of the first failure of a run of
	// failures; zero when the last thing that happened went well.
	failingSince atomic.Int64
	// lost holds partitions revoked or lost since the last poll. Rebalances are blocked
	// from a poll until AllowRebalance, so the set only changes while a record is retried.
	lostMu sync.Mutex
	lost   map[partition]struct{}
}

// NewConsumer creates the Kafka client (manual commits, read_committed).
func NewConsumer(cfg Config, routes Routes, metrics *Metrics, log *slog.Logger) (*Consumer, error) {
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = 10 * time.Second
	}
	if cfg.UnhealthyAfter <= 0 {
		cfg.UnhealthyAfter = 30 * time.Second
	}
	if cfg.IdlePoll <= 0 {
		cfg.IdlePoll = 10 * time.Second
	}
	c := &Consumer{cfg: cfg, routes: routes, metrics: metrics, log: log,
		tracer: otel.Tracer("shipping-service/kafka"), lost: map[partition]struct{}{}}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(Group),
		kgo.ConsumeTopics(OrderTopic),
		kgo.DisableAutoCommit(),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(func(_ context.Context, _ *kgo.Client, m map[string][]int32) { c.markLost(m) }),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, m map[string][]int32) { c.markLost(m) }),
		// without it a dead-letter publish waits for a broker as long as the broker is away
		kgo.RecordDeliveryTimeout(dltTimeout),
	)
	if err != nil {
		return nil, fmt.Errorf("kafka client: %w", err)
	}
	c.client = cl
	return c, nil
}

// Healthy is false once failures have lasted UnhealthyAfter. A single transient failure,
// which the retry usually clears, does not make the service unready.
func (c *Consumer) Healthy() bool {
	since := c.failingSince.Load()
	return since == 0 || time.Since(time.Unix(0, since)) < c.cfg.UnhealthyAfter
}

func (c *Consumer) markFailing() { c.failingSince.CompareAndSwap(0, time.Now().UnixNano()) }
func (c *Consumer) markOK()      { c.failingSince.Store(0) }

func (c *Consumer) markLost(m map[string][]int32) {
	c.lostMu.Lock()
	defer c.lostMu.Unlock()
	for topic, ids := range m {
		for _, id := range ids {
			c.lost[partition{topic, id}] = struct{}{}
		}
	}
}

func (c *Consumer) isLost(topic string, id int32) bool {
	c.lostMu.Lock()
	defer c.lostMu.Unlock()
	_, ok := c.lost[partition{topic, id}]
	return ok
}

func (c *Consumer) resetLost() {
	c.lostMu.Lock()
	defer c.lostMu.Unlock()
	clear(c.lost)
}

// Run consumes until ctx is cancelled, then finishes the in-flight record, commits what
// was processed and leaves the group.
func (c *Consumer) Run(ctx context.Context) error {
	defer c.client.Close()
	for {
		pollCtx, cancelPoll := context.WithTimeout(ctx, c.cfg.IdlePoll)
		fetches := c.client.PollRecords(pollCtx, maxPollRecords)
		cancelPoll()
		if ctx.Err() != nil {
			c.client.AllowRebalance()
			return nil
		}
		c.resetLost() // rebalances are blocked from here on, until AllowRebalance
		fetchFailed := false
		for _, fe := range fetches.Errors() {
			if errors.Is(fe.Err, context.DeadlineExceeded) { // only the idle poll ending
				continue
			}
			fetchFailed = true
			c.log.WarnContext(ctx, "fetch error", "topic", fe.Topic, "partition", fe.Partition, "err", fe.Err)
		}
		switch {
		case fetchFailed:
			c.markFailing()
		case fetches.NumRecords() == 0:
			// Idle: no record says the broker is there, so ask it.
			c.client.AllowRebalance()
			c.checkBroker(ctx)
		}
		var done []*kgo.Record
		var stopErr error
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			for _, r := range p.Records {
				if stopErr != nil || c.isLost(r.Topic, r.Partition) {
					return // a revoked partition's records belong to its new owner
				}
				if ctx.Err() != nil { // shutdown: do not start another record
					stopErr = ctx.Err()
					return
				}
				err := c.process(ctx, r)
				if errors.Is(err, errPartitionLost) {
					return
				}
				if err != nil {
					stopErr = err // shutdown during a retry: do not commit this or later records
					return
				}
				done = append(done, r)
			}
		})
		// Commit with a context that survives shutdown, so finished work is not redone. Records
		// of a partition lost meanwhile are left out: the new owner commits them.
		commit := done[:0]
		for _, r := range done {
			if !c.isLost(r.Topic, r.Partition) {
				commit = append(commit, r)
			}
		}
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if len(commit) > 0 {
			if err := c.client.CommitRecords(commitCtx, commit...); err != nil {
				c.log.ErrorContext(ctx, "offset commit failed; records will be redelivered", "err", err)
			}
		}
		cancel()
		c.client.AllowRebalance()
		if stopErr != nil {
			return nil
		}
	}
}

// checkBroker records whether any broker answers.
func (c *Consumer) checkBroker(ctx context.Context) {
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.client.Ping(pingCtx); err != nil {
		if ctx.Err() == nil {
			c.log.WarnContext(ctx, "no Kafka broker reachable", "err", err)
			c.markFailing()
		}
		return
	}
	c.markOK()
}

// process handles one record: route by eventType, handle with retries, or dead-letter.
// It returns an error only when shutdown interrupted a retry, or errPartitionLost when the
// partition was taken away during one.
func (c *Consumer) process(ctx context.Context, r *kgo.Record) error {
	start := time.Now()
	hdr := headers(r)
	rctx := otel.GetTextMapPropagator().Extract(ctx, headerCarrier(r.Headers))
	rctx, span := c.tracer.Start(rctx, r.Topic+" process", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", r.Topic),
			attribute.String("messaging.kafka.consumer.group", Group),
			attribute.Int64("messaging.kafka.message.offset", r.Offset),
			attribute.String("messaging.message.id", hdr["id"]),
			attribute.String("commerceflow.event_type", hdr["eventType"]),
		))
	defer span.End()
	log := c.log.With("topic", r.Topic, "partition", r.Partition, "offset", r.Offset, "event_id", hdr["id"],
		"event_type", hdr["eventType"], "key", string(r.Key))

	route, ok := c.routes[hdr["eventType"]]
	if !ok {
		c.markOK() // the consumer reads and commits: a recovered outage must not stay on record
		c.metrics.observe(r.Topic, "skipped", start)
		log.DebugContext(rctx, "skipping event type not handled here")
		return nil
	}
	msg := Message{Key: string(r.Key), Value: r.Value, Headers: hdr}

	backoff := c.cfg.InitialBackoff
	for attempt := 1; ; attempt++ {
		// the transaction must finish even if shutdown starts meanwhile
		hctx, cancel := context.WithTimeout(context.WithoutCancel(rctx), c.cfg.ShutdownGrace)
		outcome, meta, err := route(hctx, msg)
		cancel()
		if err == nil {
			c.markOK()
			c.metrics.observe(r.Topic, string(outcome), start)
			log.InfoContext(rctx, "event handled", "outcome", outcome, "attempt", attempt, "correlation_id", meta.CorrelationID)
			return nil
		}
		if isPermanent(err) {
			span.RecordError(err)
			span.SetStatus(codes.Error, "dead-lettered")
			c.markFailing() // a dead-letter publish that hangs must show in readiness; success clears it
			dErr := c.deadLetter(rctx, r, err, attempt)
			if dErr == nil {
				c.markOK()
				c.metrics.observe(r.Topic, "dlt", start)
				log.ErrorContext(rctx, "event dead-lettered", "err", err)
				return nil
			}
			err = dErr // the dead-letter topic is unavailable: retry like any transient failure
		}
		// Transient: retry with capped backoff until it clears or shutdown begins. Let group
		// rebalances proceed meanwhile; if the partition moves, its new owner redelivers the
		// record and the inbox prevents a second effect.
		c.client.AllowRebalance()
		c.markFailing()
		c.metrics.Retries.WithLabelValues(r.Topic).Inc()
		log.WarnContext(rctx, "transient failure, retrying", "attempt", attempt, "backoff", backoff, "err", err)
		select {
		case <-ctx.Done():
			span.SetStatus(codes.Error, "interrupted by shutdown")
			return ctx.Err()
		case <-time.After(backoff):
		}
		if c.isLost(r.Topic, r.Partition) {
			log.WarnContext(rctx, "partition revoked during a retry, leaving the record to its new owner")
			return errPartitionLost
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

// checkEnvelope verifies that headers and key agree with the decoded metadata.
// Disagreement is permanent: the record can never become valid.
func checkEnvelope(m Message, meta application.Meta) error {
	if m.Headers["id"] != "" && m.Headers["id"] != meta.EventID {
		return fmt.Errorf("%w: header id %s differs from metadata.eventId %s", application.ErrInvalid, m.Headers["id"], meta.EventID)
	}
	if m.Key != meta.AggregateID {
		return fmt.Errorf("%w: key %q differs from aggregateId %q", application.ErrInvalid, m.Key, meta.AggregateID)
	}
	return nil
}

// OrderRoutes wires OrderConfirmed and OrderCancellationRequested to their use cases.
// OrderCreated, OrderRejected and OrderCancelled have no route and are skipped.
func OrderRoutes(d *Decoder, s *application.Shipping) Routes {
	return Routes{
		"OrderConfirmed": func(ctx context.Context, m Message) (application.Outcome, application.Meta, error) {
			e, err := d.DecodeOrderConfirmed(ctx, m.Value)
			if err != nil {
				return "", e.Meta, err
			}
			if err := checkEnvelope(m, e.Meta); err != nil {
				return "", e.Meta, err
			}
			out, err := s.CreateShipment(ctx, e)
			return out, e.Meta, err
		},
		"OrderCancellationRequested": func(ctx context.Context, m Message) (application.Outcome, application.Meta, error) {
			e, err := d.DecodeOrderCancellationRequested(ctx, m.Value)
			if err != nil {
				return "", e.Meta, err
			}
			if err := checkEnvelope(m, e.Meta); err != nil {
				return "", e.Meta, err
			}
			out, err := s.CancelShipment(ctx, e)
			return out, e.Meta, err
		},
	}
}

func isPermanent(err error) bool {
	return errors.Is(err, application.ErrInvalid) || errors.Is(err, application.ErrInternal) || errors.Is(err, ErrUndecodable)
}

func (c *Consumer) deadLetter(ctx context.Context, r *kgo.Record, cause error, attempts int) error {
	dlt := &kgo.Record{
		Topic: DLTTopic,
		Key:   r.Key,
		Value: r.Value,
		Headers: append(append([]kgo.RecordHeader{}, r.Headers...),
			kgo.RecordHeader{Key: "dlt-original-topic", Value: []byte(r.Topic)},
			kgo.RecordHeader{Key: "dlt-original-partition", Value: []byte(strconv.Itoa(int(r.Partition)))},
			kgo.RecordHeader{Key: "dlt-original-offset", Value: []byte(strconv.FormatInt(r.Offset, 10))},
			kgo.RecordHeader{Key: "dlt-error", Value: []byte(truncate(cause.Error(), maxDLTErrorLen))},
			kgo.RecordHeader{Key: "dlt-attempts", Value: []byte(strconv.Itoa(attempts))},
		),
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dltTimeout)
	defer cancel()
	if err := c.client.ProduceSync(pctx, dlt).FirstErr(); err != nil {
		return fmt.Errorf("publish to %s: %w", DLTTopic, err)
	}
	return nil
}

// truncate cuts s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

func headers(r *kgo.Record) map[string]string {
	m := make(map[string]string, len(r.Headers))
	for _, h := range r.Headers {
		m[h.Key] = string(h.Value)
	}
	return m
}

// headerCarrier lets the OTel propagator read W3C trace context from Kafka headers.
type headerCarrier []kgo.RecordHeader

func (h headerCarrier) Get(key string) string {
	for _, hd := range h {
		if hd.Key == key {
			return string(hd.Value)
		}
	}
	return ""
}
func (h headerCarrier) Set(string, string) {}
func (h headerCarrier) Keys() []string {
	keys := make([]string, 0, len(h))
	for _, hd := range h {
		keys = append(keys, hd.Key)
	}
	return keys
}
