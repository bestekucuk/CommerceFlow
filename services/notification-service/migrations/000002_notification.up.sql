-- RUNNING THIS MIGRATION SETS THE ACTIVATION TIME (activation.activated_at). Events older
-- than that never produce a mail. Run it only together with the release of the service that
-- consumes the events, not ahead of it.
SET lock_timeout = '3s';

CREATE TABLE activation (
    singleton    boolean     PRIMARY KEY DEFAULT true CHECK (singleton),
    activated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO activation DEFAULT VALUES;

-- Personal data. Kept until an erasure event exists.
CREATE TABLE customer_contact (
    customer_id uuid PRIMARY KEY,
    email       text NOT NULL,
    as_of       timestamptz NOT NULL
);

-- customer_id is NULL for guest checkout.
CREATE TABLE order_ref (
    order_id    uuid PRIMARY KEY,
    customer_id uuid,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX order_ref_created_at_idx ON order_ref (created_at);

CREATE TABLE notification (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    event_id        uuid NOT NULL,
    channel         text NOT NULL CHECK (channel = 'EMAIL'),
    type            text NOT NULL,
    order_id        uuid NOT NULL,
    data            jsonb NOT NULL,          -- template values, never an address
    status          text NOT NULL DEFAULT 'PENDING'
                    CHECK (status IN ('PENDING', 'SENT', 'FAILED', 'EXPIRED', 'NO_RECIPIENT')),
    attempts        int  NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,    -- occurredAt + 72 h
    last_error      text,                    -- error class or SMTP code, never the server's text
    trace_parent    text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    finished_at     timestamptz,
    CONSTRAINT notification_event_channel_uq UNIQUE (event_id, channel)
);
CREATE INDEX notification_due_idx ON notification (next_attempt_at) WHERE status = 'PENDING';
CREATE INDEX notification_finished_idx ON notification (finished_at) WHERE status <> 'PENDING';
