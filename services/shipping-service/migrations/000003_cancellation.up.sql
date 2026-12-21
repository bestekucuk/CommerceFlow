SET lock_timeout = '3s';

-- Deliberate exception to the online-migration rules (no NOT VALID, no CREATE INDEX
-- CONCURRENTLY): the table holds one small row per order and the statements take the lock for
-- moments only. lock_timeout above makes them fail rather than queue behind a long transaction.

-- A shipment can be cancelled (ADR-0016). CANCELLED is final.
ALTER TABLE shipment DROP CONSTRAINT shipment_status_chk;
ALTER TABLE shipment ADD CONSTRAINT shipment_status_chk
    CHECK (status IN ('CREATED', 'DISPATCHED', 'DELIVERED', 'CANCELLED'));

-- "Open" means still on its way. Cancelled shipments are the oldest rows; counted as open they
-- would fill every batch of the fake carrier and stop it for all other orders.
DROP INDEX shipment_open_idx;
CREATE INDEX shipment_open_idx ON shipment (updated_at) WHERE status IN ('CREATED', 'DISPATCHED');

-- One row per cancelled order, written when its cancellation is answered (not when the request
-- came too late). It covers the order whose shipment did not exist yet: a late or replayed
-- OrderConfirmed must not ship it. created_at is the time of the first answer, repeated in
-- later ones. No foreign key: the shipment may never exist.
CREATE TABLE cancelled_order (
    order_id   uuid        PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now()
);
