# inventory-service

Inventory bounded context of CommerceFlow. Stock levels per SKU and location, reservations with expiry.

## Status

Implemented (MVP): ProductCreated consumer, stock API with optimistic concurrency, and the
order-saga participant: ReserveInventory / ReleaseInventory commands and OrderConfirmed,
replying StockReserved / StockReservationFailed / StockReleased through the transactional
outbox; an expiry loop releases reservations the saga abandoned (reason EXPIRED).
OrderCancelled (CF-062, ADR-0016) returns the stock of a cancelled order exactly once: the
reservation goes COMMITTED -> RELEASED under its row lock, `on_hand` grows by the reserved
quantities and `StockReleased` (reason `ORDER_CANCELLED`) is written to the outbox, all in one
transaction (inbox consumer `inventory-service.order-cancelled`). A reservation still ACTIVE
is released without touching `on_hand`, so a later OrderConfirmed takes nothing; a repeat
(new event id, parallel delivery) changes nothing and repeats the answer. A cancellation on an
ACTIVE reservation or without any reservation is answered but flagged as outcome `inconsistent`
(WARN log); a return that would overflow the `on_hand` int column is dead-lettered, not retried. No migration.
Not yet: StockLevelChanged, ProductDiscontinued (see `CLAUDE.md`).

## Stack

Go 1.26 modules, pgx v5, `log/slog`, PostgreSQL (`inventory_db`), Go testing,
Testcontainers for Go.

## Local development

From this folder (needs Go; without Go, use `powershell -File scripts/test-service.ps1 inventory-service`
from the repo root, which runs Go in Docker):

| Task | Command |
|---|---|
| Lint | `make lint` |
| Unit tests | `make test` |
| Integration tests (Docker) | `make integration` |
| Build | `make build` |
| Run | `DATABASE_URL=postgres://user:pass@localhost:15432/inventory_db go run ./cmd/inventory-service` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 inventory-service -Image` |

| Endpoint | Purpose |
|---|---|
| `GET /healthz` | liveness (process is running) |
| `GET /readyz` | readiness (database reachable and consumer not stuck retrying) |
| `GET /metrics` | Prometheus metrics |
| `GET /v1/stock?sku=A&sku=B` | stock of several SKUs (no `sku`: first 200 by SKU) |
| `GET /v1/stock/{sku}` | one stock item; `ETag` = version |
| `PUT /v1/stock/{sku}/on-hand` | record a count; `If-Match` required (428 without, 412 stale, 409 below reserved) |

HTTP contract: `contracts/openapi/inventory-service.v1.yaml`. Reservations are made only by
the order saga over Kafka, never over HTTP.

Readiness choice: while the consumer is retrying a transient failure (for example the database
is unreachable), `/readyz` reports DOWN, so the pod is taken out of HTTP load balancing but
not restarted (`/healthz` stays UP). The partition is not skipped: ordering and the inbox
guarantee are kept, and processing resumes when the dependency recovers. Retries are visible
as `commerceflow_message_retries_total`; an alert rule is planned (CF-079).

Configuration: `HTTP_ADDR` (default `:8083`), `DATABASE_URL`, `KAFKA_BROKERS`, `SCHEMA_REGISTRY_URL` (required),
`OTEL_EXPORTER_OTLP_ENDPOINT` (optional), `CONTRACTS_DIR` (default `/contracts/events`, copied into
the image; outgoing events are encoded with exactly these schemas, whose ids are looked up in
Schema Registry by content), `RESERVATION_TTL` (default `15m`),
`SHUTDOWN_TIMEOUT` (default `20s`), `LOG_LEVEL` (`debug|info|warn|error`).

Migrations: `migrations/` (golang-migrate format); applied by a migration job, not by the
service binary (`docs/architecture/migration-strategy.md`).

## Integration

- Publishes: StockReserved, StockReservationFailed, StockReleased, StockLevelChanged
- Consumes: Commands ReserveInventory, ReleaseInventory; ProductCreated, ProductDiscontinued, OrderConfirmed, OrderCancelled
- Redis: —

Contracts: `contracts/events/`, `contracts/openapi/inventory-service.v1.yaml`. Event catalog: `docs/event-catalog/README.md`.
