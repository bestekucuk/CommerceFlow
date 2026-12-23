# storefront-web

CommerceFlow web application for: Customers.

Browse and search catalog, product detail, cart, checkout, order history, account.

## Status

**MVP screens (CF-073 browse, CF-074 checkout).** Product list with price and availability, product
detail, cart in `localStorage` (SKU + quantity only, ADR-0012), checkout that creates a pricing quote,
shows its total and places a guest order (idempotency key per attempt), and an order status page that polls
until CONFIRMED, REJECTED or CANCELLED. API types are generated from `contracts/openapi`.

**Customer login (ADR-0014), optional.** `/account` offers sign-in and registration; Keycloak shows the
forms (Authorization Code + PKCE, `oidc-client-ts`). Tokens stay in memory, the session is restored silently
after a reload, and name and e-mail are filled in at checkout. Guest checkout works without Keycloak.
order-service validates the token: an order placed while signed in is visible to its owner only (ADR-0015).
After sign-in the app registers the customer in customer-service in the background (failures are ignored).
`/account` edits name and phone and manages the address book (CF-050); checkout prefills the default saved
address and never overwrites typed values; `/orders` is the order history with "load more" (CF-075).
Guest checkout and browsing do not depend on customer-service.
Unit tests with Vitest + Testing Library (fetch and the OIDC client are faked).

**Order cancellation (CF-062, ADR-0016).** The order status page offers "Cancel order" to guests with the link and to
the owner while the order is CONFIRMED, not dispatched and has no cancellation, and asks for confirmation. The
request is asynchronous: the page polls while it is REQUESTED (every 2 s for two minutes, then every 20 s), then shows
CANCELLED or that the parcel is already on its way. A refund is shown as done only once `refundedAt` is set; until then
the page polls for two minutes, reads once more and then offers to check again. Coming back to the tab reads again while
the order is waiting, and a failed refresh is reported. After a network or server error (except `order-busy`) the page
says that it does not know whether the request arrived. nginx allows `POST /api/order/v1/orders/{id}/cancellation` (POST only, UUID ids).

## Local development

From this folder:

| Task | Command |
|---|---|
| Install | `npm ci` |
| Dev server | `npm run dev` → http://localhost:5174 |
| Type check | `npm run typecheck` |
| Unit tests | `npm test` |
| Build | `npm run build` |
| E2E smoke (needs `npx playwright install chromium` once) | `npm run test:e2e` |
| Regenerate API types from `contracts/openapi` | `npm run api:generate` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 storefront-web -Image` |

In Compose: http://localhost:7174. Container: nginx on port 8080 with `GET /healthz` and `GET /readyz`.

## Reaching the services (ADR-0012)

The browser only calls this app's own origin under `/api/<service>/`; the proxy strips the prefix.

| Prefix | Service | Dev proxy target (`npm run dev` / `preview`) | Container env (nginx upstream) |
|---|---|---|---|
| `/api/product/` | product-service | `PRODUCT_API_TARGET` (default `http://localhost:8081`) | `PRODUCT_API_URL` |
| `/api/pricing/` | pricing-service | `PRICING_API_TARGET` (default `http://localhost:8086`) | `PRICING_API_URL` |
| `/api/inventory/` | inventory-service | `INVENTORY_API_TARGET` (default `http://localhost:8083`) | `INVENTORY_API_URL` |
| `/api/order/` | order-service | `ORDER_API_TARGET` (default `http://localhost:8082`) | `ORDER_API_URL` |
| `/api/customer/` | customer-service | `CUSTOMER_API_TARGET` (default `http://localhost:8085`) | `CUSTOMER_API_URL` |

Container defaults point at `http://host.docker.internal:<port>` (services running on the host);
override them with `docker run -e PRODUCT_API_URL=http://product-service:8081 ...` once the services run in
Compose. nginx resolves upstreams per request, so the container starts even when a service is down.

Build-time configuration (public, never secrets): `VITE_API_BASE_URL` (default `/api`), per-service
`VITE_<SERVICE>_API_URL` overrides, `VITE_LOCALE` (display formatting, default `tr-TR`), `VITE_OIDC_AUTHORITY`
(default `http://localhost:8180/realms/commerceflow`; empty turns sign-in off), `VITE_OIDC_CLIENT_ID`.
At run time the container's Content-Security-Policy allows the identity provider in `OIDC_ORIGIN`
(default `http://localhost:8180`); keep it in line with `VITE_OIDC_AUTHORITY`.

## Code layout

- `src/services/api/` — the only place that calls `fetch`: `http.ts` (problem details, ETag, traceparent),
  one client per service, `generated/` types from `contracts/openapi` (`npm run api:generate`).
- `src/features/<feature>/` — pages and forms. `src/lib/money.ts` — integer minor units, display only.
