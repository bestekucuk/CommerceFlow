//go:build integration

// Package integration runs the service against real PostgreSQL, Kafka and Mailpit
// (Testcontainers) and a scripted SMTP server. Run with:
// go test -tags=integration ./tests/...
//
// Every test has its own database (a copy of a migrated template) and, when it consumes,
// its own topics and consumer group, so tests run in parallel.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/testcontainers/testcontainers-go"
	tckafka "github.com/testcontainers/testcontainers-go/modules/kafka"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/commerceflow/commerceflow/services/notification-service/internal/application"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/domain"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/metrics"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/smtp"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/infrastructure/telemetry"
	"github.com/commerceflow/commerceflow/services/notification-service/internal/testsupport"
)

const mailpitImage = "axllent/mailpit:v1.35.1"

var (
	server      *pgxpool.Pool // the maintenance database, for creating the test databases
	serverDSN   string
	brokers     []string
	registry    *testsupport.Registry
	mailpitSMTP string
	mailpitAPI  string
	spans       = tracetest.NewSpanRecorder()
)

func TestMain(m *testing.M) {
	code, err := setup(context.Background(), m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "integration setup failed:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func setup(ctx context.Context, m *testing.M) (int, error) {
	pg, err := tcpostgres.Run(ctx, "postgres:16.4-alpine",
		tcpostgres.WithDatabase("postgres"), tcpostgres.WithUsername("notification_migrator"),
		tcpostgres.WithPassword("integration-only"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)))
	if err != nil {
		return 0, fmt.Errorf("postgres: %w", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(pg) }()
	if serverDSN, err = pg.ConnectionString(ctx, "sslmode=disable"); err != nil {
		return 0, err
	}
	if server, err = pgxpool.New(ctx, serverDSN); err != nil {
		return 0, err
	}
	defer server.Close()
	if err := createTemplate(ctx); err != nil {
		return 0, err
	}

	kc, err := tckafka.Run(ctx, "confluentinc/confluent-local:7.5.0", tckafka.WithClusterID("notification-it"))
	if err != nil {
		return 0, fmt.Errorf("kafka: %w", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(kc) }()
	if brokers, err = kc.Brokers(ctx); err != nil {
		return 0, err
	}

	mp, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: mailpitImage, ExposedPorts: []string{"1025/tcp", "8025/tcp"},
			WaitingFor: wait.ForHTTP("/readyz").WithPort("8025/tcp"),
		},
		Started: true,
	})
	if err != nil {
		return 0, fmt.Errorf("mailpit: %w", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(mp) }()
	host, err := mp.Host(ctx)
	if err != nil {
		return 0, err
	}
	smtpPort, err := mp.MappedPort(ctx, "1025/tcp")
	if err != nil {
		return 0, err
	}
	apiPort, err := mp.MappedPort(ctx, "8025/tcp")
	if err != nil {
		return 0, err
	}
	mailpitSMTP, mailpitAPI = host+":"+smtpPort.Port(), "http://"+host+":"+apiPort.Port()

	if registry, err = testsupport.NewRegistry(); err != nil {
		return 0, err
	}
	// the W3C propagator, and a real tracer that records what was traced
	if _, err := telemetry.Setup(ctx, "notification-service-it"); err != nil {
		return 0, err
	}
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	return m.Run(), nil
}

// createTemplate applies the service's real migrations to the database the tests copy.
func createTemplate(ctx context.Context) error {
	if _, err := server.Exec(ctx, "CREATE DATABASE template_it"); err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dsnOf("template_it"))
	if err != nil {
		return err
	}
	defer pool.Close()
	files, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	sort.Strings(files)
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("migration %s: %w", f, err)
		}
	}
	// the service went live a month ago, so that events of "now" never predate it
	if _, err := pool.Exec(ctx, `UPDATE activation SET activated_at = now() - interval '30 days'`); err != nil {
		return err
	}
	return nil
}

func dsnOf(database string) string {
	u, err := url.Parse(serverDSN)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + database
	q := u.Query()
	q.Set("pool_max_conns", "6")
	q.Set("connect_timeout", "5")
	u.RawQuery = q.Encode()
	return u.String()
}

// ---------------------------------------------------------------- one test's environment

var (
	seq       atomic.Int64
	copyMutex sync.Mutex // a template is copied one at a time
	run       = time.Now().UnixNano() % 1_000_000
)

func newID() string { return fmt.Sprintf("0190d1c4-6b8c-7c3e-9f5e-%012d", run*100_000+seq.Add(1)) }

func address() string { return fmt.Sprintf("buyer-%d-%d@example.com", run, seq.Add(1)) }

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	store  *postgres.Store
	ingest *application.Ingest
	logs   *logBuffer
	log    *slog.Logger
}

func newEnv(t *testing.T) *env {
	t.Helper()
	name := fmt.Sprintf("it_%d", seq.Add(1))
	copyMutex.Lock()
	_, err := server.Exec(context.Background(), "CREATE DATABASE "+name+" TEMPLATE template_it")
	copyMutex.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := postgres.NewPool(context.Background(), dsnOf(name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	warmPool(t, pool)
	store := postgres.NewStore(pool)
	logs := &logBuffer{}
	return &env{t: t, pool: pool, store: store, ingest: application.NewIngest(store, time.Now), logs: logs,
		log: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
}

// warmPool opens all of the pool's connections up front, one after the other and with
// retries: Docker's port forwarder now and then drops a new connection, which the service
// would retry but a test step would not.
func warmPool(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var held []*pgxpool.Conn
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	eventually(t, "the database connections", func() bool {
		for len(held) < int(pool.Config().MaxConns) {
			c, err := pool.Acquire(context.Background())
			if err != nil {
				return false
			}
			held = append(held, c)
		}
		return true
	})
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// eventually polls until cond is true.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(60 * time.Second)
	for !cond() {
		select {
		case <-tick.C:
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

type row struct {
	ID, Type, Status, LastError, TraceParent, Data string
	Attempts                                       int
}

// notifications returns an order's rows, oldest first.
func (e *env) notifications(orderID string) []row {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `
		SELECT id::text, type, status, COALESCE(last_error, ''), COALESCE(trace_parent, ''), data::text, attempts
		FROM notification WHERE order_id = $1 ORDER BY created_at, type`, orderID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ID, &r.Type, &r.Status, &r.LastError, &r.TraceParent, &r.Data, &r.Attempts); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// only returns the single row of an order.
func (e *env) only(orderID string) row {
	e.t.Helper()
	rows := e.notifications(orderID)
	if len(rows) != 1 {
		e.t.Fatalf("notifications of the order: %+v, want one", rows)
	}
	return rows[0]
}

// ---------------------------------------------------------------- use case shortcuts

func meta(aggregateID string) application.Meta {
	return application.Meta{EventID: newID(), AggregateID: aggregateID, SchemaVersion: 1, OccurredAt: time.Now()}
}

func (e *env) done(_ application.Outcome, err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) contact(customerID, email string) {
	e.t.Helper()
	e.done(e.ingest.Contact(context.Background(), application.Contact{Meta: meta(customerID), CustomerID: customerID, Email: email}))
}

func (e *env) placed(orderID string, customerID *string) {
	e.t.Helper()
	e.done(e.ingest.OrderPlaced(context.Background(), application.OrderPlaced{Meta: meta(orderID), OrderID: orderID, CustomerID: customerID}))
}

func (e *env) notify(orderID string, t domain.Type) {
	e.t.Helper()
	e.done(e.ingest.Notify(context.Background(), application.Notice{Meta: meta(orderID), OrderID: orderID, Type: t}))
}

// pending creates a mail that is ready to be sent to a new address.
func (e *env) pending() (orderID, to string) {
	e.t.Helper()
	orderID, to = newID(), address()
	customer := newID()
	e.contact(customer, to)
	e.placed(orderID, &customer)
	e.notify(orderID, domain.ShipmentDelivered)
	return orderID, to
}

// ---------------------------------------------------------------- senders and consumers

func mailer(t *testing.T, addr string) *smtp.Mailer {
	t.Helper()
	m, err := smtp.NewMailer(smtp.Config{Addr: addr, From: mail.Address{Name: "CommerceFlow", Address: "no-reply@commerceflow.local"}, Plaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// fast retries within milliseconds; the pause between polls is short.
var fast = application.SenderConfig{
	Retry: domain.Retry{Base: 20 * time.Millisecond, Cap: 100 * time.Millisecond, MaxAttempts: 1000},
	Poll:  20 * time.Millisecond, Sweep: 50 * time.Millisecond, SendTimeout: 10 * time.Second,
}

type sending struct {
	*application.Sender
	rec *metrics.Delivery
}

func (e *env) sender(q application.Queue, m application.Mailer, cfg application.SenderConfig) sending {
	rec := metrics.NewDelivery(prometheus.NewRegistry())
	return sending{application.NewSender(q, m, rec, e.log, cfg), rec}
}

func (s sending) finished(t domain.Type, status domain.Status) float64 {
	return testutil.ToFloat64(s.rec.Completed.WithLabelValues(string(t), string(status)))
}

// start runs the send loop and the housekeeping until the test ends.
func (s sending) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { s.Run(ctx) })
	wg.Go(func() { s.Housekeep(ctx) })
	t.Cleanup(func() {
		cancel()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("sender did not shut down")
		}
	})
}

type consuming struct {
	t       *testing.T
	group   string
	suffix  string
	topics  kafka.Topics
	metrics *kafka.Metrics
}

// consumer creates this test's four topics and their dead-letter topics and consumes them.
func (e *env) consumer() *consuming {
	t := e.t
	t.Helper()
	c := &consuming{t: t, suffix: fmt.Sprintf(".it%d-%d", run, seq.Add(1)), metrics: kafka.NewMetrics(prometheus.NewRegistry())}
	c.group = "notification" + c.suffix
	d := kafka.DefaultTopics()
	c.topics = kafka.Topics{Customer: d.Customer + c.suffix, Order: d.Order + c.suffix,
		Payment: d.Payment + c.suffix, Shipment: d.Shipment + c.suffix}
	var names []string
	for _, topic := range c.topics.List() {
		names = append(names, topic, kafka.DLTTopic(topic))
	}
	admin, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	adm := kadm.NewClient(admin)
	if _, err := adm.CreateTopics(context.Background(), 3, 1, nil, names...); err != nil {
		t.Fatal(err)
	}
	// creation returns before every broker's metadata names the topics
	eventually(t, "the topics known", func() bool {
		topics, err := adm.ListTopics(context.Background(), names...)
		if err != nil || topics.Error() != nil {
			return false
		}
		for _, n := range names {
			if len(topics[n].Partitions) != 3 {
				return false
			}
		}
		return true
	})
	cons, err := kafka.NewConsumer(kafka.Config{Brokers: brokers, Group: c.group, CustomerTopic: c.topics.Customer,
		InitialBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond},
		kafka.NotificationRoutes(c.topics, kafka.NewDecoder(registry), e.ingest), c.metrics, e.log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cons.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("consumer: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("consumer did not shut down")
		}
	})
	return c
}

func (c *consuming) topic(eventType string) string {
	folder, _, _ := strings.Cut(testsupport.Events[eventType], "/")
	return map[string]string{"customer": c.topics.Customer, "order": c.topics.Order,
		"payment": c.topics.Payment, "shipment": c.topics.Shipment}[folder]
}

func (c *consuming) outcome(outcome string) float64 {
	var sum float64
	for _, topic := range c.topics.List() {
		sum += testutil.ToFloat64(c.metrics.Processed.WithLabelValues(topic, outcome))
	}
	return sum
}

func (c *consuming) handled() int {
	n := 0.0
	for _, o := range []string{"processed", "duplicate", "before_activation", "expired_on_arrival", "skipped", "dlt"} {
		n += c.outcome(o)
	}
	return int(n)
}

const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"

func (c *consuming) produceRaw(topic, key string, value []byte, eventType, id string) *kgo.Record {
	t := c.t
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.UnknownTopicRetries(20))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	rec := &kgo.Record{Topic: topic, Key: []byte(key), Value: value, Headers: []kgo.RecordHeader{
		{Key: "id", Value: []byte(id)}, {Key: "eventType", Value: []byte(eventType)},
		{Key: "traceparent", Value: []byte("00-" + traceID + "-00f067aa0ba902b7-01")},
	}}
	if err := cl.ProduceSync(context.Background(), rec).FirstErr(); err != nil {
		t.Fatal(err)
	}
	return rec
}

// publish produces an event and waits until the consumer has handled it, so that a test
// controls the order across topics.
func (c *consuming) publish(ev testsupport.Event) {
	c.t.Helper()
	before := c.handled()
	c.send(ev)
	eventually(c.t, ev.Type+" handled", func() bool { return c.handled() > before })
}

func (c *consuming) send(ev testsupport.Event) *kgo.Record {
	c.t.Helper()
	v, err := registry.Encode(ev)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.produceRaw(c.topic(ev.Type), ev.Key, v, ev.Type, ev.ID)
}

// ---------------------------------------------------------------- Mailpit

type message struct {
	ID, MessageID, Subject, Text string
	To                           []struct{ Address string }
}

func getJSON(t *testing.T, path string, out any) {
	t.Helper()
	resp, err := http.Get(mailpitAPI + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("mailpit %s: %d %s", path, resp.StatusCode, body)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

// mailsTo returns the mails Mailpit holds for one recipient.
func mailsTo(t *testing.T, to string) []message {
	t.Helper()
	var found struct{ Messages []struct{ ID string } }
	getJSON(t, "/api/v1/search?query="+url.QueryEscape(`to:"`+to+`"`), &found)
	out := make([]message, len(found.Messages))
	for i, m := range found.Messages {
		getJSON(t, "/api/v1/message/"+m.ID, &out[i])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	return out
}

func waitMails(t *testing.T, to string, n int) []message {
	t.Helper()
	var got []message
	eventually(t, fmt.Sprintf("%d mails", n), func() bool {
		got = mailsTo(t, to)
		return len(got) >= n
	})
	if len(got) != n {
		t.Fatalf("mails = %d, want %d: %+v", len(got), n, got)
	}
	return got
}

func subjects(msgs []message) string {
	var s []string
	for _, m := range msgs {
		subject, _, _ := strings.Cut(m.Subject, " (order")
		s = append(s, subject)
	}
	return strings.Join(s, "|")
}
