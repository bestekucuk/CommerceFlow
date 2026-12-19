SET LOCAL lock_timeout = '3s';

-- Customers are created on first sign-in; id = subject of the identity provider's token.
CREATE TABLE customer (
    id          uuid        PRIMARY KEY,
    email       text        NOT NULL CONSTRAINT customer_email_chk CHECK (length(email) BETWEEN 3 AND 254),
    -- issue time of the token the e-mail was taken from: an older token must not bring an old address back
    email_as_of timestamptz NOT NULL,
    full_name   text        CONSTRAINT customer_full_name_chk CHECK (length(full_name) BETWEEN 1 AND 200),
    phone       text        CONSTRAINT customer_phone_chk CHECK (length(phone) BETWEEN 5 AND 20),
    created_at  timestamptz NOT NULL
);

CREATE TABLE address (
    id          uuid NOT NULL PRIMARY KEY,
    customer_id uuid NOT NULL REFERENCES customer (id) ON DELETE CASCADE,
    position    int  NOT NULL,
    is_default  boolean NOT NULL,
    name        text NOT NULL CONSTRAINT address_name_chk CHECK (length(name) BETWEEN 1 AND 200),
    line1       text NOT NULL CONSTRAINT address_line1_chk CHECK (length(line1) BETWEEN 1 AND 200),
    line2       text CONSTRAINT address_line2_chk CHECK (length(line2) BETWEEN 1 AND 200),
    city        text NOT NULL CONSTRAINT address_city_chk CHECK (length(city) BETWEEN 1 AND 100),
    postal_code text NOT NULL CONSTRAINT address_postal_code_chk CHECK (length(postal_code) BETWEEN 1 AND 20),
    country     text NOT NULL CONSTRAINT address_country_chk CHECK (country ~ '^[A-Z]{2}$'),
    CONSTRAINT address_position_uq UNIQUE (customer_id, position)
);
CREATE UNIQUE INDEX address_one_default_uq ON address (customer_id) WHERE is_default;
