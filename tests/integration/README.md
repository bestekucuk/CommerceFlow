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
