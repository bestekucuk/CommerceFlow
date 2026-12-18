import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import { getOrder, isTerminal, type Order, type OrderStatus } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";

export function OrderStatusPage({ pollIntervalMs = appConfig.orderPollIntervalMs }: { pollIntervalMs?: number }) {
  const { orderId = "" } = useParams();
  const auth = useAuth();
  const order = useQuery({
    // An order placed while signed in is visible to its owner only (others get 404), so wait
    // until the session is restored and ask again when somebody signs in or out.
    queryKey: ["order", orderId, auth.user?.sub ?? null],
    enabled: auth.status !== "restoring",
    queryFn: () => getOrder(orderId),
    // Poll while the saga runs (stock reservation, payment); stop at CONFIRMED / REJECTED.
    refetchInterval: (query) => (isTerminal(query.state.data?.status) ? false : pollIntervalMs),
    refetchIntervalInBackground: false,
  });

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
      {order.error instanceof ApiError && order.error.status === 404 && !order.data && auth.status === "anonymous" && (
        <p className="panel">
          Did you order with your account?{" "}
          <button type="button" className="link-inline" onClick={() => void auth.signIn(`/orders/${orderId}`)}>
            Sign in
          </button>{" "}
          to see the order.
        </p>
      )}
      {order.data && <OrderView order={order.data} />}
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

function OrderView({ order }: { order: Order }) {
  const locale = appConfig.locale;
  return (
    <div className="panel">
      <div className={`order-hero status-${order.status.toLowerCase()}`}>
        <div className="status-icon" aria-hidden="true">
          {icons[order.status]}
        </div>
        <div role="status" aria-live="polite">
          {order.status === "PENDING" && (
            <>
              <strong>Processing.</strong>
              <p>We are reserving your items and authorizing the payment. This page updates automatically.</p>
            </>
          )}
          {order.status === "CONFIRMED" && (
            <>
              <strong>Confirmed.</strong>
              <p>Thank you, your order is confirmed.</p>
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
    </div>
  );
}

/** Visual progress of the order saga; the status text above is the accessible source of truth. */
function Steps({ status }: { status: OrderStatus }) {
  const last = status === "REJECTED" ? "Not completed" : "Confirmed";
  const lastClass = status === "CONFIRMED" ? "done" : status === "REJECTED" ? "failed" : "";
  return (
    <ol className="steps" aria-hidden="true">
      <li className="done">Placed</li>
      <li className={status === "PENDING" ? "current" : "done"}>Stock &amp; payment</li>
      <li className={lastClass}>{last}</li>
    </ol>
  );
}
