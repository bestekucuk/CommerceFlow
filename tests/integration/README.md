# tests/integration

Cross-service tests against the local Compose stack. Their own Go module (`go.mod` here);
they depend on no service code — only on HTTP APIs, Kafka, Schema Registry and Tempo.

Tests that cover a single service live inside that service's folder.

| Test | Covers | Tag |
|---|---|---|
| `product_cdc_e2e_test.go` | HTTP → product-service (product + outbox, one tx) → WAL → Debezium Outbox Event Router → `cf.product.events.v1` (key, headers, Avro envelope) → inventory-service consumer (inbox) → stock item; one correlation id and one trace in Tempo | `e2e` |
| `inventory_saga_e2e_test.go` | stock count over HTTP with ETag/If-Match → `ReserveInventory` on `cf.inventory.commands.v1` → inventory-service (inbox, row locks, outbox) → Debezium → `StockReserved` on `cf.inventory.events.v1`, decoded with the registered writer schema (pinned lookup) and causation/correlation ids → `ReleaseInventory` → `StockReleased`, stock back | `e2e` |
| `payment_saga_e2e_test.go` | `AuthorizePayment` on `cf.payment.commands.v1` → payment-service (inbox, fake provider, outbox) → Debezium → `PaymentAuthorized` (registered schema, causation id); `VoidPayment` → `PaymentVoided`; amount over the fake limit → `PaymentFailed` | `e2e` |
| `order_saga_e2e_test.go` | the MVP sales flow with every service real: product → stock count → price → quote → order → saga → `CONFIRMED` and stock committed; `OrderConfirmed` → shipping-service (fake carrier, `FAKE_CARRIER_STEP=10s`) → `ShipmentCreated`/`Dispatched`/`Delivered` → order-service, so `GET /v1/orders/{id}` shows `shipment.status` `DELIVERED` with carrier and tracking number (deadline 90 s, expected ~25 s); one trace across order, inventory, payment and shipping; payment declined → stock released, `REJECTED`, no shipment; out of stock → `REJECTED`, no shipment | `e2e` |
| `customer_e2e_test.go` | first sign-in with a Keycloak token → customer-service (profile + outbox) → Debezium → `CustomerRegistered` on `cf.customer.events.v1` with id and e-mail only; repeated sign-in, address book, no access for anonymous callers or another customer | `e2e` |
| `order_cancellation_e2e_test.go` | CF-062 / ADR-0016, cancelling a confirmed order with every service real: `POST /v1/orders/{id}/cancellation` → `OrderCancellationRequested` → shipping-service decides under the shipment lock → `ShipmentCancelled` → order `CANCELLED` + `OrderCancelled` → `PaymentRefunded` and `StockReleased(ORDER_CANCELLED)`. Cases (run side by side, each with its own products and orders): cancelled before dispatch; repeated request; refused after dispatch; not confirmed; access rules; unknown and malformed ids | `e2e` |
| `notification_e2e_test.go` | CF-063, order mails on the Compose stack: customer-service registers the signed-in customer (client `-a`) → notification-service consumes order, payment, shipment and customer events → plain-text mail through SMTP to Mailpit, whose API (`http://mailpit:8025`) the tests read. Cases: customer order to delivery; rejected order; cancelled order; the same real event published again; guest order (no mail yet); content of every mail | `e2e` |

A stack without tracing, such as `infrastructure/production/`, is tested with `E2E_TRACING=off`: the
trace checks are left out, everything else still runs.

### Order cancellation cases

Needs order-service **with the cancellation API** and the CF-062 versions of shipping, payment and
inventory (migrated, schemas and connectors registered). Run alone with `-Run TestOrderCancellation`;
one case with e.g. `-Run 'TestOrderCancellation/access'`. Expected run time about 1 to 1.5 minutes
(the cases run in parallel; the longest chain is order, cancel, refund, then a sentinel order that has
to be dispatched, about 10 s per carrier step).

| Case | How it proves its claim |
|---|---|
| cancelled before dispatch | Cancels right after `CONFIRMED`. First response 202 with `Location`, `CONFIRMED` and cancellation `REQUESTED`; then `CANCELLED`/`ACCEPTED`, no `shipment`, `refundedAt` set. `PaymentRefunded` decoded with the registered schema (order id, full amount). `StockReleased` has reason `ORDER_CANCELLED` (the event, not only the stock level, so a stock that was never taken cannot pass), then on-hand is back at the start, reserved 0. Absence of a later dispatch uses a **sentinel**: a fresh order is placed afterwards and the case waits until the fake carrier has dispatched it, which means a step ran after the cancellation. Only then the topics are read up to their end offsets: `OrderCancellationRequested`, `OrderCancelled`, `ShipmentCancelled`, `PaymentRefunded`, `StockReleased` exactly 1, `ShipmentDispatched` and `ShipmentDelivered` 0; order and stock unchanged |
| repeated request | A second request straight after the first (while `REQUESTED`), a third after `CANCELLED`, a fourth after the refund: always 202, the third and fourth already show `CANCELLED`. Then the same sentinel and event counts as above (one refund, one stock return, one request event) |
| refused after dispatch | Waits until the order API shows the shipment `DISPATCHED` (stock committed first). 409 with problem type `order-already-dispatched`. Waits until `DELIVERED` (a condition, not a sleep, and enough time for a wrong refund to show), repeats the request (409 again), then: order still `CONFIRMED`, no cancellation, no `OrderCancellationRequested`, `OrderCancelled`, `ShipmentCancelled`, `PaymentRefunded` or `StockReleased` for the order, one `ShipmentDispatched`, on-hand unchanged |
| not confirmed | An order that is `REJECTED` (out of stock) gives 409 `order-not-cancellable` and stays unchanged |
| access | Owner: another customer 404, nobody signed in 404, invalid token 401 (each leaves no trace on the order), then the owner 202 and `OrderCancelled` carries `CUSTOMER_REQUEST`/`CUSTOMER`. Staff (`order-admin`) on a customer's order and on a guest order: 202, `STAFF_ACTION`/`STAFF`. Guest order with only its id: 202, `CUSTOMER_REQUEST`/`CUSTOMER`. Unknown id 404 (guest and staff), malformed id 400 |

Timing: `FAKE_CARRIER_STEP` is 10 s, so every cancelling case sends the request as soon as the order
is `CONFIRMED` (polled every 250 ms). If the carrier was faster anyway (409 `order-already-dispatched`
or cancellation `REFUSED`) the case places a new order, at most three times, instead of relying on
timing. The exact race between request and dispatch is covered by the service tests of order-service and
shipping-service, where it can be forced. Absence is shown with a sentinel or a condition (`DELIVERED`)
and then by reading the topics up to their end offsets, never with a fixed sleep.


### Order mail cases

Need Mailpit and notification-service running (CF-063, profile `apps`), plus customer-service.
Run with `-Run TestNotificationMails`. Expected run time about 1 minute (cases run in parallel; the
longest chain is a delivered order at two carrier steps of 10 s, then a sentinel order).

Mails are matched to their order by what they contain: the subject ends in `(order <first 8
characters of the order id>)`. Signed-in customers only: `run-e2e.ps1` creates client `-a` with a
unique e-mail address per run (`<client>@example.com`), registered through customer-service by the
test, so mails of different runs never mix. The address typed at checkout is a different, unique one.
Guests get no mail yet.

| Case | How it proves its claim |
|---|---|
| 1 customer order to delivery | The mails of the order are exactly `Order confirmed`, `Your order is on its way`, `Your order has been delivered`, each with the account address as only recipient (no Cc, Bcc) and none to the address typed at checkout. The confirmed mail names the SKU, quantity, unit price and `Total: 200.00 TRY`; the dispatched mail carries the carrier and tracking number the order API shows |
| 2 rejected (payment declined) | Exactly one `Order could not be completed` mail with the payment reason. Absence of a second mail: a later sentinel (an out-of-stock rejection) is awaited first, then the mails of the first order are counted again |
| 3 cancelled | Exactly `Order confirmed`, `Order cancelled`, `Refund issued` (the amount in the refund mail is `Amount: 200.00 TRY`). No dispatched mail: after the three arrived, a fresh order is waited on until the fake carrier has dispatched it (sentinel), then the mails are counted again |
| 4 same event again | After the three mails, the real `OrderConfirmed` and `ShipmentDelivered` records of the order are read from their topics and produced again with the same key, value and headers (same event id). A later sentinel order (customer, mailed through delivered) is awaited, then the order still has exactly three mails |
| 5 guest order | A guest order is placed with its own unique address and delivered. The same sentinel as in case 4 (placed after the guest's delivery) is awaited, then: no mail names the guest order and none went to the guest address |
| 6 content | Every mail of every case is checked: exactly one recipient, subject and body without the full order id (with or without dashes), without `://`, `www.` or `href=` |

Cases 1, 4 and 5 and the sentinel are one flow (`delivery, duplicate event, guest order`), so one
sentinel order serves two claims. Absence is never shown with a sleep.

## Running

```bash
powershell -File infrastructure/scripts/up.ps1
powershell -File infrastructure/scripts/register-schemas.ps1
powershell -File infrastructure/scripts/migrate.ps1 -All
powershell -File infrastructure/scripts/register-connectors.ps1
docker compose --profile apps up -d --build --wait
powershell -File tests/integration/run-e2e.ps1
```

Run only the sales flow with `powershell -File tests/integration/run-e2e.ps1 -Run TestOrderSaga_MVP`.
The stack needs shipping-service running with `CARRIER=fake` and `FAKE_CARRIER_STEP=10s`
(migrate and register the connector for `order` and `shipping` too); otherwise the
confirmed case times out waiting for the shipment.

`run-e2e.ps1` runs the tests in a `golang:1.26.12` container attached to the
`commerceflow_default` network, so they use container names (`product-service:8081`,
`kafka:29092`, …). Override with `E2E_*` environment variables when running elsewhere.
