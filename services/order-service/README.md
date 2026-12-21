# order-service

Ordering bounded context of CommerceFlow. Order aggregate, order saga orchestration and order history read model.

## Status

**MVP implemented** (see `CLAUDE.md`): place an order against a pricing quote and drive the
saga (reserve stock → authorize payment → confirm, or compensate and reject). A confirmed order can
be cancelled until its parcel is dispatched (CF-062, ADR-0016): `POST /v1/orders/{id}/cancellation` records a
request and asks shipping-service; only after `ShipmentCancelled` does the order become CANCELLED and
`OrderCancelled` start the refund and the stock return. If the parcel has left, the request is REFUSED and the
order stays CONFIRMED. `cancelled_by` CUSTOMER on a guest order means only "somebody who has the order id", it is no proof of
identity. **Deploy this release stop-then-start, with no overlap of old and new instances and no feature flag:**
an old instance skips `ShipmentCancelled` and would consume shipping's answer, leaving the cancellation REQUESTED for good.
Shipment progress from shipping-service (ShipmentCreated, ShipmentDispatched,
ShipmentDelivered) is shown as `shipment` on `GET /v1/orders/{id}`; it does not change the order status.

## Stack

Kotlin 2.2, Spring Boot 4.0, Gradle Kotlin DSL (wrapper in this folder), Flyway,
PostgreSQL (`order_db`), JUnit 5, ArchUnit, Testcontainers. Bytecode target: Java 17.

## Local development

From this folder (Windows: `gradlew.bat`):

| Task | Command |
|---|---|
| Build + unit tests | `./gradlew build` |
| Integration tests (Docker) | `./gradlew integrationTest` |
| Run | `DB_URL=jdbc:postgresql://localhost:15432/order_db DB_USER=... DB_PASSWORD=... ./gradlew bootRun` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 order-service -Image` |

| Endpoint | Purpose |
|---|---|
| `GET /actuator/health/liveness` | liveness probe |
| `GET /actuator/health/readiness` | readiness probe (includes the database) |
| `GET /actuator/prometheus` | metrics (`commerceflow_saga_stuck`, `commerceflow_messages_processed`) |
| `POST /v1/orders` | place an order (`Idempotency-Key` required); 202, then poll |
| `GET /v1/orders/{id}` | order with status `PENDING`, `CONFIRMED` or `REJECTED` |
| `GET /v1/orders?limit&cursor` | newest first, without personal data |

Port: `8082` (`PORT`). Configuration: `src/main/resources/application.yml` (environment
variables `DB_URL`, `DB_USER`, `DB_PASSWORD`, `PORT`, `FLYWAY_ENABLED`, `KAFKA_BROKERS`,
`SCHEMA_REGISTRY_URL`, `PRICING_URL`, `SAGA_STEP_TIMEOUT`, `SAGA_COMPENSATION_RETRY`, `SAGA_POLL_INTERVAL`).

## Integration

- Publishes: OrderCreated, OrderConfirmed, OrderRejected, OrderCancelled; commands ReserveInventory, ReleaseInventory, AuthorizePayment, VoidPayment
- Consumes: StockReserved, StockReservationFailed, StockReleased, PaymentAuthorized, PaymentFailed, PaymentVoided, PaymentRefunded, ShipmentCreated, ShipmentDispatched, ShipmentDelivered
- Redis: —

Contracts: `contracts/events/`. Event catalog: `docs/event-catalog/README.md`.
