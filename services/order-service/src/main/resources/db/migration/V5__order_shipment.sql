-- SET LOCAL: valid for this migration's transaction only, nothing leaks into later migrations.
SET LOCAL lock_timeout = '3s';

-- Shipment progress of an order (CF-060), filled from the Shipment* events of shipping-service.
-- Expand step: four nullable columns without a default, so there is no table rewrite and the
-- running version (it names its columns) keeps working. No order has a shipment yet.
ALTER TABLE orders
    ADD COLUMN shipment_id              uuid,
    ADD COLUMN shipment_status          text,
    ADD COLUMN shipment_carrier         text,
    ADD COLUMN shipment_tracking_number text;

-- NOT VALID: ADD CONSTRAINT holds ACCESS EXCLUSIVE, and a validated CHECK would scan the whole
-- orders table under that lock. NOT VALID only takes the lock for the catalog change and still
-- checks every new or updated row. The columns are all NULL, so both checks hold for every
-- existing row; VALIDATE CONSTRAINT (SHARE UPDATE EXCLUSIVE, reads and writes continue) can
-- follow in a later migration.
ALTER TABLE orders
    ADD CONSTRAINT orders_shipment_status_chk
        CHECK (shipment_status IN ('CREATED', 'DISPATCHED', 'DELIVERED')) NOT VALID,
    ADD CONSTRAINT orders_shipment_pair_chk
        CHECK ((shipment_id IS NULL) = (shipment_status IS NULL)) NOT VALID;
