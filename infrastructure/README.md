# Local infrastructure

Status: **implemented for local development** (single node, Docker Compose). Not a
production design: see `docs/architecture/deployment-architecture.md` for the target.
What has actually been verified on a machine is recorded in
[Verification log](#verification-log).

## Components

| Component | Image | Host port (127.0.0.1 only) | Purpose |
|---|---|---|---|
| postgres | `postgres:16.4-alpine` | 15432 (`CF_POSTGRES_HOST_PORT`) | 8 service databases, logical replication for Debezium |
| kafka | `apache/kafka:3.8.0` (KRaft, 1 node) | 9092 (`localhost:9092`); containers use `kafka:29092` | event backbone |
| kafka-init | `apache/kafka:3.8.0` (one-shot) | — | creates topics from `kafka/topics.csv` |
| schema-registry | `confluentinc/cp-schema-registry:7.7.1` | 8090 | Avro schemas, default compatibility BACKWARD |
| connect | `quay.io/debezium/connect:2.7.3.Final` | 8093 | Kafka Connect + Debezium PostgreSQL connector |
| kafka-ui | `provectuslabs/kafka-ui:v0.7.2` | 8095 | browse topics, groups, schemas, connectors |
| redis | `redis:7.4-alpine` | 16379 (`CF_REDIS_HOST_PORT`) | caches; ACL user per owning service |
| otel-collector | `otel/opentelemetry-collector-contrib:0.111.0` | 4317 (gRPC), 4318 (HTTP), 13133 (health) | telemetry intake |
| prometheus | `prom/prometheus:v2.54.1` | 9090 | metrics |
| grafana | `grafana/grafana:11.2.2` | 3000 | dashboards (folder "CommerceFlow") |
| loki | `grafana/loki:3.2.0` | 3100 | logs |
| tempo | `grafana/tempo:2.6.0` | 3200 | traces |
| keycloak | `quay.io/keycloak/keycloak:26.8.2` (dev mode, H2 in a volume) | 8180 | customer login for storefront-web (ADR-0014) |
| keycloak-init | same image (one-shot) | — | gives a new `keycloak-data` volume to Keycloak's user |
| mailpit (profile `apps`) | `axllent/mailpit:v1.35.1` | 8025 (web UI); SMTP 1025 inside the network only | catches every mail of notification-service (CF-063) |
| notification-service (profile `apps`) | built from `services/notification-service` | 8088 (health, metrics) | e-mail about the life of an order |
| postgres-exporter, kafka-exporter, redis-exporter | pinned versions in `docker-compose.yml` | — | metrics for dashboards |

Application services, both web apps and Mailpit run in the profile `apps`.

## Quick start

```bash
powershell -File infrastructure/scripts/up.ps1                 # creates .env on first run, waits for health
powershell -File infrastructure/scripts/health.ps1             # full check table
powershell -File infrastructure/scripts/migrate.ps1 -All       # each service's own migrations + CDC grants
powershell -File infrastructure/scripts/register-schemas.ps1   # event schemas, needed before the services write
powershell -File infrastructure/scripts/register-connectors.ps1   # before the services: outbox rows written earlier are not relayed
docker compose --profile apps up -d --build --wait             # services, admin-web, storefront-web
powershell -File infrastructure/scripts/verify-cdc.ps1 -Service product
powershell -File infrastructure/scripts/down.ps1               # keeps volumes
```

With `make`: `make -C infrastructure up|health|migrate|connectors|verify-cdc|down`.

| UI | URL | Login |
|---|---|---|
| Store | http://localhost:7174 | optional: create an account with **Sign in** |
| Back office | http://localhost:7173 | a staff account (`create-staff-user.ps1`, see Keycloak below) |
| Keycloak admin | http://localhost:8180/admin | `KEYCLOAK_ADMIN_USER` / `KEYCLOAK_ADMIN_PASSWORD` from `.env` |
| Grafana | http://localhost:3000 | `GRAFANA_ADMIN_USER` / `GRAFANA_ADMIN_PASSWORD` from `.env` |
| Kafka UI | http://localhost:8095 | none (local only) |
| Prometheus | http://localhost:9090 | none |
| Mailpit (caught mails) | http://localhost:8025 | none (local only) |

## notification-service and Mailpit

notification-service sends e-mail about orders of signed-in customers (guests get none) to
Mailpit. Nothing is delivered outside the machine. Mailpit keeps at most 500 mails and has no
volume: recreating the container deletes them.

### Start order

Migration `000002` stores the **activation time**: events older than it never create a mail.
Run it only together with the release of the service, not ahead of time. `migrate.ps1 -All`
(quick start) includes it, so start the apps right after. To add the service to a stack that
is already running:

```bash
docker compose run --rm kafka-init                                   # topics and retention
powershell -File infrastructure/scripts/register-schemas.ps1         # if the schemas are not registered yet
powershell -File infrastructure/scripts/migrate.ps1 -Service notification
docker compose --profile apps up -d --build --wait mailpit notification-service
docker compose restart prometheus                                    # reads the new scrape job
```

It publishes nothing, so it has no connector. It reads its topics from the start to collect
contacts; `cf.customer.events.v1` keeps 7 days, so customers registered earlier are unknown
until their address changes.

### When SMTP is down

The service stays running and ready (`/readyz` is database + consumer): it keeps consuming and
stores the mails as `PENDING`. Failed sends are retried after 30 s, doubled up to 4 h, at most
12 attempts (about 12 hours), then the mail is `FAILED`; a mail not sent within 72 hours of its
event is `EXPIRED`. Watch `commerceflow_notifications_due` and
`commerceflow_notification_oldest_due_age_seconds`. Resending is a manual SQL reset
(`services/notification-service/README.md`).

```bash
docker compose stop mailpit      # try it: orders still go through, mails wait
docker compose start mailpit
```

## Credentials

- `.env.example` (committed) lists every variable with **local-only** values; `up.ps1` copies
  it to `.env` (gitignored) and later adds variables that are new in it. Nothing in compose files, scripts or connector configs contains a
  password; connector files use `${env:<NAME>}` resolved inside Connect.
- PostgreSQL: superuser for bootstrap only; per service **three roles**
  (`<svc>_migrator` DDL/owner, `<svc>_service` DML, `<svc>_cdc` replication for publishers),
  plus `monitoring` (pg_monitor) for the exporter. `CONNECT` on each database is revoked from
  `PUBLIC`, so no service role can open another service's database (checked by `health.ps1`).
- Connect receives only the 7 CDC passwords. Redis: `default` user disabled; users
  `product-service` (`product:*`), `pricing-service` (`pricing:*`), `monitoring` (read-only
  server commands).
- Scripts pass database passwords to `docker compose exec` as `-e PGPASSWORD=…`; they are
  visible in the local process list while the command runs. Acceptable for local
  development only.

## PostgreSQL and Debezium

### WAL

PostgreSQL runs with `wal_level=logical`, so the WAL contains enough information for
logical decoding. `max_replication_slots=16` and `max_wal_senders=16` leave room for 7
connectors. `max_slot_wal_keep_size=2GB` caps how much WAL a stalled slot may retain; beyond
that the slot is **invalidated** (`wal_status = lost`) instead of filling the disk.

### Publications

`postgres/post-migrate.sql` creates `cf_<svc>_outbox` **for the `outbox` table only**,
after the service's own migration created it. Debezium never sees business tables
(`publication.autocreate.mode=disabled`).

### Replication slots

One slot per connector: `cf_<svc>_slot`, created by Debezium on first start. A slot
remembers the last LSN the connector confirmed; PostgreSQL keeps all WAL after it. While a
connector is stopped, slot lag grows (dashboard "PostgreSQL health"). Dropping a slot loses
the CDC position and is a manual, user-approved step (the Claude guard hook denies
`pg_drop_replication_slot`).

### Connector configuration

`debezium/connectors/<svc>-outbox.json` (7 files, one per publishing service; notification
publishes nothing):

| Setting | Value | Why |
|---|---|---|
| `plugin.name` | `pgoutput` | built into PostgreSQL |
| `slot.name` / `publication.name` | `cf_<svc>_slot` / `cf_<svc>_outbox` | one each per service |
| `snapshot.mode` | `no_data` | the outbox needs no initial snapshot |
| `skipped.operations` | `u,d,t` | the outbox is insert-only; cleanup deletes are ignored |
| `transforms` | `io.debezium.transforms.outbox.EventRouter` | outbox row → event |
| `route.by.field` / replacement | `topic` / `${routedByValue}` | the row chooses its topic |
| `table.field.event.key` | `aggregate_id` | Kafka key → per-aggregate ordering |
| additional placement | `type→eventType`, `trace_parent→traceparent`, `aggregate_type→aggregateType` headers; `id` header from `outbox.id` | consumer dedupe and tracing |
| `value.converter` | `io.debezium.converters.BinaryDataConverter` | the service's Avro bytes pass through unchanged (`ByteArrayConverter` failed with `bytea` → `ByteBuffer`, found in the first real run) |

`register-connectors.ps1` PUTs each file (create or update) and skips services whose
publication does not exist yet.

### Offset storage

Kafka Connect runs in distributed mode with internal topics `_connect-configs`,
`_connect-offsets` (source offsets = last LSN processed per connector) and
`_connect-status`, replication factor 1. Connector configs therefore survive Connect
restarts as long as the Kafka volume exists.

### Recovery behaviour

| Situation | What happens |
|---|---|
| Connect restarts | Resumes from the offset in `_connect-offsets`; rows after the last committed offset are re-published → **duplicates possible**; consumers dedupe by `id` (inbox) |
| Kafka down | Connector task retries/fails; WAL is retained by the slot; restart the task (`POST /connectors/<n>/tasks/0/restart`) after Kafka is back |
| Connector stopped for long | Slot lag grows up to 2 GB, then the slot is lost; recovery = recreate slot and re-publish rows still in the outbox (manual) |
| Kafka volume deleted | Connect loses offsets and configs; re-register connectors; the slot position on PostgreSQL still decides what is streamed next |
| PostgreSQL volume deleted | Databases, roles and slots are recreated by the init script on next start; run `migrate.ps1` and `register-connectors.ps1` again |

### Local deviations from the target design

- **No heartbeat.** All databases share one PostgreSQL instance, so an idle database's slot
  retains WAL produced by the others. The target design uses Debezium heartbeats with an
  action query; locally the 2 GB cap is the safety net. If a slot is lost locally, recreate
  it (re-run `register-connectors.ps1` after dropping the connector and slot).
- Topics are pre-created (`kafka-init`); Connect cannot create topics, so an outbox row with
  an undeclared topic fails the connector task — on purpose.

## Kafka

| Item | Local setting |
|---|---|
| Naming | `cf.<aggregate>.events.v<major>`, `cf.<aggregate>.commands.v<major>`, DLT `<topic>.<consumer>.dlt` (`docs/event-catalog/event-naming-conventions.md`) |
| Topics | `kafka/topics.csv`: 9 event/command topics (3 partitions), 14 dead-letter topics (1 partition), `cf.cdc-check.v1` (CDC verification, 1 h retention) |
| Retention | events 7 days (order 14), commands 3 days, DLT 30 days — proposed defaults from `docs/architecture/data-retention-policy.md`. Exception: `cf.customer.events.v1.notification-service.dlt` 7 days, because it holds e-mail addresses |
| Replication | factor 1 everywhere; `min.insync.replicas=1` |
| Auto topic creation | disabled |
| Consumer groups | group id = service name; expected subscriptions in `kafka/consumer-groups.csv`. Groups appear when a consumer connects (none run yet) |
| Health | broker health check (`kafka-broker-api-versions`), `kafka-init` exit code, `health.ps1` topic check |

Re-apply topics after editing the CSV: `docker compose run --rm kafka-init` (creates missing
topics, updates retention; it never deletes topics or reduces partitions).

### Single-node limitations

- No replication: losing the volume loses all events; a broker restart makes everything
  unavailable until it is back.
- Acks and ISR settings cannot reproduce production durability behaviour.
- Partition counts are local choices for testing parallel consumers, not capacity targets.
- KRaft controller and broker share one process.

## Monitoring

Dashboards (`monitoring/grafana/dashboards`, provisioned read-only):

| Dashboard | Shows |
|---|---|
| Infrastructure health | scrape targets up, PostgreSQL/Kafka/Redis reachability, collector intake |
| Kafka health | brokers, topics, under-replicated/leaderless partitions, message rates, DLT growth |
| Consumer lag | lag by group, by topic, per partition; group members |
| PostgreSQL health | up, databases, slots active, slot lag in bytes, size, transactions, connections |

Panels colour only up/down; there are no SLO thresholds (none are defined, CF-025).
Collector pipeline: traces → Tempo, metrics → Prometheus (scrape `otel-collector:8889`),
logs → Loki (OTLP). Grafana datasources link traces ↔ logs.

## Known limitations

- Local only: no TLS, no authentication on Kafka, Kafka UI or Prometheus (bound to
  127.0.0.1).
- Tempo stores traces inside the container (lost on restart); Loki and Prometheus keep 7
  days.
- Debezium Connect metrics (JMX) are not scraped yet; connector state is checked by
  `health.ps1` and visible in Kafka UI.
- Schema Registry has no schemas until CF-002.
- Application services do not run their migrations; they are applied with `migrate.ps1` using
  the same migration files as the services.

## Keycloak (customer login)

- Realm file: `keycloak/realm-commerceflow.json`, imported only when the realm does not exist.
  `keycloak-apply.ps1` brings an existing realm up to date and keeps the accounts. Theme: `keycloak/themes/commerceflow`.
- Issuer `http://localhost:8180/realms/commerceflow`, clients `storefront-web` and `admin-web`
  (public, PKCE).
- No users are shipped. Customers register in the store; staff accounts:

```bash
powershell -File infrastructure/scripts/keycloak-apply.ps1                              # only when the realm is older than the file
powershell -File infrastructure/scripts/create-staff-user.ps1 -Email staff@example.com  # prints a one-time password
```
- If the stack needs more memory than Docker has (about 6 GB with everything running), start
  without Grafana, Loki and Tempo first.

## Verification log

Filled in after each verified run on a real machine (date, Docker version, results).

### 2026-12-18 — Windows 10, Docker Desktop (Engine 29.9.3)

| Check | Result |
|---|---|
| `run-e2e.ps1` | 4/4 PASS, incl. the order saga: confirmed (one trace across order, inventory, payment), declined, out of stock |
| Keycloak on an empty volume | healthy; without PKCE, with a foreign redirect URI, with a short password and with the password grant: refused; token has issuer, audiences `order-service`/`customer-service`, role `customer`, 5 min lifetime |
| Browser, admin-web | product created, price and stock saved; stock item created by the ProductCreated event |
| Browser, storefront-web | register, sign in, session kept after reload, checkout filled in, order CONFIRMED, stock 5 → 4, sign out; no token in browser storage |

### 2026-11-12 — Windows 10, Docker Desktop (Engine 29.9.3)

| Check | Result |
|---|---|
| `up.ps1` | all 15 containers running; `kafka-init` exit 0 (22 topics created, 2 updated) |
| `health.ps1` | **All infrastructure checks passed**: 8/8 databases, 23/23 roles, cross-database isolation, `wal_level=logical`, 24/24 topics, auto topic creation off, Redis default user disabled, 9/9 Prometheus targets, all HTTP health endpoints |
| `register-schemas.ps1` | `cf.product.events.v1-…ProductCreated` registered (id 1, BACKWARD); `-CheckOnly` → compatible |
| `migrate.ps1 -Service product / inventory` | Flyway V1+V2 and golang-migrate 000001+000002 applied with migrator roles; publications created |
| `verify-cdc.ps1 -Service product` | **first run failed**: connector task FAILED, `ByteArrayConverter is not compatible with ... HeapByteBuffer`. Fixed by `io.debezium.converters.BinaryDataConverter` in all 7 connectors. **Second run passed**: key, `id`/`eventType`/`traceparent` headers and payload bytes match the outbox row. The row written while the task was failed was delivered after the fix (topic offset 2, both rows present) — no loss |
| E2E `tests/integration/run-e2e.ps1` | **PASS** (13.1 s): HTTP → product-service → outbox → Debezium → `cf.product.events.v1` → inventory-service; same correlation id and trace id in both services' JSON logs; one trace with both services in Tempo |
| Consumer restart | inventory stopped gracefully, product created while down, processed after restart; no duplicate re-processing |

Issues found and fixed during this run: corrupted images after a full disk (re-pulled),
host port clashes with another local stack (Postgres/Redis host ports now 15432/16379),
`ADD --chmod` making `/otel` untraversable in the product image, and a `/dev/tcp`
health check that dash does not support (now `curl`).
