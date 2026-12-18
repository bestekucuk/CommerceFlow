import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useStaff } from "../../hooks/useStaff";
import { ApiError } from "../../services/api/http";
import { listProducts } from "../../services/api/productApi";
import { ProblemAlert } from "../../components/ProblemAlert";

const PAGE_SIZE = 50;

export function ProductListPage() {
  const { can } = useStaff();
  const [params, setParams] = useSearchParams();
  const cursor = params.get("cursor");
  const query = useQuery({
    queryKey: ["products", { cursor }],
    queryFn: () => listProducts({ limit: PAGE_SIZE, cursor }),
    placeholderData: keepPreviousData,
  });

  const listMissing = query.error instanceof ApiError && (query.error.status === 404 || query.error.status === 405);
  const nextCursor = query.data?.nextCursor ?? null;

  return (
    <section aria-labelledby="products-heading">
      <div className="page-header">
        <div>
          <h2 id="products-heading">Products</h2>
          <p>Catalog items, their SKUs and lifecycle status.</p>
        </div>
        {can("catalog-admin") && (
          <Link to="/products/new" className="button">
            + Create a product
          </Link>
        )}
      </div>
      {query.isPending && (
        <p role="status" className="card muted">
          Loading products…
        </p>
      )}
      {query.error &&
        (listMissing ? (
          <div role="alert" className="alert alert-warning">
            product-service does not offer the product list yet (GET /v1/products). Open a product by its id below.
          </div>
        ) : (
          <ProblemAlert error={query.error} context="Products could not be loaded." />
        ))}
      {query.data && query.data.items.length === 0 && <p className="card empty">No products yet.</p>}
      {query.data && query.data.items.length > 0 && (
        <div className="card card-flush">
        <table aria-busy={query.isFetching} className="data-table">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">SKUs</th>
              <th scope="col">Status</th>
              <th scope="col">Created</th>
            </tr>
          </thead>
          <tbody>
            {query.data.items.map((product) => (
              <tr key={product.id}>
                <td>
                  <Link to={`/products/${product.id}`}>{product.name}</Link>
                </td>
                <td>
                  <span className="sku-chips">
                    {product.skus.map((s) => (
                      <span key={s.sku} className="chip">
                        {s.sku}
                      </span>
                    ))}
                  </span>
                </td>
                <td>
                  <StatusBadge status={product.status} />
                </td>
                <td className="muted">{new Date(product.createdAt).toLocaleString()}</td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      )}
      <div className="row">
        {cursor && (
          <button type="button" className="secondary" onClick={() => setParams({})}>
            First page
          </button>
        )}
        {nextCursor && (
          <button type="button" onClick={() => setParams({ cursor: nextCursor })}>
            Next page
          </button>
        )}
      </div>
      <OpenById />
    </section>
  );
}

export function StatusBadge({ status }: { status: string }) {
  return <span className={`badge ${status === "ACTIVE" ? "badge-success" : "badge-neutral"}`}>{status}</span>;
}

const UUID =/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function OpenById() {
  const navigate = useNavigate();
  const [id, setId] = useState("");
  const [invalid, setInvalid] = useState(false);
  const onSubmit = (event: FormEvent) => {
    event.preventDefault();
    const trimmed = id.trim();
    if (!UUID.test(trimmed)) {
      setInvalid(true);
      return;
    }
    navigate(`/products/${trimmed}`);
  };
  return (
    <form onSubmit={onSubmit} noValidate className="card">
      <label htmlFor="open-product-id">Open product by id</label>
      <div className="inline-form two">
        <input
          id="open-product-id"
          value={id}
          placeholder="e.g. 0b8f3c1e-8a65-4c3b-9d1a-1b2c3d4e5f60"
          aria-invalid={invalid}
          aria-describedby={invalid ? "open-product-id-error" : undefined}
          onChange={(e) => {
            setId(e.target.value);
            setInvalid(false);
          }}
        />
        <button type="submit" className="secondary">
          Open
        </button>
      </div>
      {invalid && (
        <p id="open-product-id-error" className="field-error">
          Enter a product id (UUID).
        </p>
      )}
    </form>
  );
}
