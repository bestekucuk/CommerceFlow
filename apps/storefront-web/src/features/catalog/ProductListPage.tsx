import { useQuery } from "@tanstack/react-query";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { ProductVisual } from "../../components/ProductVisual";
import { availabilityClass, availabilityLabel, availabilityOf, useSkuInfo, type Availability } from "../../hooks/useSkuInfo";
import { formatMoney } from "../../lib/money";
import type { StockItem } from "../../services/api/inventoryApi";
import type { Price } from "../../services/api/pricingApi";
import { listProducts, type Product } from "../../services/api/productApi";
import { appConfig } from "../../services/config";
import { sellerPath, sellersOf } from "./sellers";

/** The whole catalog, or one shop on /sellers/:seller. */
export function ProductListPage() {
  const { seller } = useParams();
  const [params, setParams] = useSearchParams();
  const cursor = params.get("cursor");
  const products = useQuery({
    queryKey: ["products", { cursor, seller }],
    queryFn: () => listProducts({ limit: 50, cursor, seller }),
    // the next page may show the old one meanwhile, another shop may not
    placeholderData: (previous, query) => ((query?.queryKey[1] as { seller?: string } | undefined)?.seller === seller ? previous : undefined),
  });
  const skus = (products.data?.items ?? []).flatMap((p) => p.skus.map((s) => s.sku));
  const info = useSkuInfo(skus);
  const nextCursor = products.data?.nextCursor ?? null;
  const sellers = seller ? [] : sellersOf(products.data?.items ?? []);

  return (
    <>
      {seller ? (
        <>
          <Link to="/" className="back-link">
            ← All shops
          </Link>
          <section className="hero" aria-labelledby="seller-heading">
            <span className="eyebrow">Shop</span>
            <h2 id="seller-heading">{seller}</h2>
          </section>
        </>
      ) : (
        <section className="hero" aria-label="Welcome">
          <span className="eyebrow">New season</span>
          <h2>Dress for the city.</h2>
          <p>Order as a guest in a minute — no account needed. Prices are confirmed at checkout.</p>
        </section>
      )}

      {sellers.length > 0 && (
        <nav className="shops" aria-label="Shops">
          {sellers.map((name) => (
            <Link key={name} to={sellerPath(name)}>
              {name}
            </Link>
          ))}
        </nav>
      )}

      <section aria-labelledby="catalog-heading">
        <div className="section-head">
          <h2 id="catalog-heading">Products</h2>
          {products.data && <span className="muted small">{products.data.items.length} items</span>}
        </div>
        {products.isPending && <p role="status">Loading products…</p>}
        {products.error && <ProblemAlert error={products.error} context="Products could not be loaded." />}
        {info.pricesError ? <ProblemAlert error={info.pricesError} context="Prices could not be loaded." /> : null}
        {products.data && products.data.items.length === 0 && <p className="empty-state">No products yet.</p>}
        {products.data && products.data.items.length > 0 && (
          <ul className="product-grid" aria-busy={products.isFetching || info.isPending}>
            {products.data.items.map((product) => {
              const availability = productAvailability(product, info.stock);
              return (
                <li key={product.id} className="product-card">
                  <ProductVisual name={product.name} imageUrl={product.imageUrl} />
                  <div className="body">
                    {product.brand && <p className="brand-name">{product.brand}</p>}
                    <h3>
                      <Link to={`/products/${product.id}`}>{product.name}</Link>
                    </h3>
                    {!seller && product.seller && (
                      <p className="sold-by">
                        <Link to={sellerPath(product.seller)}>{product.seller}</Link>
                      </p>
                    )}
                    <p className={availabilityClass(availability)}>{productAvailabilityLabel(availability)}</p>
                    <p className="price">{priceSummary(product, info.prices)}</p>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
        <div className="row" style={{ justifyContent: "center" }}>
          {cursor && (
            <button type="button" className="secondary" onClick={() => setParams({})}>
              First page
            </button>
          )}
          {nextCursor && (
            <button type="button" onClick={() => setParams({ cursor: nextCursor })}>
              More products
            </button>
          )}
        </div>
      </section>
    </>
  );
}

/** Lowest current price among the SKUs ("from" when SKUs differ); integer comparison only. */
export function priceSummary(product: Product, prices: Map<string, Price>): string {
  const priced = product.skus.map((s) => prices.get(s.sku)?.price).filter((p) => p !== undefined);
  const first = priced[0];
  if (!first) return "Price not available";
  const sameCurrency = priced.filter((p) => p.currency === first.currency);
  const lowest = sameCurrency.reduce((min, p) => (p.amountMinor < min.amountMinor ? p : min), first);
  const varies = sameCurrency.some((p) => p.amountMinor !== lowest.amountMinor);
  const formatted = formatMoney(lowest, appConfig.locale);
  return varies ? `from ${formatted}` : formatted;
}

function productAvailability(product: Product, stock: Map<string, StockItem>): Availability {
  const states = product.skus.map((s) => availabilityOf(stock.get(s.sku)));
  if (states.includes("IN_STOCK")) return "IN_STOCK";
  if (states.includes("LOW_STOCK")) return "LOW_STOCK";
  if (states.includes("OUT_OF_STOCK")) return "OUT_OF_STOCK";
  return "UNKNOWN";
}

function productAvailabilityLabel(availability: Availability): string {
  switch (availability) {
    case "IN_STOCK":
    case "LOW_STOCK":
      return "In stock";
    case "OUT_OF_STOCK":
      return "Out of stock";
    case "UNKNOWN":
      return availabilityLabel(undefined);
  }
}
