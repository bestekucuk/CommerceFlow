# storefront-web — Claude Code guide

Read the root `CLAUDE.md` first. This folder is an independently built and deployed
frontend inside the CommerceFlow monorepo.

## Purpose

Customers. Browse and search catalog, product detail, cart, checkout, order history, account.

## Backend APIs used

product (catalog read model), pricing, customer, order services, over HTTP only. The app never talks to Kafka or databases, and never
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

**MVP screens (CF-073 browse, CF-074 checkout).** Product list with price and availability, product
detail, cart in `localStorage` (SKU + quantity only, ADR-0012), checkout that creates a pricing quote,
shows its total and places a guest order (idempotency key per attempt), and an order status page that polls
until CONFIRMED or REJECTED. The order calls use an assumed API in `src/services/api/orderApi.ts` (TODO
markers) until order-service publishes its contract. Unit tests with Vitest + Testing Library (fetch mocked).

See README.md for the proxy prefixes and configuration.
