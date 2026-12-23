# 0018. The public demo runs on one server with Docker Compose

- Status: Accepted (2026-12-24; the project owner had the site deployed this way)
- Date: 2026-12-23
- Deciders: project owner (public demo, no budget, 2026-12-23), commerce-architect
- Affected areas: `infrastructure/production`, `docker-compose.yml`, web app Dockerfiles

## Context

The project owner wants the project on the internet and has no budget for hosting. The planned
Kubernetes target (`docs/architecture/deployment-architecture.md`, ADR-0011) needs a cluster and
managed data stores, which cost money every month and which one demo site does not need. Free
servers exist mostly as single ARM machines with about 12 GB memory.

## Decision

- The public site is a **demo**. It runs on **one server** from the same `docker-compose.yml` as
  local development plus the overlay `infrastructure/production/compose.yaml`.
- Only Caddy is public. It gets the certificates and serves three names: the store, `admin.` and
  `auth.`. On `auth.` only the realm `commerceflow` and the theme files are reachable.
- Keycloak runs in production mode with its own database in the shared PostgreSQL.
- Every container has a memory limit; the monitoring stack is off by default.
- `deploy.sh` installs and updates. Passwords are generated on the server and never leave it.
- **Exception to ADR-0013:** the fake payment provider and the fake carrier run on this site, with
  the settings that mark an environment as local. The store shows on every page that nothing is
  charged or shipped (`VITE_DEMO_STORE`). A site that sells must not use this overlay.
- Order mails go to the mail catcher on the server, not to real addresses: registration does not
  verify them, so real mail could be used to annoy strangers.

## Alternatives considered

- **Kubernetes with Helm** — the target for real operation, but not free and much more to operate.
- **Hosting from the owner's computer through a tunnel** — free, but the site would be up only while
  that computer runs, and its memory is already too small.
- **Free tiers of app platforms** — too little memory for Kafka, Connect, Keycloak and eight services.

## Consequences

- The site costs nothing on a free server; the same files work on a paid one.
- No high availability, and services are no longer released independently on this site: `deploy.sh`
  updates all of them. ADR-0011 stays the rule for a real environment.
- CF-004, CF-019 and CF-081 to CF-083 are not needed for the demo. They stay open for a real shop.
- Follow-up: a request limit for registration, verified e-mail addresses and a payment provider (CF-016) before real use.
