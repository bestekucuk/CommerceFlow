# payment-service

Payments bounded context of CommerceFlow. Payment authorization, capture, void and refund through a provider adapter (provider not chosen, CF-016).

## Status

**MVP saga participant implemented** (see `CLAUDE.md`): AuthorizePayment / VoidPayment over
Kafka with a fake provider (ADR-0013), replies through the outbox. No HTTP API besides
health and metrics. **Refund on cancellation (CF-062, ADR-0016):** `OrderCancelled` on
`cf.order.events.v1` refunds the payment in full, exactly once, and writes `PaymentRefunded`
to the outbox in the same transaction. A real provider and capture are not implemented (CF-016).

### Refund on OrderCancelled

- `OrderEventListener` reads `cf.order.events.v1` (group `payment-service`); every type except
  `OrderCancelled` is skipped without decoding. The offset is committed after the transaction.
- One transaction: inbox row (`payment-service.order-cancelled`), payment row `FOR UPDATE`, provider
  refund with idempotency key `refund:<orderId>`, guarded `AUTHORIZED -> REFUNDED`, outbox row.
  Same event id: skipped by the inbox. New event id, parallel delivery: finds `REFUNDED`, changes
  nothing, publishes nothing. Crash after the provider refunded: the retry sends the same key.
- No payment, `VOIDED` or `DECLINED`: a contradiction, dead-lettered to
  `cf.order.events.v1.payment-service.dlt`. Never report a refund that did not happen.
- Corrupt messages (not Avro, truncated, Avro `InvalidNumberEncodingException`, key differing from
  `aggregateId`, no `eventType`, empty value) go to the dead-letter topic, also in the command
  listener. Everything else is retried with capped backoff and never skipped: an unreachable Schema
  Registry or database, a provider that is down or answers unexpectedly (provider exceptions), and
  any other unexpected error. A provider that permanently refuses (`Refund.Refused`) is dead-lettered
  like a contradicting payment. The provider call runs inside the transaction (fine for the fake
  provider); with a real provider (CF-016) authorize, void and refund move out of it: record the
  intent, call, record the result.
- After a refund `AuthorizePayment` answers `PaymentFailed` and `VoidPayment` answers
  `PaymentVoided` without changing anything.
- Migration `V4__refund.sql`: nullable refund columns, wider status CHECK, additive. After the first
  refund, the previous version cannot read status `REFUNDED`: fix forward.

## Stack

Kotlin 2.2, Spring Boot 4.0, Gradle Kotlin DSL (wrapper in this folder), Flyway,
PostgreSQL (`payment_db`), JUnit 5, ArchUnit, Testcontainers. Bytecode target: Java 17.

## Local development

From this folder (Windows: `gradlew.bat`):

| Task | Command |
|---|---|
| Build + unit tests | `./gradlew build` |
| Integration tests (Docker) | `./gradlew integrationTest` |
| Run | `DB_URL=jdbc:postgresql://localhost:15432/payment_db DB_USER=... DB_PASSWORD=... ./gradlew bootRun` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 payment-service -Image` |

| Endpoint | Purpose |
|---|---|
| `GET /actuator/health/liveness` | liveness probe |
| `GET /actuator/health/readiness` | readiness probe (includes the database) |
| `GET /actuator/prometheus` | metrics |

Port: `8084` (`PORT`). Configuration: `src/main/resources/application.yml` (environment
variables `DB_URL`, `DB_USER`, `DB_PASSWORD`, `PORT`, `FLYWAY_ENABLED`, `KAFKA_BROKERS`,
`SCHEMA_REGISTRY_URL`, `PAYMENT_PROVIDER` (`fake`, needs profile `local` or `test`)).

## Integration

- Publishes: PaymentAuthorized, PaymentFailed, PaymentVoided, PaymentRefunded
- Consumes: Commands AuthorizePayment, VoidPayment; OrderCancelled
- Redis: —

Contracts: `contracts/events/`. Event catalog: `docs/event-catalog/README.md`.
