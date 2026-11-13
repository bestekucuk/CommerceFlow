import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";
import { getProduct } from "../../services/api/productApi";
import { ProblemAlert } from "../../components/ProblemAlert";
import { StockEditor } from "../inventory/StockEditor";
import { PriceEditor } from "../pricing/PriceEditor";
import { StatusBadge } from "./ProductListPage";

export function ProductDetailPage() {
  const { productId = "" } = useParams();
  const query = useQuery({ queryKey: ["product", productId], queryFn: () => getProduct(productId) });

  if (query.isPending)
    return (
      <p role="status" className="card muted">
        Loading product…
      </p>
    );
  if (query.error) {
    return (
      <>
        <ProblemAlert error={query.error} context="The product could not be loaded." />
        <Link to="/products">Back to products</Link>
      </>
    );
  }

  const product = query.data;
  return (
    <section aria-labelledby="product-heading">
      <Link to="/products" className="breadcrumb">
        ← Back to products
      </Link>
      <div className="page-header">
        <div>
          <h2 id="product-heading">{product.name}</h2>
          {product.description && <p>{product.description}</p>}
        </div>
        <StatusBadge status={product.status} />
      </div>

      <div className="card">
        <dl className="meta-grid">
          <div>
            <dt>Status</dt>
            <dd>{product.status}</dd>
          </div>
          <div>
            <dt>SKUs</dt>
            <dd>{product.skus.length}</dd>
          </div>
          <div>
            <dt>Created</dt>
            <dd>{new Date(product.createdAt).toLocaleString()}</dd>
          </div>
          <div>
            <dt>Id</dt>
            <dd>
              <code>{product.id}</code>
            </dd>
          </div>
        </dl>
      </div>

      {product.skus.map((sku) => (
        <article key={sku.sku} className="card" aria-labelledby={`sku-${sku.sku}`}>
          <div className="sku-card-title">
            <span className="chip">{sku.sku}</span>
            <h3 id={`sku-${sku.sku}`}>
              <span className="visually-hidden">{sku.sku} </span>
              {sku.name}
            </h3>
          </div>
          <div className="editors">
            <PriceEditor sku={sku.sku} />
            <StockEditor sku={sku.sku} />
          </div>
        </article>
      ))}
    </section>
  );
}
