# 0014. Optional customer login with Keycloak, next to guest checkout

- Status: Accepted (local development). Amended by ADR-0015: the services now check tokens
  and staff sign in too.
- Date: 2026-12-18
- Deciders: project owner (asked for registration and sign-in screens), commerce-architect
- Affected areas: `apps/storefront-web`, `infrastructure/keycloak`, `docker-compose.yml`

## Context

ADR-0012 shipped the MVP without login. The owner then asked for customer registration and
sign-in. ADR-0010 already decided the shape for the storefront (OIDC Authorization Code +
PKCE, token in memory); the identity provider was still open for local development.

## Decision

- **Keycloak** runs in the local Compose stack (port 8180). The realm `commerceflow` is
  imported from `infrastructure/keycloak/realm-commerceflow.json`; it contains no users and
  no passwords.
- Client `storefront-web` is public: authorization code flow only, PKCE S256 required, exact
  local redirect origins, 5-minute access tokens, rotating refresh tokens.
- Keycloak serves the registration and sign-in forms (themed like the store), so passwords
  never reach CommerceFlow code. New users get the realm role `customer`.
- **Login is optional.** Guest checkout keeps working, also when Keycloak is down. Signing in
  fills in name and e-mail at checkout.
- Tokens stay in memory; after a reload the session is restored silently. Local ports share
  the site `localhost`, so this works there; a deployment on different sites needs the shop
  and the identity provider under one parent domain, because browsers block third-party
  cookies.
- The storefront sends the access token to the services, but **services do not validate it
  yet** (CF-068). The login is therefore a convenience, not an access control.

## Alternatives considered

- **Own user table and password handling in customer-service** — no extra container, but we
  would own password storage, lockout, reset and session security.
- **Login required for checkout** — simpler order ownership; contradicts the guest checkout
  the MVP was built for.

## Consequences

- One more container (about 400 MB) and a 30-second start.
- Orders are not linked to accounts yet: `customerId` stays null, "my orders" is not
  available (CF-068, CF-075).
- admin-web still has no login (CF-064, CF-024) and must stay on `localhost`.
- E-mail verification and password reset are off until there is an SMTP service.
