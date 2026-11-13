SET lock_timeout = '3s';

-- A VoidPayment that arrived before any payment existed. A later AuthorizePayment for the
-- same order must not authorize (the saga already compensated), so it is answered with
-- PaymentFailed instead.
CREATE TABLE payment_void_marker (
    order_id   uuid        PRIMARY KEY,
    id         uuid        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- decline_reason is present exactly for declined payments (read back with valueOf).
ALTER TABLE payment
    ADD CONSTRAINT payment_decline_reason_chk CHECK ((status = 'DECLINED') = (decline_reason IS NOT NULL)),
    ADD CONSTRAINT payment_decline_reason_values_chk CHECK (
        decline_reason IS NULL OR decline_reason IN ('DECLINED', 'INSUFFICIENT_FUNDS', 'PROVIDER_ERROR', 'TIMEOUT', 'UNKNOWN'));
