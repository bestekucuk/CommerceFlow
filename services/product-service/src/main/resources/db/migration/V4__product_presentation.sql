SET lock_timeout = '3s';
-- Brand, seller and photo shown in the store. Nullable without default: no table rewrite, and the
-- previous version of the service keeps working (it does not name these columns).
ALTER TABLE product
    ADD COLUMN brand     text CONSTRAINT product_brand_chk CHECK (length(brand) BETWEEN 1 AND 100),
    ADD COLUMN seller    text CONSTRAINT product_seller_chk CHECK (length(seller) BETWEEN 1 AND 100),
    ADD COLUMN image_url text CONSTRAINT product_image_url_chk CHECK (image_url ~ '^/catalog/[a-z0-9][a-z0-9-]*\.(jpg|png|webp)$' AND length(image_url) <= 200);

-- GET /v1/products?seller=...: the same keyset order, one shop. The table is small (see V3).
CREATE INDEX product_seller_created_idx ON product (seller, created_at DESC, id DESC) WHERE seller IS NOT NULL;
