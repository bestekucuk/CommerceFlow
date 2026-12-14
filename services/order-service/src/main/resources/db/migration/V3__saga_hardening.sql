SET lock_timeout = '3s';

-- reservation_expires_at: an authorization that arrives after the stock hold ended must not
-- confirm the order. attempts: compensation back-off. trace_parent: timer-driven commands
-- continue the trace of the request that placed the order.
ALTER TABLE saga
    ADD COLUMN reservation_expires_at timestamptz,
    ADD COLUMN attempts               integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    ADD COLUMN trace_parent           text,
    ADD CONSTRAINT saga_rejection_reason_chk CHECK (rejection_reason IN ('OUT_OF_STOCK', 'PAYMENT_FAILED', 'TIMEOUT'));
