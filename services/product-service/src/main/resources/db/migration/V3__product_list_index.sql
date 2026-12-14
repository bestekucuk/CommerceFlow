SET lock_timeout = '3s';
-- Keyset pagination of GET /v1/products (newest first). The table is small at this stage; a
-- populated production table would get CREATE INDEX CONCURRENTLY in a non-transactional
-- migration instead (database-migrations skill).
CREATE INDEX product_created_idx ON product (created_at DESC, id DESC);
