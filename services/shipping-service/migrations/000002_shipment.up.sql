SET lock_timeout = '3s';

-- One shipment per order. No name or address: they stay in order-service (personal data).
CREATE TABLE shipment (
    id              uuid        PRIMARY KEY,
    order_id        uuid        NOT NULL CONSTRAINT shipment_order_uq UNIQUE,
    carrier         text        NOT NULL,
    tracking_number text        NOT NULL CONSTRAINT shipment_tracking_uq UNIQUE,
    status          text        NOT NULL CONSTRAINT shipment_status_chk CHECK (status IN ('CREATED', 'DISPATCHED', 'DELIVERED')),
    correlation_id  text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE shipment_line (
    shipment_id uuid NOT NULL REFERENCES shipment (id) ON DELETE CASCADE,
    sku         text NOT NULL,
    quantity    int  NOT NULL CONSTRAINT shipment_line_qty_chk CHECK (quantity > 0),
    PRIMARY KEY (shipment_id, sku)
);

-- The fake carrier looks for parcels that are still on their way.
CREATE INDEX shipment_open_idx ON shipment (updated_at) WHERE status <> 'DELIVERED';
