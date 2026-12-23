import { useInfiniteQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { formatMoney } from "../../lib/money";
import { listOrders, type OrderStatus } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";

const statusLabel: Record<OrderStatus, string> = {
  PENDING: "Being processed",
  CONFIRMED: "Confirmed",
  REJECTED: "Rejected",
  CANCELLED: "Cancelled",
};

/** The signed-in customer's own orders, newest first, with a "load more" button (keyset cursor). */
export function OrderHistoryPage() {
  const auth = useAuth();
  const sub = auth.status === "authenticated" ? auth.user?.sub : undefined;
  const orders = useInfiniteQuery({
    queryKey: ["orders", sub ?? null],
    enabled: sub !== undefined,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam }) => listOrders(pageParam),
    getNextPageParam: (last) => last.nextCursor,
    retry: false,
  });
  const locale = appConfig.locale;
  const items = orders.data?.pages.flatMap((page) => page.items) ?? [];
  const loadMoreFailed = orders.isFetchNextPageError;
  const [announcement, setAnnouncement] = useState("");

  // The button disappears after the last page: move focus to the first new order instead of losing it.
  const loadMore = async () => {
    const result = await orders.fetchNextPage();
    const added = result.data?.pages.at(-1)?.items ?? [];
    if (result.isError || added.length === 0) return;
    setAnnouncement(`${added.length} more ${added.length === 1 ? "order" : "orders"} loaded`);
    setTimeout(() => document.getElementById(`order-${added[0]?.orderId}`)?.focus(), 0);
  };

  return (
    <section aria-labelledby="orders-heading" style={{ maxWidth: 720, margin: "0 auto" }}>
      <Link to="/account" className="back-link">
        ← Back to account
      </Link>
      <h2 id="orders-heading">Your orders</h2>

      {auth.status === "restoring" && (
        <p role="status" className="panel muted">
          Checking your session…
        </p>
      )}
      {(auth.status === "anonymous" || auth.status === "disabled") && (
        <div className="panel">
          <p>Sign in to see your orders. Orders placed as a guest are not listed; open them with their link.</p>
          {auth.status === "anonymous" && (
            <button type="button" onClick={() => void auth.signIn("/orders")}>
              Sign in
            </button>
          )}
        </div>
      )}

      {sub !== undefined && orders.isPending && (
        <p role="status" className="panel muted">
          Loading your orders…
        </p>
      )}
      {orders.isError && !loadMoreFailed && (
        <>
          <ProblemAlert error={orders.error} context="Your orders could not be loaded." />
          <button type="button" className="secondary" onClick={() => void orders.refetch()}>
            Try again
          </button>
        </>
      )}
      {orders.data && items.length === 0 && (
        <div className="panel empty-state">
          <p>You have not placed any orders yet.</p>
          <Link to="/" className="button">
            Browse products
          </Link>
        </div>
      )}
      {items.length > 0 && (
        <ul className="order-list" aria-label="Orders, newest first">
          {items.map((order) => (
            <li key={order.orderId} className="panel order-row">
              <div>
                <Link id={`order-${order.orderId}`} to={`/orders/${encodeURIComponent(order.orderId)}`}>
                  Order from {new Date(order.createdAt).toLocaleDateString(locale)}
                  <span className="visually-hidden"> {order.orderId}</span>
                </Link>
                <div className="muted small">
                  {order.itemCount} {order.itemCount === 1 ? "item" : "items"} · {statusLabel[order.status]}
                </div>
              </div>
              <strong>{formatMoney(order.total, locale)}</strong>
            </li>
          ))}
        </ul>
      )}
      {/* announces new orders to screen readers; the text changes only after "load more" */}
      <p role="status" className="visually-hidden">
        {announcement}
      </p>
      {orders.hasNextPage && (
        <>
          {loadMoreFailed && <ProblemAlert error={orders.error} context="More orders could not be loaded." />}
          <button type="button" className="secondary" disabled={orders.isFetchingNextPage} onClick={() => void loadMore()}>
            {orders.isFetchingNextPage ? "Loading…" : loadMoreFailed ? "Try again" : "Load more"}
          </button>
        </>
      )}
    </section>
  );
}
