# admin-web — Claude Code guide

Read the root `CLAUDE.md` first. This folder is an independently built and deployed
frontend inside the CommerceFlow monorepo.

## Purpose

Staff (back office). Catalog management, pricing and promotions, inventory adjustments, order and shipment management.

## Backend APIs used

product, pricing, inventory, order, shipping, customer services, over HTTP only. The app never talks to Kafka or databases, and never
imports code from `services/` or the other app.

## Independence

Own `package.json` and lockfile in this folder. API types are generated from
`contracts/openapi/`, not shared with the other app.

## Layout

```
src/
  app/          App root, routing and providers (later)
  features/     one folder per feature
  components/   app-local UI components (AppShell)
  services/     configuration and API clients (services/api; types generated from contracts/openapi)
  lib/          pure helpers (money formatting)
  hooks/        app-local hooks
  types/        shared TypeScript types for this app
tests/
  unit/         Vitest + React Testing Library
  e2e/          Playwright (app-local; cross-app journeys: tests/e2e at repo root)
vite.config.ts, playwright.config.ts, tsconfig.json (strict)
Dockerfile, nginx.conf   static build served by nginx (healthz/readyz)
```

## Rules

- TypeScript `strict` mode. No `any` in API types.
- Every backend call goes through `src/services/`, so Pact tests cover it.
- Propagate W3C `traceparent` on API requests (OpenTelemetry web SDK).
- Run type check, unit tests and relevant Playwright tests before reporting that
  something works.

## Status

**MVP screens (CF-066, without login).** Product list (cursor pages; the list endpoint is an assumed
shape until product-service publishes it), create product with SKUs (react-hook-form + zod), and per SKU:
set price (PUT with If-Match; 412/428 show a re-read prompt) and record on-hand stock (PUT with If-Match;
409 stock-below-reserved explained). Unit tests with Vitest + Testing Library (fetch mocked).

See README.md for the proxy prefixes and configuration.

**Staff login (ADR-0015).** Keycloak, Authorization Code + PKCE, tokens in memory. Pages and editors follow the
roles `catalog-admin`, `pricing-admin`, `inventory-admin`, `order-admin` (orders: read and cancel); the services enforce them. Interim until the BFF (CF-024).
Accounts: `infrastructure/scripts/create-staff-user.ps1`. Settings: `VITE_OIDC_AUTHORITY`, `VITE_OIDC_CLIENT_ID`,
and `OIDC_ORIGIN` for the container's Content-Security-Policy.

**Order cancellation (CF-062).** The order detail page cancels a confirmed order that has not been dispatched (ADR-0016)
and polls for the decision and the refund. For orders nginx forwards only the two reads and `POST /v1/orders/{uuid}/cancellation`.
