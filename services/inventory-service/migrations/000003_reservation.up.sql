SET lock_timeout = '3s';

-- One reservation per order (the saga's ReserveInventory). Lines keep what was reserved so
-- release and commit undo or finalize exactly that.
CREATE TABLE reservation (
    id         uuid        PRIMARY KEY,
    order_id   uuid        NOT NULL CONSTRAINT reservation_order_uq UNIQUE,
    status     text        NOT NULL CONSTRAINT reservation_status_chk CHECK (status IN ('ACTIVE', 'RELEASED', 'COMMITTED')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reservation_line (
    reservation_id uuid NOT NULL REFERENCES reservation (id) ON DELETE CASCADE,
    sku            text NOT NULL REFERENCES stock_item (sku),
    quantity       int  NOT NULL CONSTRAINT reservation_line_qty_chk CHECK (quantity BETWEEN 1 AND 99),
    PRIMARY KEY (reservation_id, sku)
);

-- Expiry job (later) scans active reservations by deadline.
CREATE INDEX reservation_active_expiry_idx ON reservation (expires_at) WHERE status = 'ACTIVE';
