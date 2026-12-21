-- Local development only; production rolls forward.
SET lock_timeout = '3s';

-- Hold both tables while checking, so no cancellation can slip in between check and drop.
LOCK TABLE cancelled_order, shipment IN ACCESS EXCLUSIVE MODE;

-- Refuses to run once an order was cancelled: the status CHECK would have to drop CANCELLED,
-- and without the markers a replayed OrderConfirmed would ship a cancelled order.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM shipment WHERE status = 'CANCELLED')
       OR EXISTS (SELECT 1 FROM cancelled_order) THEN
        RAISE EXCEPTION 'cannot roll back 000003: cancelled orders exist';
    END IF;
END
$$;

DROP TABLE IF EXISTS cancelled_order;

DROP INDEX IF EXISTS shipment_open_idx;
CREATE INDEX shipment_open_idx ON shipment (updated_at) WHERE status <> 'DELIVERED';

ALTER TABLE shipment DROP CONSTRAINT IF EXISTS shipment_status_chk;
ALTER TABLE shipment ADD CONSTRAINT shipment_status_chk
    CHECK (status IN ('CREATED', 'DISPATCHED', 'DELIVERED'));
