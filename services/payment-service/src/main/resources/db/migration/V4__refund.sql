-- SET LOCAL: valid for this migration's transaction only, nothing leaks into later migrations.
SET LOCAL lock_timeout = '3s';

-- Refunds (CF-062, ADR-0016). Expand step, safe for the running version: it only reads and
-- writes AUTHORIZED, DECLINED and VOIDED, and the new columns are nullable.
-- A refund is one guarded status change AUTHORIZED -> REFUNDED under the row lock (one payment
-- per order), so there is at most one refund per order. The provider idempotency key is
-- refund:<orderId>; refund_reference is what the provider answered.
ALTER TABLE payment
    ADD COLUMN refund_id        uuid,
    ADD COLUMN refund_reference text,
    ADD COLUMN refunded_at      timestamptz;

-- The status CHECK of V2 is unnamed, so Postgres named it payment_status_check. Widen it in
-- the same transaction (no moment without the rule). Both constraints are NOT VALID: ADD
-- CONSTRAINT holds ACCESS EXCLUSIVE, and a validated CHECK would scan the table under that lock.
-- NOT VALID still checks every new or updated row. Existing rows satisfy both checks (no refund
-- columns, no REFUNDED status); VALIDATE CONSTRAINT can follow in a later migration.
ALTER TABLE payment DROP CONSTRAINT payment_status_check;
ALTER TABLE payment
    ADD CONSTRAINT payment_status_check CHECK (status IN ('AUTHORIZED', 'DECLINED', 'VOIDED', 'REFUNDED')) NOT VALID,
    ADD CONSTRAINT payment_refund_chk CHECK (
        (status = 'REFUNDED') = (refund_id IS NOT NULL)
        AND (refund_id IS NULL) = (refund_reference IS NULL)
        AND (refund_id IS NULL) = (refunded_at IS NULL)) NOT VALID;
