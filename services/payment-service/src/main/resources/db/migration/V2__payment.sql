SET lock_timeout = '3s';

-- One payment per order. A retried AuthorizePayment finds it and repeats the answer.
CREATE TABLE payment (
    id                 uuid        PRIMARY KEY,
    order_id           uuid        NOT NULL CONSTRAINT payment_order_uq UNIQUE,
    amount_minor       bigint      NOT NULL CHECK (amount_minor > 0),
    currency           char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status             text        NOT NULL CHECK (status IN ('AUTHORIZED', 'DECLINED', 'VOIDED')),
    provider_reference text,
    decline_reason     text,
    created_at         timestamptz NOT NULL,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'DECLINED') = (provider_reference IS NULL))
);
