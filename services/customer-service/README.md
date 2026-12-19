# customer-service

Customer bounded context of CommerceFlow. Customer profiles, addresses and contact preferences.

## Status

Profile and address book of the signed-in customer, registration on first sign-in, customer
events through the transactional outbox. Not built: contact preferences, erasure (CF-026).

## Design

- **Customer id = token subject**, the same id as `customerId` of an order. Every path is
  `/v1/customers/me`, so no request can name another customer (ADR-0015).
- **The e-mail comes only from the token.** The storefront calls `POST /v1/customers/me` after
  each sign-in: the first call registers, later ones take over a changed e-mail. A token issued
  earlier than the last one seen changes nothing.
- **Personal data:** events carry `customerId` and `email`, because notification needs an
  address. Name, phone and addresses never leave this service; only ids are logged.
- Known limit: the e-mail is **not verified** (`verifyEmail` is off in the local realm, there
  is no mail server). Before real mail is sent, turn verification on or send to verified
  addresses only.

## Stack

Kotlin 2.2, Spring Boot 4.0, Gradle Kotlin DSL (wrapper in this folder), Flyway,
PostgreSQL (`customer_db`), JUnit 5, ArchUnit, Testcontainers. Bytecode target: Java 17.

## Local development

From this folder (Windows: `gradlew.bat`):

| Task | Command |
|---|---|
| Build + unit tests | `./gradlew build` |
| Integration tests (Docker) | `./gradlew integrationTest` |
| Run | `DB_URL=jdbc:postgresql://localhost:15432/customer_db DB_USER=... DB_PASSWORD=... ./gradlew bootRun` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 customer-service -Image` |

| Endpoint | Purpose |
|---|---|
| `POST /v1/customers/me` | register, or follow a changed e-mail (repeatable) |
| `GET`, `PUT /v1/customers/me` | profile with addresses; change name and phone |
| `POST /v1/customers/me/addresses` | save an address (at most 20, first one is the default) |
| `PUT`, `DELETE /v1/customers/me/addresses/{id}` | change or remove an address |
| `GET /actuator/health/liveness` | liveness probe |
| `GET /actuator/health/readiness` | readiness probe (includes the database) |
| `GET /actuator/prometheus` | metrics |

Port: `8085` (`PORT`). Configuration: `src/main/resources/application.yml` (environment
variables `DB_URL`, `DB_USER`, `DB_PASSWORD`, `PORT`, `FLYWAY_ENABLED`, `SCHEMA_REGISTRY_URL`,
`OIDC_ISSUER`, `OIDC_JWKS_URL`). API contract: `contracts/openapi/customer-service.v1.yaml`.

## Integration

- Publishes: CustomerRegistered, CustomerContactChanged
- Consumes: —
- Redis: —

Contracts: `contracts/events/`. Event catalog: `docs/event-catalog/README.md`.
