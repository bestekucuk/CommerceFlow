# admin-web

CommerceFlow web application for: Staff (back office).

Catalog management, pricing and promotions, inventory adjustments, order and shipment management.

## Status

**MVP screens (CF-066, without login).** Product list (cursor pages), create product with SKUs (react-hook-form + zod), and per SKU:
set price (PUT with If-Match; 412/428 show a re-read prompt) and record on-hand stock (PUT with If-Match;
409 stock-below-reserved explained). Unit tests with Vitest + Testing Library (fetch mocked).

**Cancelling an order (CF-062, ADR-0016).** The order detail page offers "Cancel order" while the order is
CONFIRMED, not dispatched and has no cancellation. A dialog confirms that the whole order is cancelled and
the full amount refunded. The request is asynchronous: the page polls every 3 s until shipping accepts or
refuses and, if accepted, until the refund is done. Each of the two waits is limited to 2 minutes, followed by
one more read and then "Check again". A hidden tab does not poll; it reads again when it becomes visible.

## Local development

From this folder:

| Task | Command |
|---|---|
| Install | `npm ci` |
| Dev server | `npm run dev` → http://localhost:5173 |
| Type check | `npm run typecheck` |
| Unit tests | `npm test` |
| Build | `npm run build` |
| E2E smoke (needs `npx playwright install chromium` once) | `npm run test:e2e` |
| Regenerate API types from `contracts/openapi` | `npm run api:generate` |
| Image | from the repo root: `powershell -File scripts/build-service.ps1 admin-web -Image` |

In Compose: http://localhost:7173. Container: nginx on port 8080 with `GET /healthz` and `GET /readyz`.

## Reaching the services (ADR-0012)

The browser only calls this app's own origin under `/api/<service>/`; the proxy strips the prefix.

| Prefix | Service | Dev proxy target (`npm run dev` / `preview`) | Container env (nginx upstream) |
|---|---|---|---|
| `/api/product/` | product-service | `PRODUCT_API_TARGET` (default `http://localhost:8081`) | `PRODUCT_API_URL` |
| `/api/pricing/` | pricing-service | `PRICING_API_TARGET` (default `http://localhost:8086`) | `PRICING_API_URL` |
| `/api/inventory/` | inventory-service | `INVENTORY_API_TARGET` (default `http://localhost:8083`) | `INVENTORY_API_URL` |
| `/api/order/` | order-service | `ORDER_API_TARGET` (default `http://localhost:8082`) | `ORDER_API_URL` |

The container's nginx forwards only these order paths: `GET /v1/orders`, `GET /v1/orders/{uuid}` and
`POST /v1/orders/{uuid}/cancellation`.

Container defaults point at `http://host.docker.internal:<port>` (services running on the host);
override them with `docker run -e PRODUCT_API_URL=http://product-service:8081 ...` once the services run in
Compose. nginx resolves upstreams per request, so the container starts even when a service is down.

Build-time configuration (public, never secrets): `VITE_API_BASE_URL` (default `/api`), per-service
`VITE_<SERVICE>_API_URL` overrides, `VITE_LOCALE` (display formatting, default `tr-TR`).

## Code layout

- `src/services/api/` — the only place that calls `fetch`: `http.ts` (problem details, ETag, traceparent),
  one client per service, `generated/` types from `contracts/openapi` (`npm run api:generate`).
- `src/features/<feature>/` — pages and forms. `src/lib/money.ts` — integer minor units, display only.

**Staff login (ADR-0015).** Keycloak, Authorization Code + PKCE, tokens in memory. Pages and editors follow the
roles `catalog-admin`, `pricing-admin`, `inventory-admin`, `order-admin` (orders: read and cancel); the services enforce them. Interim until the BFF (CF-024).
Accounts: `infrastructure/scripts/create-staff-user.ps1`. Settings: `VITE_OIDC_AUTHORITY`, `VITE_OIDC_CLIENT_ID`,
and `OIDC_ORIGIN` for the container's Content-Security-Policy.
