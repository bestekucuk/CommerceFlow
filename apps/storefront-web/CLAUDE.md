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
until CONFIRMED, REJECTED or CANCELLED. API types are generated from `contracts/openapi`.

**Customer login (ADR-0014), optional.** `/account` offers sign-in and registration; Keycloak shows the
forms (Authorization Code + PKCE, `oidc-client-ts`). Tokens stay in memory, the session is restored silently
after a reload, and name and e-mail are filled in at checkout. Guest checkout works without Keycloak.
order-service validates the token: an order placed while signed in is visible to its owner only (ADR-0015).
After sign-in or session restore the app calls `POST /v1/customers/me` once in the background (failures are ignored).
`/account` edits name and phone and manages the address book (customer-service, CF-050); checkout prefills the
default saved address for signed-in customers and never overwrites typed values. `/orders` is the order history
(CF-075, `GET /v1/orders`, keyset "load more"). Guest checkout and browsing never depend on customer-service.
Unit tests with Vitest + Testing Library (fetch and the OIDC client are faked).

**Order cancellation (CF-062, ADR-0016).** The order status page offers "Cancel order" to guests with the link and to
the owner while the order is CONFIRMED, not dispatched and has no cancellation, and asks for confirmation. The
request is asynchronous: the page polls while it is REQUESTED (every 2 s for two minutes, then every 20 s), then shows
CANCELLED or that the parcel is already on its way. A refund is shown as done only once `refundedAt` is set; until then
the page polls for two minutes, reads once more and then offers to check again. Coming back to the tab reads again while
the order is waiting, and a failed refresh is reported. After a network or server error (except `order-busy`) the page
says that it does not know whether the request arrived. nginx allows `POST /api/order/v1/orders/{id}/cancellation` (POST only, UUID ids).

See README.md for the proxy prefixes and configuration.
