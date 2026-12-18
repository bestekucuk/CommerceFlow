SET lock_timeout = '3s';

-- Owner of an order (CF-068): the token subject of a signed-in customer, NULL for guests and
-- for all orders placed before. Nullable without a default: no table rewrite, and the running
-- version keeps working (it does not name the column).
ALTER TABLE orders ADD COLUMN customer_id uuid;

-- "my orders", newest first. Partial and created together with the all-NULL column, so it is
-- empty and the build only scans the table once.
CREATE INDEX orders_customer_created_idx ON orders (customer_id, created_at DESC, id DESC) WHERE customer_id IS NOT NULL;
