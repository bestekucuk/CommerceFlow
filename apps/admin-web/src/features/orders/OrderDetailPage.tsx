import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import { getOrder } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";
import { awaitsCancellationOutcome, OrderCancellation } from "./OrderCancellation";
import { OrderError, OrderStatusBadge, rejectionText } from "./orderLabels";

const PENDING_POLL_MS = 5000;
const CANCELLATION_POLL_MS = 3000;
/** How long the decision and the refund are awaited before the staff member has to ask again. */
const CANCELLATION_POLL_LIMIT_MS = 120_000;

export function OrderDetailPage() {
  const { orderId = "" } = useParams();
  // keyed, so that nothing about one order's cancellation carries over to another
  return <OrderDetail key={orderId} orderId={orderId} />;
}

function OrderDetail({ orderId }: { orderId: string }) {
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const [pollingStopped, setPollingStopped] = useState(false);
  // bumped by "Check again" to start another polling period
  const [pollingRound, setPollingRound] = useState(0);
  const query = useQuery({ queryKey: ["orders", orderId], queryFn: () => getOrder(orderId),
    // a PENDING order is still moving through the saga, and a cancellation is decided and refunded later
    refetchInterval: (q) => {
      if (q.state.data?.status === "PENDING") return PENDING_POLL_MS;
      return awaitsCancellationOutcome(q.state.data) && !pollingStopped ? CANCELLATION_POLL_MS : false;
    },
  });
  const order = query.data;
  const awaiting = awaitsCancellationOutcome(order);

  const { refetch } = query;
  const cancellationStatus = order?.cancellation?.status;

  // the decision and, once accepted, the refund each get a full period
  useEffect(() => {
    setPollingStopped(false);
    if (!awaiting) return undefined;
    const timer = setTimeout(() => {
      setPollingStopped(true);
      // polling pauses in a hidden tab while this clock runs, so look once more
      void refetch();
    }, CANCELLATION_POLL_LIMIT_MS);
    return () => clearTimeout(timer);
  }, [awaiting, cancellationStatus, pollingRound, refetch]);

  useEffect(() => {
    if (!awaiting) return undefined;
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") void refetch();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, [awaiting, refetch]);

  // the list shows the status too: re-read it whenever this order's status or cancellation moves
  const listState = order ? `${order.status} ${order.cancellation?.status ?? ""}` : undefined;
  useEffect(() => {
    if (listState) void queryClient.invalidateQueries({ queryKey: ["orders"], exact: true });
  }, [listState, queryClient]);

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
      {query.error && !notFound && (
        <OrderError
          error={query.error}
          context={order ? "The order could not be refreshed, so it may be out of date." : "The order could not be loaded."}
        />
      )}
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
          <OrderCancellation
            order={order}
            confirming={confirming}
            onConfirmingChange={setConfirming}
            pollingStopped={pollingStopped}
            checking={query.isFetching}
            onCheckAgain={() => {
              setPollingRound((round) => round + 1);
              void query.refetch();
            }}
          />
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
