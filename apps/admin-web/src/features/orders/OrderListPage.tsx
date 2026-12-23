import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { formatMoney } from "../../lib/money";
import { listOrders } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";
import { ProblemAlert } from "../../components/ProblemAlert";
import { OrderError, OrderStatusBadge, rejectionText } from "./orderLabels";

const PAGE_SIZE = 20;

export function OrderListPage() {
  const query = useInfiniteQuery({
    queryKey: ["orders"],
    queryFn: ({ pageParam }) => listOrders({ limit: PAGE_SIZE, cursor: pageParam }),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.nextCursor,
  });
  const orders = query.data?.pages.flatMap((page) => page.items) ?? [];

  return (
    <section aria-labelledby="orders-heading">
      <div className="page-header">
        <div>
          <h2 id="orders-heading">Orders</h2>
          <p>Orders of all customers, newest first.</p>
        </div>
        <button type="button" className="secondary" disabled={query.isFetching} onClick={() => void query.refetch()}>
          Refresh
        </button>
      </div>
      {query.isPending && (
        <p role="status" className="card muted">
          Loading orders…
        </p>
      )}
      {query.error && !query.isFetchNextPageError && <OrderError error={query.error} context="Orders could not be loaded." />}
      {query.data && orders.length === 0 && <p className="card empty">No orders yet.</p>}
      {orders.length > 0 && (
        <div className="card card-flush">
          <table aria-busy={query.isFetching} className="data-table">
            <thead>
              <tr>
                <th scope="col">Order</th>
                <th scope="col">Status</th>
                <th scope="col">Items</th>
                <th scope="col">Total</th>
                <th scope="col">Placed</th>
              </tr>
            </thead>
            <tbody>
              {orders.map((order) => (
                <tr key={order.orderId}>
                  <td>
                    <Link to={`/orders/${order.orderId}`}>{order.orderId}</Link>
                  </td>
                  <td>
                    <OrderStatusBadge status={order.status} />
                    {rejectionText(order.rejectionReason) && <span className="muted"> {rejectionText(order.rejectionReason)}</span>}
                  </td>
                  <td>{order.itemCount}</td>
                  <td>{formatMoney(order.total, appConfig.locale)}</td>
                  <td className="muted">{new Date(order.createdAt).toLocaleString(appConfig.locale)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {query.isFetchNextPageError && <ProblemAlert error={query.error} context="More orders could not be loaded." />}
      {query.hasNextPage && (
        <div className="row">
          <button type="button" className="secondary" disabled={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
            {query.isFetchingNextPage ? "Loading…" : "Load more"}
          </button>
        </div>
      )}
    </section>
  );
}
