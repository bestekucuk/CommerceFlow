# shipping-service

Fulfilment bounded context of CommerceFlow. Shipments, carrier integration adapter and tracking status.

## Status

Implemented (CF-060, CF-061). `OrderConfirmed` creates one shipment per order and publishes
`ShipmentCreated`. A carrier reports `DISPATCHED` and `DELIVERED` through a signed webhook, and
each is published once. The only carrier is a fake one (no parcel is sent); a simulator moves
its parcels along when `FAKE_CARRIER_STEP` is set. Stopping a shipment when an order is
cancelled is CF-062; notifications are CF-063.

## Stack

Go 1.26 modules, pgx v5, `log/slog`, PostgreSQL (`shipping_db`), Go testing,
Testcontainers for Go.

## Local development

From this folder (needs Go; without Go, use `powershell -File scripts/test-service.ps1 shipping-service`
from the repo root, which runs Go in Docker):

| Task | Command |
|---|---|
| Lint | `make lint` |
| Unit tests | `make test` |
| Integration tests (Docker) | `make integration` |
| Build | `make build` |
| Run | set the variables below, then `go run ./cmd/shipping-service` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 shipping-service -Image` |

| Endpoint | Purpose |
|---|---|
| `GET /healthz` | liveness (process is running) |
| `GET /readyz` | readiness (database reachable; the consumer has not been failing for 30 s) |
| `GET /metrics` | Prometheus |
| `POST /v1/carrier-events` | carrier webhook, signed with HMAC-SHA256 (`contracts/openapi/shipping-service.v1.yaml`); only served when `CARRIER_WEBHOOK_SECRET` is set |

Configuration (environment variables):

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | required |
| `KAFKA_BROKERS` | required, comma-separated `host:port` |
| `SCHEMA_REGISTRY_URL` | required; schemas are looked up, never registered |
| `CARRIER` | required; only `fake`, and only with `APP_ENV=local` or `test` |
| `APP_ENV` | `local` or `test` allows the fake carrier |
| `FAKE_CARRIER_STEP` | pause between simulated carrier updates; `0` (default) turns the simulator off |
| `CARRIER_WEBHOOK_SECRET` | at least 32 characters; empty means no webhook route |
| `CONTRACTS_DIR` | default `/contracts/events` (copied into the image) |
| `HTTP_ADDR` | default `:8087` |
| `SHUTDOWN_TIMEOUT` | default `20s` |
| `LOG_LEVEL` | `debug\|info\|warn\|error` |

Kafka: consumer group `shipping-service` reads `cf.order.events.v1` and handles only
`OrderConfirmed` (other types are skipped). Records that can never be handled go to
`cf.order.events.v1.shipping-service.dlt`; other failures are retried. Events are written to the
outbox and relayed to `cf.shipment.events.v1` by Debezium.

Migrations: `migrations/` (golang-migrate format); applied by a migration job, not by the
service binary (`docs/architecture/migration-strategy.md`).

## Integration

- Publishes: ShipmentCreated, ShipmentDispatched, ShipmentDelivered
- Consumes: OrderConfirmed (OrderCancelled is skipped until CF-062)
- Redis: —

Contracts: `contracts/events/`, `contracts/openapi/shipping-service.v1.yaml`. Event catalog:
`docs/event-catalog/README.md`.
