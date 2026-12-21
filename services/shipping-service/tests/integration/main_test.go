//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tckafka "github.com/testcontainers/testcontainers-go/modules/kafka"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/commerceflow/commerceflow/services/shipping-service/internal/application"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/kafka"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/postgres"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/infrastructure/telemetry"
	"github.com/commerceflow/commerceflow/services/shipping-service/internal/testsupport"
)

const (
	orderSchemaID  = 1
	cancelSchemaID = 2
)

var (
	pool         *pgxpool.Pool
	brokers      []string
	orderSchema  string
	cancelSchema string
	store        *postgres.Store
)

// TestMain starts PostgreSQL and Kafka once for all tests and applies the service's real
// migrations.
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
		tcpostgres.WithDatabase("shipping_db"), tcpostgres.WithUsername("shipping_migrator"),
		tcpostgres.WithPassword("integration-only"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(90*time.Second)))
	if err != nil {
		return 0, fmt.Errorf("postgres: %w", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(pg) }()
	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return 0, err
	}
	if pool, err = pgxpool.New(ctx, dsn); err != nil {
		return 0, err
	}
	defer pool.Close()
	files, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	sort.Strings(files)
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			return 0, err
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			return 0, fmt.Errorf("migration %s: %w", f, err)
		}
	}

	kc, err := tckafka.Run(ctx, "confluentinc/confluent-local:7.5.0", tckafka.WithClusterID("shipping-it"))
	if err != nil {
		return 0, fmt.Errorf("kafka: %w", err)
	}
	defer func() { _ = testcontainers.TerminateContainer(kc) }()
	if brokers, err = kc.Brokers(ctx); err != nil {
		return 0, err
	}
	admin, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return 0, err
	}
	if _, err := kadm.NewClient(admin).CreateTopics(ctx, 3, 1, nil, kafka.OrderTopic, kafka.DLTTopic); err != nil {
		return 0, fmt.Errorf("create topics: %w", err)
	}
	admin.Close()

	if orderSchema, err = testsupport.OrderConfirmedSchema(); err != nil {
		return 0, err
	}
	if cancelSchema, err = testsupport.OrderCancellationRequestedSchema(); err != nil {
		return 0, err
	}
	// installs the W3C propagator, so the outbox keeps the trace of the incoming record
	if _, err := telemetry.Setup(ctx, "shipping-service-it"); err != nil {
		return 0, err
	}
	// a real tracer, so spans started without a parent get ids and the outbox keeps them
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	ids := testsupport.FixedIDs{}
	for name := range kafka.Published {
		ids[application.EventsTopic+"-com.commerceflow.events.shipment."+name] = 100 + len(ids)
	}
	enc, err := kafka.NewEncoder(testsupport.ContractsDir(), kafka.Published, ids)
	if err != nil {
		return 0, err
	}
	store = postgres.NewStore(pool, enc, time.Now)
	return m.Run(), nil
}

// ---------------------------------------------------------------- helpers

func uuid(n int) string { return fmt.Sprintf("0190d1c4-6b8c-7c3e-9f5e-%012d", n) }

var seq atomic.Int64

// next returns a number no other test uses, so tests share the tables and the topic.
func next() int { return int(seq.Add(1)) + int(time.Now().UnixNano()%1_000_000)*100 }

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func shipmentsOf(t *testing.T, orderID string) int {
	return count(t, `SELECT count(*) FROM shipment WHERE order_id = $1`, orderID)
}

func outboxOf(t *testing.T, orderID, eventType string) int {
	return count(t, `SELECT count(*) FROM outbox WHERE aggregate_id = $1 AND type = $2`, orderID, eventType)
}

func statusOf(t *testing.T, orderID string) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM shipment WHERE order_id = $1`, orderID).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// traceParentOf returns the trace_parent of an outbox row ("" when it has none).
func traceParentOf(t *testing.T, orderID, eventType string) string {
	t.Helper()
	var tp *string
	if err := pool.QueryRow(context.Background(), "SELECT trace_parent FROM outbox WHERE aggregate_id = $1 AND type = $2", orderID, eventType).Scan(&tp); err != nil {
		t.Fatal(err)
	}
	if tp == nil {
		return ""
	}
	return *tp
}
