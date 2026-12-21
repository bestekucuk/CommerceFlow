# shipping-service — Claude Code guide

Read the root `CLAUDE.md` first. This folder is one independently deployable service
inside the CommerceFlow monorepo.

## Bounded context: Fulfilment

Shipments, carrier integration adapter and tracking status.

This service is the only owner of its database `shipping_db`. No other service reads it, and
this service reads no other service's database.

## Independence

- Build: its own Go module and Makefile, run from this folder (`make build test`). Nothing outside this folder is compiled into it except code generated
  from `contracts/`.
- Never import, reference or copy code from another folder under `services/` or
  `apps/`. If you need behaviour from another context, use its events or API.
- Its own tests must pass when run from this folder alone.

## Messaging

- Publishes (through the transactional outbox + Debezium): ShipmentCreated, ShipmentDispatched, ShipmentDelivered, ShipmentCancelled
- Consumes (through the inbox, idempotently): OrderConfirmed, OrderCancellationRequested
  (ADR-0016: shipping decides whether the parcel can still be stopped). OrderCancelled is not
  handled here; the consumer skips it.
- Cancelling and dispatching lock the same shipment row; creating and cancelling take an advisory
  lock on the order first. A cancellation without a shipment is kept in `cancelled_order`.
  CANCELLED stays out of the ranked status list in `domain` so nothing can leave it.
- Carrier webhook `POST /v1/carrier-events` (HMAC, `contracts/openapi/shipping-service.v1.yaml`).
- `RecordInbox` returns true when the message is NEW (inventory-service's means the opposite).
- Never define event schemas here; change `contracts/events/` instead.

## Layout (Clean Architecture)

```
cmd/shipping-service/main.go             composition root: config, pool, consumer, simulator, HTTP server, graceful shutdown
internal/domain/               shipment and its forward-only status (stdlib only)
internal/application/          use cases (CreateShipment, Track) + port interfaces
internal/infrastructure/       config, logging, telemetry, postgres (pgx, outbox, inbox), kafka (Avro, consumer), carrier (fake)
internal/transport/http/       health, readiness, metrics, carrier webhook
migrations/                    golang-migrate SQL (000001 = outbox + inbox, 000002 = shipment, 000003 = cancellation)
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

CF-060 (OrderConfirmed -> shipment -> ShipmentCreated), CF-061 (carrier webhook, fake carrier,
ShipmentDispatched/ShipmentDelivered) and the shipping side of CF-062 (OrderCancellationRequested ->
ShipmentCancelled, or nothing when already dispatched) are implemented. Only the fake carrier exists;
it is refused unless `APP_ENV` is `local` or `test`. Not built: notifications (CF-063).
