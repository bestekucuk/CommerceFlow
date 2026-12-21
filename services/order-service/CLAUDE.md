# order-service — Claude Code guide

Read the root `CLAUDE.md` first. This folder is one independently deployable service
inside the CommerceFlow monorepo.

## Bounded context: Ordering

Order aggregate, order saga orchestration and order history read model.

This service is the only owner of its database `order_db`. No other service reads it, and
this service reads no other service's database.

## Independence

- Build: its own Gradle Kotlin DSL build with wrapper, run from this folder (`./gradlew build`). Nothing outside this folder is compiled into it except code generated
  from `contracts/`.
- Never import, reference or copy code from another folder under `services/` or
  `apps/`. If you need behaviour from another context, use its events or API.
- Its own tests must pass when run from this folder alone.

## Messaging

- Publishes (through the transactional outbox + Debezium): OrderCreated, OrderConfirmed, OrderRejected, OrderCancelled; commands ReserveInventory, ReleaseInventory, AuthorizePayment, VoidPayment
- Consumes (through the inbox, idempotently): StockReserved, StockReservationFailed, StockReleased, PaymentAuthorized, PaymentFailed, PaymentVoided, PaymentRefunded, ShipmentCreated, ShipmentDispatched, ShipmentDelivered
- Never define event schemas here; change `contracts/events/` instead.

## Layout (Clean Architecture)

```
src/main/kotlin/com/commerceflow/ordering/
  OrderServiceApplication.kt   Spring Boot entry point
  domain/          aggregates, value objects, domain events, repository ports (no Spring)
  application/     use cases and ports; transaction boundaries
  infrastructure/  persistence, outbox writer, Kafka, HTTP clients, Spring config
  presentation/    REST controllers, DTOs, problem details
src/main/resources/application.yml
src/main/resources/db/migration/   Flyway (V1 = outbox, inbox; V2 = orders, order_line, saga; V3 = saga hardening; V4 = order owner)
src/test/kotlin/com/commerceflow/ordering/
  ArchitectureTest.kt      layer and cross-service rules (unit)
  ApplicationHealthIT.kt   Testcontainers, tag "integration"
build.gradle.kts, settings.gradle.kts, gradlew   own Gradle build (not part of any root build)
Dockerfile
```

Build: `./gradlew build` (unit), `./gradlew integrationTest` (Docker). Follow the
`kotlin-springboot` and `clean-architecture` skills; package names here use
`infrastructure`/`presentation` for what the skills call `adapters/out`/`adapters/in`.

## Rules

- `domain` has no framework, database or Kafka imports.
- State change + outbox row in one transaction. No direct Kafka publish from use cases.
- Inbox insert + side effects in one transaction; duplicates are skipped.
- Propagate OpenTelemetry trace context over HTTP and Kafka headers.
- Tests: unit tests for domain, Testcontainers for adapters, Pact for HTTP APIs used by
  apps or other services.
- Run the build and tests before reporting that something works.

## Status

Implemented (MVP): `POST /v1/orders` (Idempotency-Key, pricing quote read over HTTP outside the
transaction, 202), `GET /v1/orders/{id}`, `GET /v1/orders` (keyset, no personal data);
contract `contracts/openapi/order-service.v1.yaml`.
Access (ADR-0015): `SecurityConfig` validates tokens and decides per operation, `GetOrders` per
order: guest orders by id, a customer's order only for its owner and `order-admin` (others 404).
Order saga (ADR-0009): `domain/Saga.kt` is a pure state machine; `SagaCoordinator` applies each
reply or deadline in one transaction (inbox, locked saga row, order status, outbox).
- Deadlines: `SagaDeadlines` advances each overdue saga in its own transaction; one that fails
  is postponed (briefly, or 10 min when its data is contradictory), logged and counted in
  `commerceflow_saga_deadline_failures`, so it never blocks the others. Compensations are repeated with
  capped back-off; `commerceflow_saga_stuck` > 0 means a participant does not answer.
- An order is never confirmed without stock: a StockReleased (EXPIRED) or a late
  PaymentAuthorized from 30 s before the hold ends leads to compensation.
- Permanent reply errors go to `<topic>.order-service.dlt`.
- E-mail and address stay in `order_db`: never in events or logs.
Tests: saga transition table, use cases, pricing client (unit); Testcontainers (PostgreSQL,
Kafka, mock registry); live E2E `tests/integration/order_saga_e2e_test.go`.
Shipment progress (CF-060): `ShipmentListener` consumes `cf.shipment.events.v1`; `ShipmentTracker` writes inbox row
(`order-service.shipment`) and one conditional update (order CONFIRMED, same shipment id, status only moves forward)
in one transaction. `GET /v1/orders/{id}` returns `shipment {status, carrier, trackingNumber}`; the saga and
`OrderStatus` are untouched. Permanent errors go to `cf.shipment.events.v1.order-service.dlt`.
Not yet: OrderCancelled (CF-062).
