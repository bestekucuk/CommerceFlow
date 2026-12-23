package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
)

// Group is the consumer group; each topic has its own dead-letter topic.
const Group = "notification-service"

// Topics names the topics this service reads.
type Topics struct{ Customer, Order, Payment, Shipment string }

// DefaultTopics are the topics of the contracts.
func DefaultTopics() Topics {
	return Topics{Customer: "cf.customer.events.v1", Order: "cf.order.events.v1",
		Payment: "cf.payment.events.v1", Shipment: "cf.shipment.events.v1"}
}

// List returns the names.
func (t Topics) List() []string { return []string{t.Customer, t.Order, t.Payment, t.Shipment} }

// DLTTopic is the dead-letter topic for records of topic.
func DLTTopic(topic string) string { return topic + "." + Group + ".dlt" }

const (
	// maxPollRecords bounds one batch, so a rebalance never waits long for processing.
	maxPollRecords = 100
	// maxDLTErrorLen bounds the dlt-error header.
	maxDLTErrorLen = 1024
	// dltTimeout is how long publishing to the dead-letter topic may take.
	dltTimeout = 10 * time.Second
)

// uuidKey recognises a key that is an order id; anything else is not logged at all.
var uuidKey = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F-]{27}$`)

// errPartitionLost means the partition was taken away while a record was being retried.
var errPartitionLost = errors.New("partition revoked or lost")

type partition struct {
	topic string
	id    int32
}

// Config tunes the consumer. Zero values get the defaults.
type Config struct {
	Brokers []string
	Group   string // default Group
	// CustomerTopic is the topic keyed by customer id; on the others the key is the order id.
	CustomerTopic string
	// Backoff for transient failures: first wait, doubled up to MaxBackoff. Retries go on
	// until the failure clears or shutdown begins; the record is never skipped.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// ShutdownGrace bounds the finishing of an in-flight record after shutdown starts.
	ShutdownGrace time.Duration
	// UnhealthyAfter is how long failures must last before Healthy turns false. Default 30s.
	UnhealthyAfter time.Duration
	// IdlePoll is how long to wait for records before checking that a broker answers.
	IdlePoll time.Duration
}

// Consumer delivers at least once: offsets are committed only after the database
// transaction committed, and the inbox removes duplicates.
type Consumer struct {
	cfg     Config
	client  *kgo.Client
	routes  Routes
	metrics *Metrics
	log     *slog.Logger
	tracer  trace.Tracer
	// failingSince is when the current run of failures began (unix nanoseconds); zero when
	// the last thing that happened went well.
	failingSince atomic.Int64
	lostMu       sync.Mutex
	lost         map[partition]struct{}
}

// NewConsumer creates the Kafka client (manual commits, read_committed, from the start).
func NewConsumer(cfg Config, routes Routes, metrics *Metrics, log *slog.Logger) (*Consumer, error) {
	or := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	or(&cfg.InitialBackoff, 500*time.Millisecond)
	or(&cfg.MaxBackoff, 30*time.Second)
	or(&cfg.ShutdownGrace, 10*time.Second)
	or(&cfg.UnhealthyAfter, 30*time.Second)
	or(&cfg.IdlePoll, 10*time.Second)
	if cfg.Group == "" {
		cfg.Group = Group
	}
	c := &Consumer{cfg: cfg, routes: routes, metrics: metrics, log: log,
		tracer: otel.Tracer("notification-service/kafka"), lost: map[partition]struct{}{}}
	var topics []string // what the routes name
	for source := range routes {
		if !slices.Contains(topics, source.Topic) {
			topics = append(topics, source.Topic)
		}
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(topics...),
		kgo.DisableAutoCommit(),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
		// contacts and order references are needed from the beginning of each topic
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(func(_ context.Context, _ *kgo.Client, m map[string][]int32) { c.markLost(m) }),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, m map[string][]int32) { c.markLost(m) }),
		kgo.RecordDeliveryTimeout(dltTimeout),
	)
	if err != nil {
		return nil, fmt.Errorf("kafka client: %w", err)
	}
	c.client = cl
	return c, nil
}

// Healthy is false once failures have lasted UnhealthyAfter.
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
			c.log.WarnContext(ctx, "fetch error", "topic", fe.Topic, "partition", fe.Partition, "err", domain.Redact(fe.Err.Error(), 500))
		}
		switch {
		case fetchFailed:
			c.markFailing()
		case fetches.NumRecords() == 0:
			c.client.AllowRebalance()
			c.checkBroker(ctx)
		}
		var done []*kgo.Record
		var stopErr error
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			for _, r := range p.Records {
				if stopErr != nil || c.isLost(r.Topic, r.Partition) {
					return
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
		commit := done[:0]
		for _, r := range done {
			if !c.isLost(r.Topic, r.Partition) {
				commit = append(commit, r)
			}
		}
		// a context that survives shutdown, so finished work is not redone
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if len(commit) > 0 {
			if err := c.client.CommitRecords(commitCtx, commit...); err != nil {
				c.log.ErrorContext(ctx, "offset commit failed; records will be redelivered", "err", domain.Redact(err.Error(), 500))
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
			c.log.WarnContext(ctx, "no Kafka broker reachable", "err", domain.Redact(err.Error(), 500))
			c.markFailing()
		}
		return
	}
	c.markOK()
}

// process handles one record: route by topic and eventType, handle with retries, or dead-letter.
// Keys, headers and errors are redacted before they reach logs or spans.
func (c *Consumer) process(ctx context.Context, r *kgo.Record) error {
	start := time.Now()
	hdr := headers(r)
	eventID, eventType := domain.Redact(hdr["id"], 64), domain.Redact(hdr["eventType"], 64)
	rctx := otel.GetTextMapPropagator().Extract(ctx, headerCarrier(r.Headers))
	rctx, span := c.tracer.Start(rctx, r.Topic+" process", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", r.Topic),
			attribute.String("messaging.kafka.consumer.group", c.cfg.Group),
			attribute.Int64("messaging.kafka.message.offset", r.Offset),
			attribute.String("messaging.message.id", eventID),
			attribute.String("commerceflow.event_type", eventType),
		))
	defer span.End()
	log := c.log.With("topic", r.Topic, "partition", r.Partition, "offset", r.Offset, "event_id", eventID,
		"event_type", eventType)
	// The full order id is not logged: for a guest order it grants access (ADR-0016).
	if r.Topic != c.cfg.CustomerTopic && uuidKey.Match(r.Key) {
		log = log.With("order_ref", string(r.Key[:8]))
	}

	handle, ok := c.routes[Source{Topic: r.Topic, EventType: hdr["eventType"]}]
	if !ok {
		c.markOK()
		c.metrics.observe(r.Topic, "skipped", start)
		log.DebugContext(rctx, "skipping event type not handled here")
		return nil
	}
	msg := Message{Key: string(r.Key), Value: r.Value, Headers: hdr}

	backoff := c.cfg.InitialBackoff
	for attempt := 1; ; attempt++ {
		// the transaction must finish even if shutdown starts meanwhile
		hctx, cancel := context.WithTimeout(context.WithoutCancel(rctx), c.cfg.ShutdownGrace)
		outcome, meta, err := handle(hctx, msg)
		cancel()
		if err == nil {
			c.markOK()
			c.metrics.observe(r.Topic, string(outcome), start)
			done := log.With("outcome", outcome, "attempt", attempt)
			if meta.CorrelationID != string(r.Key) { // a saga may correlate by the order id
				done = done.With("correlation_id", domain.Redact(meta.CorrelationID, 64))
			}
			done.InfoContext(rctx, "event handled")
			return nil
		}
		if isPermanent(err) {
			span.SetStatus(codes.Error, "dead-lettered")
			c.markFailing() // a dead-letter publish that hangs must show in readiness
			dErr := c.deadLetter(rctx, r, err, attempt)
			if dErr == nil {
				c.markOK()
				c.metrics.observe(r.Topic, "dlt", start)
				log.ErrorContext(rctx, "event dead-lettered", "err", domain.Redact(err.Error(), 500))
				return nil
			}
			err = dErr // the dead-letter topic is unavailable: retry like any transient failure
		}
		// Let group rebalances proceed while retrying; if the partition moves, its new owner
		// gets the record again and the inbox prevents a second effect.
		c.client.AllowRebalance()
		c.markFailing()
		c.metrics.Retries.WithLabelValues(r.Topic).Inc()
		log.WarnContext(rctx, "transient failure, retrying", "attempt", attempt, "backoff", backoff.String(),
			"err", domain.Redact(err.Error(), 500))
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

func isPermanent(err error) bool {
	return errors.Is(err, application.ErrInvalid) || errors.Is(err, application.ErrInternal) || errors.Is(err, ErrUndecodable)
}

// deadLetter publishes the record unchanged, with the redacted cause.
func (c *Consumer) deadLetter(ctx context.Context, r *kgo.Record, cause error, attempts int) error {
	topic := DLTTopic(r.Topic)
	dlt := &kgo.Record{
		Topic: topic,
		Key:   r.Key,
		Value: r.Value,
		Headers: append(append([]kgo.RecordHeader{}, r.Headers...),
			kgo.RecordHeader{Key: "dlt-original-topic", Value: []byte(r.Topic)},
			kgo.RecordHeader{Key: "dlt-original-partition", Value: []byte(strconv.Itoa(int(r.Partition)))},
			kgo.RecordHeader{Key: "dlt-original-offset", Value: []byte(strconv.FormatInt(r.Offset, 10))},
			kgo.RecordHeader{Key: "dlt-error", Value: []byte(boundBytes(domain.Redact(cause.Error(), maxDLTErrorLen), maxDLTErrorLen))},
			kgo.RecordHeader{Key: "dlt-attempts", Value: []byte(strconv.Itoa(attempts))},
		),
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dltTimeout)
	defer cancel()
	if err := c.client.ProduceSync(pctx, dlt).FirstErr(); err != nil {
		return fmt.Errorf("publish to %s: %w", topic, err)
	}
	return nil
}

// boundBytes cuts s to at most n bytes without splitting a character.
func boundBytes(s string, n int) string {
	for len(s) > n {
		r := []rune(s)
		s = string(r[:len(r)-1])
	}
	return s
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
