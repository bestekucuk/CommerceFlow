-- SET LOCAL: valid for this migration's transaction only, nothing leaks into later migrations.
SET LOCAL lock_timeout = '3s';

-- Cancellation of a confirmed order (CF-062, ADR-0016). Expand step: a new status value and a new table.
-- The running version names its columns and never writes CANCELLED, so it keeps working until the
-- first cancellation; after that it cannot read the new status (fix forward, see ADR-0016).
--
-- DEPLOY STOP-THEN-START, NO OVERLAP: stop the old order-service before the new one starts, and use no
-- feature flag. An old instance skips ShipmentCancelled (and PaymentRefunded), so while old and new run
-- side by side it can consume shipping's answer and the cancellation stays REQUESTED for good.
--
-- cancelled_by = CUSTOMER on a guest order only means "somebody who has the order id": it is no proof of
-- identity, and no requested_by column exists on purpose (a guest has none to record).

-- The inline CHECK of V2 got the generated name orders_status_check. NOT VALID: the new check only takes the
-- lock for the catalog change and still checks every new or updated row; the old rows satisfy it anyway.
ALTER TABLE orders DROP CONSTRAINT orders_status_check;
ALTER TABLE orders
    ADD CONSTRAINT orders_status_check
        CHECK (status IN ('PENDING', 'CONFIRMED', 'REJECTED', 'CANCELLED')) NOT VALID;

-- At most one cancellation per order (primary key). The saga row is not touched: its state stays CONFIRMED.
CREATE TABLE order_cancellation (
    order_id          uuid        PRIMARY KEY REFERENCES orders (id),
    status            text        NOT NULL CHECK (status IN ('REQUESTED', 'ACCEPTED', 'REFUSED')),
    cancelled_by      text        NOT NULL CHECK (cancelled_by IN ('CUSTOMER', 'STAFF')),
    requested_at      timestamptz NOT NULL,
    decided_at        timestamptz,
    refund_id         uuid,
    refunded_at       timestamptz,
    stock_released_at timestamptz,
    CHECK ((status = 'REQUESTED') = (decided_at IS NULL)),
    CHECK (status = 'ACCEPTED' OR (refund_id IS NULL AND refunded_at IS NULL AND stock_released_at IS NULL)),
    CHECK ((refund_id IS NULL) = (refunded_at IS NULL))
);

-- The watch for cancellations that stay open (commerceflow_cancellations_stuck).
CREATE INDEX order_cancellation_open_idx ON order_cancellation ((COALESCE(decided_at, requested_at)))
    WHERE status <> 'REFUSED' AND (status = 'REQUESTED' OR refunded_at IS NULL OR stock_released_at IS NULL);
