import { ApiError } from "../../services/api/http";
import type { OrderStatus } from "../../services/api/orderApi";
import { ProblemAlert } from "../../components/ProblemAlert";

const STATUS_CLASS: Record<OrderStatus, string> = {
  PENDING: "badge-neutral",
  CONFIRMED: "badge-success",
  REJECTED: "badge-danger",
  CANCELLED: "badge-neutral",
};

export function OrderStatusBadge({ status }: { status: OrderStatus }) {
  return <span className={`badge ${STATUS_CLASS[status]}`}>{status}</span>;
}

const REASONS: Record<string, string> = {
  OUT_OF_STOCK: "Out of stock",
  PAYMENT_FAILED: "Payment failed",
  TIMEOUT: "Timed out",
};

export function rejectionText(reason: string | null | undefined): string | null {
  return reason ? (REASONS[reason] ?? reason) : null;
}

/** 403 means the token lacks the role (the page guard is only a convenience). */
export function OrderError({ error, context }: { error: unknown; context: string }) {
  if (error instanceof ApiError && error.status === 403) {
    return (
      <div role="alert" className="alert alert-warning">
        You do not have permission to read orders. This needs the role <code>order-admin</code>.
      </div>
    );
  }
  return <ProblemAlert error={error} context={context} />;
}
