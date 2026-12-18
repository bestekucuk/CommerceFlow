# Authentication and authorization

Status: **implemented locally** for customers and staff (Keycloak, ADR-0014) and in product-,
pricing-, inventory- and order-service (ADR-0015, with the table of who may do what).
**Planned**: gateway and admin BFF (CF-024), service tokens, rate limits. The provider for
shared environments is **open**. Decisions: ADR-0010, ADR-0014, ADR-0015. Skill: `secure-backend-development`.

## Identities

| Principal | Authenticates with | Token |
|---|---|---|
| Customer (storefront) | OIDC Authorization Code + PKCE in the browser | access token in memory, short-lived |
| Staff (admin-web), today | OIDC Authorization Code + PKCE in the browser (interim, ADR-0015) | access token in memory, short-lived |
| Staff (admin-web), target | OIDC via the admin BFF (token-handler pattern) | session cookie (`HttpOnly`, `Secure`, `SameSite`) to the browser; tokens kept by the BFF |
| Service (sync calls; none needs one yet, quotes are public) | OAuth 2.0 client credentials | access token with the callee's audience |
| Kafka clients | broker authentication (mTLS or SASL — open) | — |

## Token validation (every service, not only the gateway)

- Signature via JWKS; allowed algorithms pinned (e.g. RS256/ES256).
- `iss` = configured issuer, `aud` contains the service name (`order-service`), `exp`/`nbf`
  checked.
- No trust in identity headers set by the gateway or BFF.

## Authorization model

```mermaid
flowchart LR
    req["request + token"] --> gw["gateway<br/>coarse: authenticated? rate limit"]
    gw --> svc["service edge<br/>function level: scope / role per operation"]
    svc --> uc["use case<br/>object level: owner or admin?"]
    uc --> ok["allowed"]
```

| Level | Rule | Example |
|---|---|---|
| Function | realm roles | `pricing-admin` for `PUT /v1/prices/{sku}` |
| Object | caller owns the resource, or holds the context's admin role | `order.customerId == token.sub` |
| Data | response contains only fields the caller may see | no payment provider data for customers |

Object-level checks live in the application layer, so they apply regardless of the entry
point. Other customers' resources return 404.

## Roles (Keycloak realm roles)

| Role | Grants | Status |
|---|---|---|
| `customer` | own orders; default role of every account | in use |
| `catalog-admin` | product-service writes | in use |
| `pricing-admin` | pricing-service writes | in use |
| `inventory-admin` | stock counts | in use |
| `order-admin` | order reads for all customers (cancellation: CF-062) | in use in order-service, no page yet (CF-067) |
| `shipping-admin` | shipment management | planned |
| `support` | read-only access across contexts via the BFF | planned |

Staff accounts: `infrastructure/scripts/create-staff-user.ps1`.

## Events and authorization

Events are not authorization-bearing: consumers trust events because only Kafka Connect
(outbox path) may write to event and command topics (planned Kafka ACLs). Event payloads
avoid personal data.

## Open points

- Identity provider product and hosting.
- Customer registration flow (IdP-hosted vs. storefront form) and linking to
  customer-service.
- Kafka authentication mechanism.
- Admin session store for the BFF.
