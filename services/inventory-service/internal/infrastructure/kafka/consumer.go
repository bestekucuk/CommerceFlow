package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/commerceflow/commerceflow/services/inventory-service/internal/application"
)

// Topics and consumer group of this service.
const (
	Topic         = "cf.product.events.v1" // ProductCreated
	CommandsTopic = "cf.inventory.commands.v1"
	OrderTopic    = "cf.order.events.v1"
	Group         = "inventory-service"
	DLTTopic      = Topic + ".inventory-service.dlt"
)

// DLTFor returns this consumer's dead-letter topic for a source topic.
func DLTFor(topic string) string { return topic + ".inventory-service.dlt" }

// Handler processes one decoded ProductCreated event.
type Handler interface {
	Handle(ctx context.Context, e application.ProductCreated) (application.Outcome, error)
}

// Message is one Kafka record as the routes see it.
type Message struct {
	Topic   string
	Key     string
	Value   []byte
	Headers map[string]string
}

// Route decodes and handles one message type and returns the decoded envelope (for logs
// and spans). Errors wrapping application.ErrInvalidEvent or ErrUndecodable are permanent
// (DLT); others are retried.
type Route func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error)

// Routes maps the eventType header to its route; other types are skipped.
type Routes map[string]Route

// Config tunes the consumer.
type Config struct {
	Brokers []string
	// Topics to consume (default: Topic).
	Topics []string
	// Backoff for transient failures: first wait, doubled up to MaxBackoff. Retries continue
	// until the failure clears or shutdown begins; the record is never skipped.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// ShutdownGrace bounds the finishing of an in-flight record after shutdown starts.
	ShutdownGrace time.Duration
}

// Consumer reads the configured topics with at-least-once delivery: offsets are committed
// only after the database transaction committed. Duplicates are removed by the inbox in
// the handler; the combination gives effectively-once EFFECTS, not exactly-once delivery.
type Consumer struct {
	cfg     Config
	client  *kgo.Client
	routes  Routes
	metrics *Metrics
	log     *slog.Logger
	healthy atomic.Bool
	tracer  trace.Tracer
}

// NewConsumer creates the Kafka client (manual commits, read_committed).
func NewConsumer(cfg Config, routes Routes, metrics *Metrics, log *slog.Logger) (*Consumer, error) {
	if len(cfg.Topics) == 0 {
		cfg.Topics = []string{Topic}
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = 10 * time.Second
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(Group),
		kgo.ConsumeTopics(cfg.Topics...),
		kgo.DisableAutoCommit(),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.BlockRebalanceOnPoll(),
	)
	if err != nil {
		return nil, fmt.Errorf("kafka client: %w", err)
	}
	c := &Consumer{cfg: cfg, client: cl, routes: routes, metrics: metrics, log: log,
		tracer: otel.Tracer("inventory-service/kafka")}
	c.healthy.Store(true)
	return c, nil
}

// Healthy is false while the consumer is retrying a transient failure.
func (c *Consumer) Healthy() bool { return c.healthy.Load() }

// Run consumes until ctx is cancelled, then finishes the in-flight record, commits what
// was processed and leaves the group.
func (c *Consumer) Run(ctx context.Context) error {
	defer c.client.Close()
	for {
		fetches := c.client.PollFetches(ctx)
		if ctx.Err() != nil {
			c.client.AllowRebalance()
			return nil
		}
		if errs := fetches.Errors(); len(errs) > 0 {
			for _, fe := range errs {
				c.log.WarnContext(ctx, "fetch error", "topic", fe.Topic, "partition", fe.Partition, "err", fe.Err)
			}
		}
		var done []*kgo.Record
		var stopErr error
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			if stopErr != nil {
				return
			}
			for _, r := range p.Records {
				if ctx.Err() != nil { // shutdown: do not start another record
					stopErr = ctx.Err()
					return
				}
				if err := c.process(ctx, r); err != nil {
					stopErr = err // shutdown during retry: do not commit this or later records
					return
				}
				done = append(done, r)
			}
		})
		// Commit with a context that survives shutdown, so finished work is not redone.
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if len(done) > 0 {
			if err := c.client.CommitRecords(commitCtx, done...); err != nil {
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

// process handles one record: route by eventType, handle with retries, or dead-letter.
// It returns an error only when shutdown interrupted a retry.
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
			attribute.String("commerceflow.key", string(r.Key)),
		))
	defer span.End()
	log := c.log.With("topic", r.Topic, "partition", r.Partition, "offset", r.Offset, "event_id", hdr["id"],
		"event_type", hdr["eventType"], "key", string(r.Key))

	route, ok := c.routes[hdr["eventType"]]
	if !ok {
		c.metrics.observe(r.Topic, "skipped", start)
		log.DebugContext(rctx, "skipping event type not handled here")
		return nil
	}
	msg := Message{Topic: r.Topic, Key: string(r.Key), Value: r.Value, Headers: hdr}

	backoff := c.cfg.InitialBackoff
	annotated := false
	for attempt := 1; ; attempt++ {
		// the transaction must finish even if shutdown starts meanwhile
		hctx, cancel := context.WithTimeout(context.WithoutCancel(rctx), c.cfg.ShutdownGrace)
		outcome, meta, err := route(hctx, msg)
		cancel()
		if meta.CorrelationID != "" && !annotated {
			annotated = true
			span.SetAttributes(attribute.String("commerceflow.correlation_id", meta.CorrelationID))
			log = log.With("correlation_id", meta.CorrelationID)
		}
		if err == nil {
			c.healthy.Store(true)
			c.metrics.observe(r.Topic, string(outcome), start)
			if outcome == application.OutcomeInconsistent {
				span.SetStatus(codes.Error, "saga inconsistency")
				log.WarnContext(rctx, "saga inconsistency: message answered, state not changed as requested", "outcome", outcome, "attempt", attempt)
			} else {
				log.InfoContext(rctx, "event handled", "outcome", outcome, "attempt", attempt)
			}
			return nil
		}
		if isPermanent(err) {
			span.RecordError(err)
			span.SetStatus(codes.Error, "dead-lettered")
			dErr := c.deadLetter(rctx, r, err, attempt)
			if dErr == nil {
				c.healthy.Store(true)
				c.metrics.observe(r.Topic, "dlt", start)
				log.ErrorContext(rctx, "event dead-lettered", "err", err)
				return nil
			}
			err = dErr // the DLT is unavailable: retry like any transient failure
		}
		// transient: retry with capped exponential backoff until it clears or shutdown begins.
		// Let pending group rebalances proceed meanwhile (BlockRebalanceOnPoll would otherwise
		// stall the whole group); if this partition moves, its new owner redelivers the record
		// and the inbox prevents a second effect, while our later commit for it fails harmlessly.
		c.client.AllowRebalance()
		c.healthy.Store(false)
		c.metrics.Retries.WithLabelValues(r.Topic).Inc()
		log.WarnContext(rctx, "transient failure, retrying", "attempt", attempt, "backoff", backoff, "err", err)
		select {
		case <-ctx.Done():
			span.SetStatus(codes.Error, "interrupted by shutdown")
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

// checkEnvelope verifies that headers and key agree with the decoded metadata.
// Disagreement is permanent (the record can never become valid).
func checkEnvelope(m Message, meta application.MessageMeta) error {
	if m.Headers["id"] != "" && m.Headers["id"] != meta.EventID {
		return fmt.Errorf("%w: header id %s differs from metadata.eventId %s", application.ErrInvalidEvent, m.Headers["id"], meta.EventID)
	}
	if m.Key != meta.AggregateID {
		return fmt.Errorf("%w: key %q differs from aggregateId %q", application.ErrInvalidEvent, m.Key, meta.AggregateID)
	}
	return nil
}

// ProductCreatedRoute decodes ProductCreated and hands it to h.
func ProductCreatedRoute(d *Decoder, h Handler) Route {
	return func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error) {
		e, err := d.DecodeProductCreated(ctx, m.Value)
		if err != nil {
			return "", application.MessageMeta{}, err
		}
		meta := application.MessageMeta{EventID: e.EventID, AggregateID: e.AggregateID, CorrelationID: e.CorrelationID}
		if err := checkEnvelope(m, meta); err != nil {
			return "", meta, err
		}
		out, err := h.Handle(ctx, e)
		return out, meta, err
	}
}

// ReservationRoutes wires the saga messages to the reservation use cases.
func ReservationRoutes(d *Decoder, u *application.Reservations) Routes {
	return Routes{
		"ReserveInventory": func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error) {
			c, err := d.DecodeReserveInventory(ctx, m.Value)
			if err != nil {
				return "", c.MessageMeta, err
			}
			if err := checkEnvelope(m, c.MessageMeta); err != nil {
				return "", c.MessageMeta, err
			}
			out, err := u.Reserve(ctx, c)
			return out, c.MessageMeta, err
		},
		"ReleaseInventory": func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error) {
			c, err := d.DecodeReleaseInventory(ctx, m.Value)
			if err != nil {
				return "", c.MessageMeta, err
			}
			if err := checkEnvelope(m, c.MessageMeta); err != nil {
				return "", c.MessageMeta, err
			}
			out, err := u.Release(ctx, c)
			return out, c.MessageMeta, err
		},
		"OrderConfirmed": func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error) {
			e, err := d.DecodeOrderConfirmed(ctx, m.Value)
			if err != nil {
				return "", e.MessageMeta, err
			}
			if err := checkEnvelope(m, e.MessageMeta); err != nil {
				return "", e.MessageMeta, err
			}
			out, err := u.Commit(ctx, e)
			return out, e.MessageMeta, err
		},
		"OrderCancelled": func(ctx context.Context, m Message) (application.Outcome, application.MessageMeta, error) {
			e, err := d.DecodeOrderCancelled(ctx, m.Value)
			if err != nil {
				return "", e.MessageMeta, err
			}
			if err := checkEnvelope(m, e.MessageMeta); err != nil {
				return "", e.MessageMeta, err
			}
			out, err := u.ReturnStock(ctx, e)
			return out, e.MessageMeta, err
		},
	}
}

func isPermanent(err error) bool {
	return errors.Is(err, application.ErrInvalidEvent) || errors.Is(err, ErrUndecodable)
}

func (c *Consumer) deadLetter(ctx context.Context, r *kgo.Record, cause error, attempts int) error {
	dlt := &kgo.Record{
		Topic: DLTFor(r.Topic),
		Key:   r.Key,
		Value: r.Value,
		Headers: append(append([]kgo.RecordHeader{}, r.Headers...),
			kgo.RecordHeader{Key: "dlt-original-topic", Value: []byte(r.Topic)},
			kgo.RecordHeader{Key: "dlt-original-partition", Value: []byte(strconv.Itoa(int(r.Partition)))},
			kgo.RecordHeader{Key: "dlt-original-offset", Value: []byte(strconv.FormatInt(r.Offset, 10))},
			kgo.RecordHeader{Key: "dlt-error", Value: []byte(cause.Error())},
			kgo.RecordHeader{Key: "dlt-attempts", Value: []byte(strconv.Itoa(attempts))},
		),
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.client.ProduceSync(pctx, dlt).FirstErr(); err != nil {
		return fmt.Errorf("publish to %s: %w", DLTFor(r.Topic), err)
	}
	return nil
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
