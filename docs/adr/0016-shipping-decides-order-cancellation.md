# 0016. Shipping decides whether a confirmed order can still be cancelled

- Status: Proposed (acceptance by the project owner to be recorded here)
- Date: 2026-12-21
- Deciders: project owner, commerce-architect (the coordinating session reported on 2026-12-21
  that the owner delegated the guest-order rule to the architect)
- Affected areas: `services/order-service`, `services/shipping-service`,
  `services/payment-service`, `services/inventory-service`, `contracts/events`,
  `contracts/openapi`, `apps/storefront-web`, `apps/admin-web`

## Context

CF-062 lets a confirmed order be cancelled until its parcel is dispatched. ADR-0009 describes
this as `OrderCancelled` followed by refund, stock release and stopping the shipment, all at
once. order-service only has a delayed copy of the shipment status. If the parcel left a moment
before the request, payment would refund and inventory would restock goods that are on their way.

The repository also did not say who may cancel a guest order. ADR-0015 only covers reading.

## Decision

1. **shipping-service is the authority.** The first status change under the shipment's row lock
   wins: dispatched or cancelled, never both.
2. **Flow**
   - **Request:** order-service records the cancellation as REQUESTED and publishes
     `OrderCancellationRequested` on `cf.order.events.v1`. The order stays CONFIRMED.
   - **Confirm:** if the parcel has not left, shipping cancels the shipment and publishes
     `ShipmentCancelled`. Only then does the order become CANCELLED and `OrderCancelled` is
     published. Payment refunds and inventory returns the stock in reaction to it.
   - **Refuse:** if the parcel has left, shipping publishes nothing new. The
     `ShipmentDispatched` written together with that status tells order-service, which marks the
     cancellation REFUSED. The order stays CONFIRMED.
   - Shipping remembers the request even without a shipment, so a replayed `OrderConfirmed`
     cannot ship a cancelled order.
   - No timeout decides for shipping. Requests that stay open are reported by a metric.
3. **Who may cancel**

   | Order | Who |
   |---|---|
   | guest order | whoever has the order id; `order-admin` |
   | customer's order | its owner; `order-admin`; others 404 |

4. **Full refund, once.** The whole order is cancelled and its total refunded once. There are no
   partial cancellations or fees.

This amends ADR-0009 in one point: stopping the shipment comes before `OrderCancelled` and is no
longer a reaction to it. Refund and stock return stay choreographed.

## Alternatives considered

- **Publish `OrderCancelled` at once** — fewer steps, but it can refund and restock a parcel that
  was already dispatched, and a refund cannot be undone.
- **Ask shipping synchronously** — an immediate answer, but cancelling fails while shipping is
  down, and a lost response leaves the outcome unknown.
- **A command topic for shipping** — follows the saga commands, but loses the ordering after
  `OrderConfirmed` that the shared topic and key give, and adds topics.
- **Guest orders cancelled by staff only** — safer against a leaked link, but guests have no way
  to contact staff today.
- **E-mail address as a second proof for guests** — no protection: the order response, readable
  with the same id, contains it.

## Consequences

- No refund or restock for a parcel that shipping recorded as dispatched.
- The customer sees "requested" until shipping answers, normally within seconds.
- **Accepted risk:** anybody who obtains a guest order's id can cancel it until dispatch. The id
  is random and the refund goes to the original payment, so the damage is a lost order, not lost
  money. Revisit when guests can receive a secret by e-mail (after CF-063).
- **No rollback after the first cancellation:** earlier versions of order-service and
  payment-service cannot read the statuses CANCELLED and REFUNDED. Fix forward from then on.
- **No rollback of shipping-service once order-service publishes requests:** an earlier version
  skips `OrderCancellationRequested`, so the request is lost and the parcel leaves. Every shipping
  replica must run the new version before order-service is deployed.
- Deployment order: shipping, payment and inventory first, and both apps able to show CANCELLED,
  before order-service starts publishing.
- The order-service release itself is deployed stop-then-start, not rolling: an old instance skips
  `ShipmentCancelled`, and the stopped order would never be cancelled or refunded.
- With a real carrier, the carrier is the authority: its adapter must cancel the parcel there
  before shipping confirms.
- Returns after dispatch stay out of scope.
