# notification-service

Notification bounded context of CommerceFlow. It sends e-mail about the life of an order
(CF-063).

## Status

Implemented: event consumers, recipient projections, sender with retries, plain-text
templates, metrics. It runs in the Compose profile `apps` with Mailpit as the mail catcher:
http://localhost:8025 shows the mails. Guest orders get no mail (see below).

## Stack

Go 1.26, pgx v5, franz-go, Avro (iskorotkov), `github.com/wneessen/go-mail`, `log/slog`,
OpenTelemetry, Prometheus; Testcontainers for PostgreSQL, Kafka and Mailpit.

## Mails

| Event | Mail |
|---|---|
| OrderConfirmed | Order confirmed: items and total |
| OrderRejected | Order could not be completed, with the reason in words |
| OrderCancelled | Order cancelled; a refund follows |
| PaymentRefunded | Refund issued: amount |
| ShipmentDispatched | On its way: carrier and tracking number |
| ShipmentDelivered | Delivered |

`CustomerRegistered`, `CustomerContactChanged` and `OrderCreated` only fill the recipient
projections; `OrderConfirmed` also records its customer in case `OrderCreated` is missing.
An event is handled only on its own topic; every other record is skipped. Mails carry a short order
reference, never the full id or a link (ADR-0016).

## How it works

```
Kafka -> consumer -> one transaction: inbox + projection or PENDING notification -> offset commit
notification table -> sender: claim (SKIP LOCKED, 2 min lease) -> SMTP -> record the result
```

- The consumer never talks to SMTP, so a mail problem cannot block a partition.
- The recipient is looked up when the mail is sent; the notification stores no address.
- At most one notification per event and channel. **Sending is at-least-once:** if the
  process or the database fails after SMTP accepted a mail, it is sent again after the
  lease, with the same `Message-ID` (`<notification id>@<sender domain>`). A server that
  answers slowly after `DATA` can make this happen more than once for one mail: each timed
  out attempt may still be delivered. Revisit before connecting a real provider.
- There is **no order between mails**: while one is waiting for a retry, later mails of the
  same order are sent.
- Transient failures (network, timeout, 4xx, and any failure before the mail transaction,
  such as greeting, TLS or login, and a refused sender at `MAIL FROM`) are retried after
  30 s, doubled up to 4 h, at most 12 attempts (about 12 hours). A 5xx at `RCPT` or `DATA`
  or an unusable address fails at once.
- Events from before the activation time (set when migration 000002 runs) or older than
  72 hours update the projections but send nothing (outcomes `before_activation` and
  `expired_on_arrival`). An event dated more than 5 minutes ahead is dead-lettered.

| Status | Meaning |
|---|---|
| `PENDING` | waiting for its recipient, for a retry or for the sender |
| `SENT` | accepted by the SMTP server |
| `FAILED` | rejected, unusable address or attempts used up (ERROR log) |
| `EXPIRED` | not sent within 72 hours of the event |
| `NO_RECIPIENT` | the order has no customer account (guest checkout) |

Guest addresses are not in any event yet (the owner has to decide). Adding them means one
route for the contact, one column in `order_ref`, and the two recipient expressions in
`internal/infrastructure/postgres/queue.go` (with a grace period there, as the contact
arrives on another topic than the order).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | `notification_db` |
| `KAFKA_BROKERS` | required | comma-separated `host:port` |
| `SCHEMA_REGISTRY_URL` | required | writer schemas of the consumed events |
| `SMTP_ADDR` | required | `host:port` |
| `SMTP_FROM` | `CommerceFlow <no-reply@commerceflow.local>` | sender |
| `APP_ENV` | empty | `local` or `test` allow plaintext SMTP |
| `SMTP_TLS` | `none` if local or test, else `starttls` | `starttls` is mandatory TLS; `none` is refused outside local and test |
| `HTTP_ADDR` | `:8088` | |
| `SHUTDOWN_TIMEOUT` | `20s` | a claimed mail gets at most 3/4 of it (up to 15 s) to send and 1/5 (up to 5 s) to record; Compose allows 30 s |
| `LOG_LEVEL` | `info` | |

SMTP login is not implemented; a real mail provider will need it.

## Operation

| Endpoint | Purpose |
|---|---|
| `GET /healthz` | liveness |
| `GET /readyz` | database and consumer. An SMTP outage does **not** make the service unready |
| `GET /metrics` | Prometheus |

Metrics: `commerceflow_messages_processed_total`, `commerceflow_message_processing_seconds`,
`commerceflow_message_retries_total`, `commerceflow_notification_attempts_total{type,result}`,
`commerceflow_notifications_finished_total{type,status}`,
`commerceflow_notifications_due` (recipient known, unsent),
`commerceflow_notifications_waiting_for_recipient`,
`commerceflow_notification_oldest_due_age_seconds`. A growing age or due count means SMTP is
not accepting mail.

**Resend a failed or expired mail** (after fixing the cause; the recipient is looked up
again):

```sql
UPDATE notification
SET status = 'PENDING', attempts = 0, last_error = NULL, finished_at = NULL,
    next_attempt_at = now(), expires_at = now() + interval '24 hours'
WHERE id = '<notification id>' AND status IN ('FAILED', 'EXPIRED');
```

**Dead letters:** `<topic>.notification-service.dlt`, with the cause in `dlt-error` (values
are never quoted there).

**Rebuild the projections** (`customer_contact`, `order_ref`) from what the topics still
hold: stop the service, run

```sql
DELETE FROM inbox WHERE consumer = 'notification-service';
```

reset the group's offsets, and start it again:

```sh
docker compose stop notification-service
docker compose exec kafka /opt/kafka/bin/kafka-consumer-groups.sh --bootstrap-server kafka:29092 \
  --group notification-service --reset-offsets --to-earliest --all-topics --execute
docker compose start notification-service
```

The activation time stays, and a mail that already has its row is not created again. The
down migration of 000002 removes the inbox rows as well; running it up again sets a new
activation time. Both are for local use.

**Retention** (hourly): finished notifications and inbox rows 30 days, `order_ref` 90 days.
`customer_contact` is kept until an erasure event exists.

**Personal data:** addresses are only in `customer_contact`. They never reach logs, spans,
metrics, `last_error` or added Kafka headers. A dead-lettered customer event keeps its
original payload, address included, for the dead-letter topic's retention.

## Migrations and first deployment

`migrations/` (golang-migrate format), applied by a migration job, not by the service.
**Running 000002 sets the activation time:** run it only together with the release of the
service.

`cf.customer.events.v1` keeps 7 days, so customers registered longer ago are unknown until
their address changes. Compare the number of customers with the rows in `customer_contact`.

## Local development

From this folder (needs Go; without Go, use
`powershell -File scripts/test-service.ps1 notification-service` from the repo root):

| Task | Command |
|---|---|
| Lint | `make lint` |
| Unit tests | `make test` |
| Integration tests (Docker) | `make integration` |
| Build | `make build` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 notification-service -Image` |

## Integration

- Publishes: nothing (no outbox, no connector).
- Consumes (group `notification-service`): `cf.customer.events.v1`, `cf.order.events.v1`,
  `cf.payment.events.v1`, `cf.shipment.events.v1`.
- Contracts: `contracts/events/`. Event catalog: `docs/event-catalog/README.md`.
