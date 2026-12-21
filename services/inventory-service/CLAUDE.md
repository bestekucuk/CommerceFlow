# inventory-service — Claude Code guide

Read the root `CLAUDE.md` first. This folder is one independently deployable service
inside the CommerceFlow monorepo.

## Bounded context: Inventory

Stock levels per SKU and location, reservations with expiry.

This service is the only owner of its database `inventory_db`. No other service reads it, and
this service reads no other service's database.

## Independence

- Build: its own Go module and Makefile, run from this folder (`make build test`). Nothing outside this folder is compiled into it except code generated
  from `contracts/`.
- Never import, reference or copy code from another folder under `services/` or
  `apps/`. If you need behaviour from another context, use its events or API.
- Its own tests must pass when run from this folder alone.

## Messaging

- Publishes (through the transactional outbox + Debezium): StockReserved, StockReservationFailed, StockReleased, StockLevelChanged
- Consumes (through the inbox, idempotently): Commands ReserveInventory, ReleaseInventory; ProductCreated, ProductDiscontinued, OrderConfirmed, OrderCancelled
- Never define event schemas here; change `contracts/events/` instead.

## Layout (Clean Architecture)

```
cmd/inventory-service/main.go             composition root: config, logger, pool, HTTP server, graceful shutdown
internal/domain/               entities, value objects, events, repository interfaces (stdlib only)
internal/application/          use cases + port interfaces
internal/infrastructure/       config, logging, postgres (pgx), later kafka, outbox, inbox
internal/transport/http/       HTTP handlers (health, readiness, later API)
migrations/                    golang-migrate SQL (000001 = outbox + inbox, 000002 = product_projection + stock_item, 000003 = reservation + reservation_line)
tests/integration/             Testcontainers tests (build tag "integration")
go.mod, Makefile               own module and build (no go.work, no replace to siblings)
Dockerfile
```

Build: `make lint test build`; integration: `make integration`. Follow the
`golang-development` and `clean-architecture` skills; `infrastructure`/`transport` here are
what the skills call `adapters`.

## Rules

- `domain` has no framework, database or Kafka imports.
- State change + outbox row in one transaction. No direct Kafka publish from use cases.
- Inbox insert + side effects in one transaction; duplicates are skipped.
- Propagate OpenTelemetry trace context over HTTP and Kafka headers.
- Tests: unit tests for domain, Testcontainers for adapters, Pact for HTTP APIs used by
  apps or other services.
- Run the build and tests before reporting that something works.

## Status

Implemented: one franz-go consumer (group `inventory-service`) over `cf.product.events.v1`,
`cf.inventory.commands.v1` and `cf.order.events.v1`, routed by the `eventType` header;
inbox dedupe in the same transaction as the effects; capped-backoff retries; DLT
`<topic>.inventory-service.dlt`; offset commit after the DB transaction; graceful shutdown.
- ProductCreated → stock items.
- ReserveInventory → all-or-nothing reservation with row locks (`FOR UPDATE ORDER BY sku`),
  reply StockReserved / StockReservationFailed; a retry for the same order repeats the answer.
- ReleaseInventory → gives back an ACTIVE reservation, always replies StockReleased.
- OrderConfirmed → reserved stock leaves on-hand (reservation COMMITTED).
- Expiry loop (every 30 s): ACTIVE reservations past `RESERVATION_TTL` are released with a
  StockReleased (reason EXPIRED) so stock is never held forever if the saga stops talking.
  The saga's own timeout must stay shorter than the TTL.
- OrderCancelled (ADR-0016, CF-062) → `ReturnStock`: inbox `inventory-service.order-cancelled`;
  reservation COMMITTED → RELEASED with `on_hand += quantity`, ACTIVE → RELEASED with
  `reserved -= quantity`, RELEASED/none → nothing; always replies StockReleased(ORDER_CANCELLED)
  in the same transaction. ACTIVE and no reservation are saga inconsistencies: answered and
  changed as described but counted as outcome `inconsistent`. A return that would overflow the
  `on_hand` int column is a permanent error (DLT), never retried. The reservation row lock makes the return happen once. No migration.
  ReleaseInventory on COMMITTED stays an inconsistency (it is not the cancellation path).
- Saga inconsistencies (confirm without held stock, release of committed stock, retry with
  different lines) are answered, not retried, and counted as outcome `inconsistent` (WARN log).
- Replies go through the outbox, Avro-encoded with the contract files copied into the image
  (`CONTRACTS_DIR`); the schema id is looked up in Schema Registry, never auto-registered.
- HTTP: `GET /v1/stock`, `GET /v1/stock/{sku}` (ETag), `PUT /v1/stock/{sku}/on-hand` (If-Match, role
  `inventory-admin`; tokens are validated in `internal/infrastructure/auth`, ADR-0015).
Tests: unit (domain, use cases, encoder, HTTP), Testcontainers (Kafka + PostgreSQL) incl.
concurrent reservations without oversell, and the cross-service E2E in `tests/integration`.
Not yet: StockLevelChanged, ProductDiscontinued, multi-replica expiry tuning.
