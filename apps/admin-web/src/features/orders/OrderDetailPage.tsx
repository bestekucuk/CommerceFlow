import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import { getOrder } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";
import { OrderError, OrderStatusBadge, rejectionText } from "./orderLabels";

export function OrderDetailPage() {
  const { orderId = "" } = useParams();
  const query = useQuery({ queryKey: ["orders", orderId], queryFn: () => getOrder(orderId),
    // a PENDING order is still moving through the saga; final states are not polled
    refetchInterval: (q) => (q.state.data?.status === "PENDING" ? 5000 : false),
  });
  const order = query.data;
  const notFound = query.error instanceof ApiError && (query.error.status === 404 || query.error.status === 400);
  const money = (value: { amountMinor: number; currency: string }) => formatMoney(value, appConfig.locale);
  const when = (value: string) => new Date(value).toLocaleString(appConfig.locale);

  return (
    <section aria-labelledby="order-heading">
      <Link to="/orders" className="breadcrumb">
        ← Back to orders
      </Link>
      <div className="page-header">
        <div>
          <h2 id="order-heading">Order</h2>
          <p>
            <code>{orderId}</code>
          </p>
        </div>
      </div>
      {query.isPending && (
        <p role="status" className="card muted">
          Loading order…
        </p>
      )}
      {notFound && (
        <div role="alert" className="alert alert-warning">
          This order does not exist.
        </div>
      )}
      {query.error && !notFound && <OrderError error={query.error} context="The order could not be loaded." />}
      {order && (
        <>
          <div className="card">
            <dl className="meta-grid">
              <div>
                <dt>Status</dt>
                <dd>
                  <OrderStatusBadge status={order.status} />
                </dd>
              </div>
              {rejectionText(order.rejectionReason) && (
                <div>
                  <dt>Rejection reason</dt>
                  <dd>{rejectionText(order.rejectionReason)}</dd>
                </div>
              )}
              <div>
                <dt>Total</dt>
                <dd>{money(order.total)}</dd>
              </div>
              <div>
                <dt>Placed</dt>
                <dd>{when(order.createdAt)}</dd>
              </div>
              <div>
                <dt>Last update</dt>
                <dd>{when(order.updatedAt)}</dd>
              </div>
            </dl>
          </div>
          <div className="card card-flush">
            <table className="data-table">
              <caption className="visually-hidden">Order lines</caption>
              <thead>
                <tr>
                  <th scope="col">SKU</th>
                  <th scope="col">Quantity</th>
                  <th scope="col">Unit price</th>
                  <th scope="col">Line total</th>
                </tr>
              </thead>
              <tbody>
                {order.lines.map((line) => (
                  <tr key={line.sku}>
                    <td>{line.sku}</td>
                    <td>{line.quantity}</td>
                    <td>{money(line.unitPrice)}</td>
                    <td>{money(line.lineTotal)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  );
}
