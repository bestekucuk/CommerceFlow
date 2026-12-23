import { useQuery, type QueryKey } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import {
  getOrder,
  isAwaitingCancellation,
  isAwaitingRefund,
  isTerminal,
  type Order,
  type OrderStatus,
} from "../../services/api/orderApi";
import { appConfig } from "../../services/config";
import { CancelOrder } from "./CancelOrder";

/** How long the page keeps asking for a refund before it leaves that to the customer. */
const REFUND_POLL_LIMIT_MS = 120_000;
/** An undecided cancellation is asked about often for this long, then less often. */
const CANCELLATION_FAST_POLL_MS = 120_000;
const CANCELLATION_SLOW_POLL_INTERVAL_MS = 20_000;

type OrderStatusPageProps = {
  pollIntervalMs?: number;
  refundPollLimitMs?: number;
  cancellationFastPollMs?: number;
  slowPollIntervalMs?: number;
};

export function OrderStatusPage({
  pollIntervalMs = appConfig.orderPollIntervalMs,
  refundPollLimitMs = REFUND_POLL_LIMIT_MS,
  cancellationFastPollMs = CANCELLATION_FAST_POLL_MS,
  slowPollIntervalMs = CANCELLATION_SLOW_POLL_INTERVAL_MS,
}: OrderStatusPageProps) {
  const { orderId = "" } = useParams();
  const auth = useAuth();
  const [refundWaitOver, setRefundWaitOver] = useState(false);
  const [decisionIsSlow, setDecisionIsSlow] = useState(false);
  // The signed-in customer is part of the key, see below.
  const queryKey = ["order", orderId, auth.user?.sub ?? null];
  const order = useQuery({
    // An order placed while signed in is visible to its owner only (others get 404), so wait
    // until the session is restored and ask again when somebody signs in or out.
    queryKey,
    enabled: auth.status !== "restoring",
    queryFn: () => getOrder(orderId),
    // Poll while the saga runs (stock reservation, payment), while shipping decides about a
    // cancellation (less often after a while), and for a limited time while a refund is open.
    refetchInterval: (query) => {
      const data = query.state.data;
      if (isAwaitingCancellation(data)) return decisionIsSlow ? slowPollIntervalMs : pollIntervalMs;
      const waiting = !isTerminal(data?.status) || (isAwaitingRefund(data) && !refundWaitOver);
      return waiting ? pollIntervalMs : false;
    },
    refetchIntervalInBackground: false,
    // coming back to the tab is handled below, only while the order is waiting
    refetchOnWindowFocus: false,
  });
  const { refetch } = order;

  const awaitingDecision = isAwaitingCancellation(order.data);
  useEffect(() => {
    setDecisionIsSlow(false);
    if (!awaitingDecision) return undefined;
    const timer = setTimeout(() => setDecisionIsSlow(true), cancellationFastPollMs);
    return () => clearTimeout(timer);
  }, [awaitingDecision, orderId, cancellationFastPollMs]);

  const awaitingRefund = isAwaitingRefund(order.data);
  useEffect(() => {
    setRefundWaitOver(false);
    if (!awaitingRefund) return undefined;
    // The limit also runs while the tab is hidden and polling pauses: ask once more at its end.
    const timer = setTimeout(() => {
      setRefundWaitOver(true);
      void refetch();
    }, refundPollLimitMs);
    return () => clearTimeout(timer);
  }, [awaitingRefund, orderId, refundPollLimitMs, refetch]);

  // Polling pauses in a hidden tab (and may have ended meanwhile): look again on return.
  const waiting = order.data !== undefined && (!isTerminal(order.data.status) || awaitingDecision || awaitingRefund);
  useEffect(() => {
    if (!waiting) return undefined;
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") void refetch();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, [waiting, refetch]);

  return (
    <section aria-labelledby="order-heading" style={{ maxWidth: 720, margin: "0 auto" }}>
      <h2 id="order-heading" className="visually-hidden">
        Your order
      </h2>
      {order.isPending && (
        <p role="status" className="panel muted">
          Loading your order…
        </p>
      )}
      {order.error && !order.data && <ProblemAlert error={order.error} context="The order could not be loaded." />}
      {order.error && order.data && (
        <ProblemAlert
          error={order.error}
          context="The order could not be refreshed, so what you see may be out of date."
        />
      )}
      {order.error instanceof ApiError && order.error.status === 404 && !order.data && auth.status === "anonymous" && (
        <p className="panel">
          Did you order with your account?{" "}
          <button type="button" className="link-inline" onClick={() => void auth.signIn(`/orders/${orderId}`)}>
            Sign in
          </button>{" "}
          to see the order.
        </p>
      )}
      {order.data && (
        <OrderView
          key={orderId}
          order={order.data}
          queryKey={queryKey}
          refundWaitOver={refundWaitOver}
          checking={order.isFetching}
          onCheckRefund={() => void refetch()}
        />
      )}
      <p className="order-id" style={{ textAlign: "center" }}>
        Order number {orderId} · keep this page address to check the status later
      </p>
      <p style={{ textAlign: "center" }}>
        <Link to="/" className="button secondary">
          Continue shopping
        </Link>
      </p>
    </section>
  );
}

const icons: Record<OrderStatus, JSX.Element> = {
  PENDING: (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
      <path d="M12 3a9 9 0 1 0 9 9" />
    </svg>
  ),
  CONFIRMED: (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
      <path d="m5 12.5 4.5 4.5L19 7.5" />
    </svg>
  ),
  REJECTED: (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round">
      <path d="M7 7l10 10M17 7 7 17" />
    </svg>
  ),
  CANCELLED: (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round">
      <circle cx="12" cy="12" r="8.5" />
      <path d="m6 18 12-12" />
    </svg>
  ),
};

function rejectionText(reason: Order["rejectionReason"]): string {
  switch (reason) {
    case "OUT_OF_STOCK":
      return "One of your items is no longer in stock in the quantity you asked for.";
    case "PAYMENT_FAILED":
      return "The payment was declined.";
    case "TIMEOUT":
      return "We could not finish your order in time. Please try again.";
    default:
      return "Your order could not be completed.";
  }
}

type OrderViewProps = {
  order: Order;
  queryKey: QueryKey;
  refundWaitOver: boolean;
  checking: boolean;
  onCheckRefund: () => void;
};

function OrderView({ order, queryKey, refundWaitOver, checking, onCheckRefund }: OrderViewProps) {
  const locale = appConfig.locale;
  const statusRef = useRef<HTMLDivElement>(null);
  const requested = isAwaitingCancellation(order);
  // While shipping decides, the order looks like something in progress.
  const look: OrderStatus = requested ? "PENDING" : order.status;
  const total = formatMoney(order.total, locale);
  const refundedAt = order.cancellation?.refundedAt;
  return (
    <div className="panel">
      <div className={`order-hero status-${look.toLowerCase()}`}>
        <div className="status-icon" aria-hidden="true">
          {icons[look]}
        </div>
        <div role="status" aria-live="polite" ref={statusRef} tabIndex={-1}>
          {order.status === "PENDING" && (
            <>
              <strong>Processing.</strong>
              <p>We are reserving your items and authorizing the payment. This page updates automatically.</p>
            </>
          )}
          {requested && (
            <>
              <strong>Cancellation requested.</strong>
              <p>
                We are checking whether your parcel has already left. Your order stays confirmed until then. This page
                updates automatically.
              </p>
            </>
          )}
          {order.status === "CONFIRMED" && !requested && (
            <>
              <strong>Confirmed.</strong>
              <p>
                {order.cancellation?.status === "REFUSED"
                  ? "Your order could not be cancelled: it is already on its way."
                  : "Thank you, your order is confirmed."}
              </p>
            </>
          )}
          {order.status === "CANCELLED" && (
            <>
              <strong>Cancelled.</strong>
              <p>
                {refundedAt
                  ? `${total} was refunded on ${new Date(refundedAt).toLocaleDateString(locale)}.`
                  : refundWaitOver
                    ? `Your refund of ${total} is on its way but not completed yet. Check again later.`
                    : `Your refund of ${total} is on its way. This page updates automatically.`}
              </p>
            </>
          )}
          {order.status === "REJECTED" && (
            <>
              <strong>Not completed.</strong>
              <p>
                {rejectionText(order.rejectionReason)} You have not been charged.
              </p>
            </>
          )}
        </div>
      </div>

      {order.status === "CANCELLED" && !refundedAt && refundWaitOver && (
        <p style={{ textAlign: "center" }}>
          <button type="button" className="secondary" disabled={checking} onClick={onCheckRefund}>
            Check refund again
          </button>
        </p>
      )}

      <Steps status={order.status} />

      <table>
        <thead>
          <tr>
            <th scope="col">Item</th>
            <th scope="col">Quantity</th>
            <th scope="col">Line total</th>
          </tr>
        </thead>
        <tbody>
          {order.lines.map((line) => (
            <tr key={line.sku}>
              <th scope="row">
                <code>{line.sku}</code>
              </th>
              <td>{line.quantity}</td>
              <td>{formatMoney(line.lineTotal, locale)}</td>
            </tr>
          ))}
        </tbody>
        <tfoot>
          <tr>
            <th scope="row" colSpan={2}>
              Total
            </th>
            <td>
              <strong>{formatMoney(order.total, locale)}</strong>
            </td>
          </tr>
        </tfoot>
      </table>

      <CancelOrder order={order} queryKey={queryKey} statusRef={statusRef} />
    </div>
  );
}

/** Visual progress of the order saga; the status text above is the accessible source of truth. */
function Steps({ status }: { status: OrderStatus }) {
  const last = status === "REJECTED" ? "Not completed" : status === "CANCELLED" ? "Cancelled" : "Confirmed";
  const lastClass = { PENDING: "", CONFIRMED: "done", REJECTED: "failed", CANCELLED: "cancelled" }[status];
  return (
    <ol className="steps" aria-hidden="true">
      <li className="done">Placed</li>
      <li className={status === "PENDING" ? "current" : "done"}>Stock &amp; payment</li>
      <li className={lastClass}>{last}</li>
    </ol>
  );
}
