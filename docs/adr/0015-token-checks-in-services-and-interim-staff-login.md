# 0015. Token checks in every service with an API, and an interim staff login

- Status: Accepted (staff login: interim, replaced by the admin BFF of ADR-0010 / CF-024)
- Date: 2026-12-18
- Deciders: project owner (asked for access control in the services), commerce-architect
- Affected areas: product-, pricing-, inventory-, order-service, `apps/admin-web`,
  `apps/storefront-web`, `infrastructure/keycloak`, `contracts/openapi`

## Context

Customers could sign in (ADR-0014), but no service checked the token: anybody who reached a
service could create products, change prices and stock, and list all orders. Checks that
require staff roles also make admin-web useless without a login, and the BFF that ADR-0010
plans for staff does not exist yet.

## Decision

1. **Each service validates tokens itself**: RS256 only, keys from the issuer's JWKS, issuer,
   audience = service name, expiry required. Unlisted paths are refused. If the keys cannot
   be loaded, tokens are refused (fail closed); public operations keep working.
2. **Rules**

   | Operation | Who |
   |---|---|
   | read products, prices, stock; create and read a quote | everybody |
   | create a product | `catalog-admin` |
   | set a price | `pricing-admin` |
   | record a stock count | `inventory-admin` |
   | place an order | everybody; with a token the order belongs to that customer |
   | read one order | guest order: whoever has the id; customer's order: its owner, `order-admin`; others 404 |
   | list orders | `customer`: own orders; `order-admin`: all |

   A request that carries an invalid token is 401 everywhere. When the session ends before the
   order is placed, the store asks the customer to sign in again or to continue as a guest: a
   customer's order never silently becomes a guest order.
3. **Roles are Keycloak realm roles** (`realm_access.roles`). Each client's scope limits which
   roles its tokens carry: storefront tokens never contain staff roles.
4. **Staff login, interim**: admin-web uses Authorization Code + PKCE with tokens in memory,
   like the storefront. The app hides what the roles do not allow; the services decide.
5. **order → pricing carries no token.** Quotes are public, hold no personal data and are
   found only by a random id, so there is nothing to protect between the two.

Order events carry `customerId` for customers' orders (the field existed, always null).

## Alternatives considered

- **Build the BFF first** — the target, but it leaves every service open until it exists, and
  the services must check tokens either way.
- **Check tokens only in nginx or a gateway** — one place, but any direct call bypasses it.
- **Login for guests' order pages** — contradicts guest checkout (ADR-0012).

## Consequences

- Breaking for API clients that write without a token; both apps are adapted in the same
  release. Deploy Keycloak's new roles and clients first, then admin-web, then the services.
- Staff tokens live in browser memory, readable by injected scripts; the CSP and short
  lifetimes (5 min) limit this until the BFF.
- A role taken away keeps working until the access token expires (at most 5 minutes).
- payment-service has no HTTP API; customer-, shipping- and notification-service are
  scaffolds. They get the same checks together with their first endpoint.
- No rate limits yet (CF-024).
