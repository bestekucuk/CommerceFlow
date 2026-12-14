SET lock_timeout = '3s';

-- Orders (guest checkout, ADR-0012). E-mail and address are personal data: they stay here
-- and never go into events.
CREATE TABLE orders (
    id               uuid        PRIMARY KEY,
    idempotency_key  text        NOT NULL CONSTRAINT orders_idempotency_key_uq UNIQUE
                                 CHECK (idempotency_key ~ '^[A-Za-z0-9_-]{8,64}$'),
    request_hash     text        NOT NULL,
    quote_id         uuid        NOT NULL,
    email            text        NOT NULL CHECK (length(email) <= 254),
    shipping_address jsonb       NOT NULL,
    status           text        NOT NULL CHECK (status IN ('PENDING', 'CONFIRMED', 'REJECTED')),
    rejection_reason text        CHECK (rejection_reason IN ('OUT_OF_STOCK', 'PAYMENT_FAILED', 'TIMEOUT')),
    total_minor      bigint      NOT NULL CHECK (total_minor >= 0),
    currency         char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    CHECK ((status = 'REJECTED') = (rejection_reason IS NOT NULL))
);
-- keyset pagination, newest first
CREATE INDEX orders_created_idx ON orders (created_at DESC, id DESC);

CREATE TABLE order_line (
    order_id         uuid    NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    line_no          integer NOT NULL,
    sku              text    NOT NULL,
    quantity         integer NOT NULL CHECK (quantity BETWEEN 1 AND 99),
    unit_price_minor bigint  NOT NULL CHECK (unit_price_minor >= 0),
    PRIMARY KEY (order_id, line_no)
);

-- Saga state per order (ADR-0009). deadline drives timeouts; NULL once terminal.
CREATE TABLE saga (
    order_id                uuid        PRIMARY KEY REFERENCES orders (id),
    state                   text        NOT NULL CHECK (state IN ('AWAITING_STOCK', 'AWAITING_PAYMENT', 'COMPENSATING', 'CONFIRMED', 'REJECTED')),
    deadline                timestamptz,
    reservation_id          uuid,
    payment_id              uuid,
    awaiting_stock_release  boolean     NOT NULL DEFAULT false,
    awaiting_payment_void   boolean     NOT NULL DEFAULT false,
    rejection_reason        text,
    updated_at              timestamptz NOT NULL DEFAULT now(),
    CHECK ((state IN ('CONFIRMED', 'REJECTED')) = (deadline IS NULL))
);
CREATE INDEX saga_due_idx ON saga (deadline) WHERE deadline IS NOT NULL;
