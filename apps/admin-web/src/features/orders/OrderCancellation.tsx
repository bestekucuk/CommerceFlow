import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { ProblemAlert } from "../../components/ProblemAlert";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import { cancelOrder, type CancellationStatus, type Order } from "../../services/api/orderApi";
import { appConfig } from "../../services/config";

const CANCELLATION_LABEL: Record<CancellationStatus, string> = {
  REQUESTED: "Requested",
  ACCEPTED: "Accepted",
  REFUSED: "Refused (already dispatched)",
};

/** A hint for showing the button only; order-service decides. */
export function isCancellable(order: Order): boolean {
  return order.status === "CONFIRMED" && !order.cancellation && (order.shipment?.status ?? "CREATED") === "CREATED";
}

/** The answer (decision or refund) is still outstanding, so the order is worth polling. */
export function awaitsCancellationOutcome(order: Order | undefined): boolean {
  const cancellation = order?.cancellation;
  if (!cancellation) return false;
  return cancellation.status === "REQUESTED" || (cancellation.status === "ACCEPTED" && !cancellation.refundedAt);
}

function outcomeText(order: Order): string {
  switch (order.cancellation?.status) {
    case "REQUESTED":
      return "Cancellation requested. Waiting for shipping to confirm that the parcel has not left.";
    case "ACCEPTED":
      return order.cancellation.refundedAt
        ? "The order is cancelled and the full amount has been refunded."
        : "The order is cancelled. The refund is pending.";
    case "REFUSED":
      return "Cancellation refused: the parcel was already dispatched. The order stays confirmed and is not refunded.";
    default:
      return "";
  }
}

function CancellationError({ error }: { error: unknown }) {
  const status = error instanceof ApiError ? error.status : undefined;
  const code = error instanceof ApiError ? error.problemCode : undefined;
  let message: string | null = null;
  if (code === "order-already-dispatched") {
    message = "The parcel has already left, so this order can no longer be cancelled.";
  } else if (code === "order-not-cancellable") {
    message = "Only a confirmed order can be cancelled. This one is still pending or was rejected.";
  } else if (status === 403) {
    message = "You do not have permission to cancel this order. This needs the role order-admin.";
  } else if (status === 404) {
    message = "The order was not found, so nothing was cancelled.";
  } else if (status === 503) {
    message = "The order is busy or the service is unavailable. Try again in a moment.";
  }
  if (message) {
    return (
      <div role="alert" className="alert alert-error">
        {message}
      </div>
    );
  }
  // without an answer, or after a server error, the request may still have been recorded
  const unknown = status === undefined || status >= 500;
  return (
    <>
      <ProblemAlert error={error} context={unknown ? "The cancellation could not be confirmed." : "The cancellation was not accepted."} />
      {unknown && (
        <p className="hint">The request may or may not have arrived. Trying again is safe: an order is cancelled only once.</p>
      )}
    </>
  );
}

function ConfirmDialog({ amount, onConfirm, onClose }: { amount: string; onConfirm: () => void; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const keep = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    const element = dialog.current;
    if (element && !element.open) element.showModal();
    // the harmless choice gets the focus
    keep.current?.focus();
  }, []);

  return (
    <dialog
      ref={dialog}
      className="confirm-dialog"
      aria-labelledby="cancel-dialog-title"
      aria-describedby="cancel-dialog-text"
      // Escape
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClose={onClose}
    >
      <h3 id="cancel-dialog-title">Cancel this order?</h3>
      <p id="cancel-dialog-text">
        The whole order is cancelled and the full amount of {amount} is refunded. This cannot be undone.
      </p>
      <div className="row">
        <button ref={keep} type="button" className="secondary" onClick={onClose}>
          Keep order
        </button>
        <button type="button" onClick={onConfirm}>
          Cancel whole order
        </button>
      </div>
    </dialog>
  );
}

type Props = {
  order: Order;
  confirming: boolean;
  onConfirmingChange: (confirming: boolean) => void;
  /** Automatic polling has given up; offer a manual check. */
  pollingStopped: boolean;
  checking: boolean;
  onCheckAgain: () => void;
};

export function OrderCancellation({ order, confirming, onConfirmingChange, pollingStopped, checking, onCheckAgain }: Props) {
  const queryClient = useQueryClient();
  const heading = useRef<HTMLHeadingElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const queryKey = ["orders", order.orderId];

  // Focus moves only once the modal dialog is gone: while it is open the rest of the page is inert.
  const focusAfterDialog = useRef<"trigger" | "heading" | null>(null);
  useEffect(() => {
    if (confirming || !focusAfterDialog.current) return;
    (focusAfterDialog.current === "trigger" ? trigger : heading).current?.focus();
    focusAfterDialog.current = null;
  }, [confirming]);

  const cancel = useMutation({
    mutationFn: () => cancelOrder(order.orderId),
    // offline it fails at once; a paused request would be sent later, when nobody expects it
    networkMode: "always",
    // a read that started before the request must not overwrite its answer
    onMutate: () => queryClient.cancelQueries({ queryKey, exact: true }),
    // nor may one that started while the request was on its way
    onSuccess: async (accepted) => {
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(queryKey, accepted);
    },
    // after a refusal or a lost answer the order shows what really happened
    onError: () => void queryClient.invalidateQueries({ queryKey, exact: true }),
  });

  const cancellation = order.cancellation;
  const cancellable = isCancellable(order);
  if (!cancellation && !cancellable && !cancel.error) return null;

  const when = (value: string) => new Date(value).toLocaleString(appConfig.locale);
  const refunded = () => {
    if (cancellation?.refundedAt) return when(cancellation.refundedAt);
    if (cancellation?.status === "REFUSED") return "Not refunded";
    return cancellation?.status === "ACCEPTED" ? "Pending" : "Not yet";
  };

  const close = () => {
    focusAfterDialog.current = "trigger";
    onConfirmingChange(false);
  };
  const confirm = () => {
    // the button is disabled or gone from here on, so the focus moves to the section
    focusAfterDialog.current = "heading";
    onConfirmingChange(false);
    cancel.mutate();
  };

  return (
    <section className="card" aria-labelledby="cancellation-heading">
      <h3 id="cancellation-heading" ref={heading} tabIndex={-1}>
        Cancellation
      </h3>
      {cancellation && (
        <dl className="meta-grid">
          <div>
            <dt>Cancellation status</dt>
            <dd>{CANCELLATION_LABEL[cancellation.status]}</dd>
          </div>
          <div>
            <dt>Requested</dt>
            <dd>{when(cancellation.requestedAt)}</dd>
          </div>
          <div>
            <dt>Refunded</dt>
            <dd>{refunded()}</dd>
          </div>
        </dl>
      )}
      <p role="status">{outcomeText(order)}</p>
      {pollingStopped && awaitsCancellationOutcome(order) && (
        <div>
          <p>Automatic checking has stopped without a final answer. Check again later.</p>
          <button
            type="button"
            className="secondary"
            disabled={checking}
            onClick={() => {
              // the button goes away while polling runs again
              heading.current?.focus();
              onCheckAgain();
            }}
          >
            {checking ? "Checking…" : "Check again"}
          </button>
        </div>
      )}
      {!cancellation && cancel.error && <CancellationError error={cancel.error} />}
      {cancellable && (
        <button ref={trigger} type="button" disabled={cancel.isPending} onClick={() => onConfirmingChange(true)}>
          {cancel.isPending ? "Sending…" : "Cancel order"}
        </button>
      )}
      {confirming && cancellable && (
        <ConfirmDialog amount={formatMoney(order.total, appConfig.locale)} onConfirm={confirm} onClose={close} />
      )}
    </section>
  );
}
