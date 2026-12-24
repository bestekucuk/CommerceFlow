import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { ProductVisual } from "../../components/ProductVisual";
import { QuantityInput } from "../../components/QuantityInput";
import { useCart } from "../../hooks/useCart";
import { availabilityClass, availabilityLabel, availabilityOf, useSkuInfo } from "../../hooks/useSkuInfo";
import { formatMoney } from "../../lib/money";
import type { StockItem } from "../../services/api/inventoryApi";
import type { Price } from "../../services/api/pricingApi";
import { getProduct, type Sku } from "../../services/api/productApi";
import { appConfig } from "../../services/config";
import { sellerPath } from "./sellers";
import { CartFullError, MAX_QUANTITY } from "../cart/cartStorage";

export function ProductDetailPage() {
  const { productId = "" } = useParams();
  const product = useQuery({ queryKey: ["product", productId], queryFn: () => getProduct(productId) });
  const info = useSkuInfo(product.data?.skus.map((s) => s.sku) ?? []);

  if (product.isPending) return <p role="status">Loading product…</p>;
  if (product.error) {
    return (
      <>
        <ProblemAlert error={product.error} context="The product could not be loaded." />
        <Link to="/" className="back-link">
          ← Back to products
        </Link>
      </>
    );
  }

  return (
    <section aria-labelledby="product-heading">
      <Link to="/" className="back-link">
        ← Back to products
      </Link>
      <div className="detail">
        <ProductVisual name={product.data.name} imageUrl={product.data.imageUrl} large />
        <div className="detail-info">
          {product.data.brand && <p className="brand-name">{product.data.brand}</p>}
          <h2 id="product-heading">{product.data.name}</h2>
          {product.data.seller && (
            <p className="sold-by">
              Sold by <Link to={sellerPath(product.data.seller)}>{product.data.seller}</Link>
            </p>
          )}
          {product.data.description && <p>{product.data.description}</p>}
          {info.isPending && <p role="status">Loading prices and stock…</p>}
          {info.pricesError ? <ProblemAlert error={info.pricesError} context="Prices could not be loaded." /> : null}
          {info.stockError ? <ProblemAlert error={info.stockError} context="Stock could not be loaded." /> : null}
          <ul className="sku-list" aria-label="Variants">
            {product.data.skus.map((sku) => (
              <SkuOffer key={sku.sku} sku={sku} price={info.prices.get(sku.sku)} stock={info.stock.get(sku.sku)} />
            ))}
          </ul>
        </div>
      </div>
    </section>
  );
}

function SkuOffer({ sku, price, stock }: { sku: Sku; price: Price | undefined; stock: StockItem | undefined }) {
  const cart = useCart();
  const [quantity, setQuantity] = useState(1);
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null);
  const availability = availabilityOf(stock);
  const maxQuantity = Math.max(1, Math.min(MAX_QUANTITY, stock?.available ?? 1));
  const canBuy = price !== undefined && (availability === "IN_STOCK" || availability === "LOW_STOCK");
  const inputId = `qty-${sku.sku}`;

  const add = () => {
    try {
      cart.add(sku.sku, quantity);
      setMessage({ ok: true, text: `Added ${quantity} × ${sku.name} to the cart.` });
    } catch (error) {
      setMessage({ ok: false, text: error instanceof CartFullError ? error.message : "Could not add to the cart." });
    }
  };

  return (
    <li className="sku-option">
      <div>
        <h3>{sku.name}</h3>
        <p className="sku-code">SKU {sku.sku}</p>
        <p className={availabilityClass(availability)} style={{ marginTop: "0.4rem" }}>
          {availabilityLabel(stock)}
        </p>
      </div>
      <p className="price">{price ? formatMoney(price.price, appConfig.locale) : "Price not available"}</p>
      <div className="buy">
        <div>
          <label htmlFor={inputId}>Quantity</label>
          <QuantityInput id={inputId} value={quantity} max={maxQuantity} disabled={!canBuy} onChange={setQuantity} />
        </div>
        <button type="button" className="accent" onClick={add} disabled={!canBuy} aria-label={`Add ${sku.name} to cart`}>
          Add to cart
        </button>
      </div>
      {message && (
        <p role={message.ok ? "status" : "alert"} className={message.ok ? "alert alert-ok" : "alert alert-error"}>
          {message.text} {message.ok && <Link to="/cart">Go to cart →</Link>}
        </p>
      )}
    </li>
  );
}
