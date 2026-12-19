# payment-service

Payments bounded context of CommerceFlow. Payment authorization, capture, void and refund through a provider adapter (provider not chosen, CF-016).

## Status

**MVP saga participant implemented** (see `CLAUDE.md`): AuthorizePayment / VoidPayment over
Kafka with a fake provider (ADR-0013), replies through the outbox. No HTTP API besides
health and metrics. Real provider, capture and refunds are not implemented (CF-016).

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
