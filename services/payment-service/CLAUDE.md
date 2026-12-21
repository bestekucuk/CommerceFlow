# payment-service — Claude Code guide

Read the root `CLAUDE.md` first. This folder is one independently deployable service
inside the CommerceFlow monorepo.

## Bounded context: Payments

Payment authorization, capture, void and refund through a provider adapter (provider not chosen, CF-016).

This service is the only owner of its database `payment_db`. No other service reads it, and
this service reads no other service's database.

## Independence

- Build: its own Gradle Kotlin DSL build with wrapper, run from this folder (`./gradlew build`). Nothing outside this folder is compiled into it except code generated
  from `contracts/`.
- Never import, reference or copy code from another folder under `services/` or
  `apps/`. If you need behaviour from another context, use its events or API.
- Its own tests must pass when run from this folder alone.

## Messaging

- Publishes (through the transactional outbox + Debezium): PaymentAuthorized, PaymentFailed, PaymentVoided, PaymentRefunded
- Consumes (through the inbox, idempotently): Commands AuthorizePayment, VoidPayment; OrderCancelled (only this type from cf.order.events.v1)
- Never define event schemas here; change `contracts/events/` instead.

## Layout (Clean Architecture)

```
src/main/kotlin/com/commerceflow/payments/
  PaymentServiceApplication.kt   Spring Boot entry point
  domain/          aggregates, value objects, domain events, repository ports (no Spring)
  application/     use cases and ports; transaction boundaries
  infrastructure/  persistence, outbox writer, Kafka, HTTP clients, Spring config
  presentation/    REST controllers, DTOs, problem details
src/main/resources/application.yml
src/main/resources/db/migration/   Flyway (V1 = outbox, inbox; V2 = payment; V3 = void marker; V4 = refund)
src/test/kotlin/com/commerceflow/payments/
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

Implemented (MVP, ADR-0013): saga participant for `AuthorizePayment` / `VoidPayment` on
`cf.payment.commands.v1` (Spring Kafka, ack after the transaction, inbox in the same
transaction, DLT `cf.payment.commands.v1.payment-service.dlt` for permanent errors, capped
backoff retries otherwise). One payment per order; a retried command repeats the answer;
replies PaymentAuthorized / PaymentFailed / PaymentVoided through the outbox (Avro, writer
schema pinned to the generated classes). Provider: `FakePaymentProvider` only (≤ 10 000.00
approved, above declined), refused outside the `local`/`test` profiles.
Tests: use cases (unit), ArchUnit, Testcontainers (PostgreSQL + Kafka + mock registry), live
E2E in `tests/integration`.
Refunds (CF-062, ADR-0016): `OrderEventListener` consumes `OrderCancelled` from `cf.order.events.v1`
(other types skipped), `OrderCancellations` refunds once: inbox + payment row lock + guarded
AUTHORIZED -> REFUNDED + provider key `refund:<orderId>` + PaymentRefunded in the outbox, one
transaction. No payment / VOIDED / DECLINED -> DLT `cf.order.events.v1.payment-service.dlt`.
`MessageDecoding` is shared by both listeners; corrupt Avro (incl. InvalidNumberEncodingException)
goes to the DLT. Registry/IO outages, provider exceptions and any other unexpected error are retried with backoff; a permanent provider refusal (`Refund.Refused`) goes to the DLT. As for authorize/void, the provider call runs inside the transaction; with a real provider (CF-016) refund moves out too: record the intent, call, record the result. Tests: `OrderCancelledIT` waits on
conditions and reads topics by assigned partitions, never by group or sleeps.
Not yet: real provider (CF-016), capture, HTTP API.
