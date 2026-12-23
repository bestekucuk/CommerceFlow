# notification-service — Claude Code guide

Read the root `CLAUDE.md` first. This folder is one independently deployable service
inside the CommerceFlow monorepo.

## Bounded context: Notification

Notification templates, channel delivery (email first) and delivery log.

This service is the only owner of its database `notification_db`. No other service reads it, and
this service reads no other service's database.

## Independence

- Build: its own Go module and Makefile, run from this folder (`make build test`). Nothing outside this folder is compiled into it except code generated
  from `contracts/`.
- Never import, reference or copy code from another folder under `services/` or
  `apps/`. If you need behaviour from another context, use its events or API.
- Its own tests must pass when run from this folder alone.

## Messaging

- Publishes: nothing.
- Consumes (through the inbox, idempotently): CustomerRegistered, CustomerContactChanged, OrderCreated, OrderConfirmed, OrderRejected, OrderCancelled, PaymentRefunded, ShipmentDispatched, ShipmentDelivered. PaymentFailed and every other type on those topics is skipped (OrderRejected covers a failed payment).
- Never define event schemas here; change `contracts/events/` instead.

## Layout (Clean Architecture)

```
cmd/notification-service/main.go   composition root: consumer, sender, housekeeping, HTTP, shutdown
internal/domain/                   mail types, money, address parsing, redaction, retry (stdlib only)
internal/application/              Ingest (event -> pending mail), Sender, ports
internal/infrastructure/           config, logging, telemetry, metrics, postgres, kafka, smtp (+ templates)
internal/transport/http/           health, readiness, metrics
internal/testsupport/              messages from the real contracts, scripted SMTP server, TCP proxy
migrations/                        golang-migrate SQL (000001 inbox, 000002 notification)
tests/integration/                 PostgreSQL, Kafka, Mailpit (build tag "integration")
```

Build: `make lint test build`; integration: `make integration`. Follow the
`golang-development` and `clean-architecture` skills; `infrastructure`/`transport` here are
what the skills call `adapters`.

## Rules

- `domain` has no framework, database or Kafka imports.
- Inbox insert + projection or notification row in one transaction; offsets after it commits.
- The consumer never talks to SMTP. Sending is at-least-once from the notification table.
- **No address, mail body or raw SMTP reply** in logs, spans, metrics, `last_error` or
  `dlt-error`. Errors from libraries and the database may quote values: pass on a class or
  code, and use `domain.Redact` for anything else.
- The recipient is resolved only in `internal/infrastructure/postgres/queue.go`, at send
  time; a notification row never stores an address.
- No event text in a mail header; no full order id or order link in a mail.
- Migration 000002 sets the activation time when it runs.
- Integration tests run in parallel: each takes its own database, topics and group
  (`newEnv`, `consumer()`). Poll for conditions; never sleep to wait for a result.
- Run the build and tests before reporting that something works.

## Status

Consumer, sender and tests implemented (CF-063 steps 3 and 4). In the Compose profile
`apps` with Mailpit: http://localhost:8025 shows the mails. Guest
contacts wait for a decision on personal data in Kafka.
