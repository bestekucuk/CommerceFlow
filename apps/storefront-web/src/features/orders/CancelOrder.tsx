import { useMutation, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { ApiError } from "../../services/api/http";
import { cancelOrder, isCancellable, type Order } from "../../services/api/orderApi";

type CancelOrderProps = {
  order: Order;
  /** The page's query for this order, updated with the answer. */
  queryKey: QueryKey;
  /** Gets the focus when the buttons are gone. */
  statusRef: RefObject<HTMLElement>;
};

/**
 * "Cancel order" with a confirmation step. Stays mounted when the order is no longer
 * cancellable, so that it can still explain why a request was refused.
 */
export function CancelOrder({ order, queryKey, statusRef }: CancelOrderProps) {
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  // isPending reaches the buttons a moment late; this stops a second click right away
  const sending = useRef(false);
  const cancel = useMutation({
    mutationFn: cancelOrder,
    // fail at once when offline instead of sending the cancellation later, unnoticed
    networkMode: "always",
    onSuccess: async (accepted) => {
      // an older answer still on its way must not overwrite this one
      await queryClient.cancelQueries({ queryKey });
      queryClient.setQueryData(queryKey, accepted);
    },
    // whatever went wrong, show the order as it is now; a lost answer may have been accepted
    onError: () => void queryClient.invalidateQueries({ queryKey }),
    onSettled: () => {
      sending.current = false;
    },
  });

  useEffect(() => {
    if (cancel.status !== "success" && cancel.status !== "error") return;
    setConfirming(false);
    setTimeout(() => (document.getElementById("cancel-order") ?? statusRef.current)?.focus(), 0);
  }, [cancel.status, statusRef]);

  const status = cancel.error instanceof ApiError ? cancel.error.status : undefined;
  const offered = isCancellable(order) && status !== 409 && status !== 404;
  // Once the order shows a cancellation, its status text says everything.
  const failed = cancel.error && !order.cancellation && order.status !== "CANCELLED";

  const confirm = () => {
    if (sending.current) return;
    sending.current = true;
    cancel.mutate(order.orderId);
  };

  if (!offered && !cancel.isPending && !failed) return null;

  return (
    <div className="order-cancel">
      {failed && <CancelError error={cancel.error} orderId={order.orderId} />}
      {(offered || cancel.isPending) &&
        (confirming ? (
          <Confirmation
            pending={cancel.isPending}
            onConfirm={confirm}
            onKeep={() => {
              setConfirming(false);
              setTimeout(() => document.getElementById("cancel-order")?.focus(), 0);
            }}
          />
        ) : (
          <button
            type="button"
            id="cancel-order"
            className="secondary danger"
            onClick={() => {
              cancel.reset();
              setConfirming(true);
            }}
          >
            Cancel order
          </button>
        ))}
    </div>
  );
}

function Confirmation({ pending, onConfirm, onKeep }: { pending: boolean; onConfirm: () => void; onKeep: () => void }) {
  const keepRef = useRef<HTMLButtonElement>(null);
  // safest choice first: a keyboard user who just presses Enter keeps the order
  useEffect(() => keepRef.current?.focus(), []);
  return (
    <div role="group" aria-labelledby="cancel-question" className="confirm">
      <p id="cancel-question">Cancel this whole order? This cannot be undone.</p>
      <div className="address-actions">
        <button type="button" className="secondary" ref={keepRef} disabled={pending} onClick={onKeep}>
          Keep order
        </button>
        <button type="button" className="danger-solid" disabled={pending} onClick={onConfirm}>
          {pending ? "Sending…" : "Yes, cancel order"}
        </button>
      </div>
    </div>
  );
}

function CancelError({ error, orderId }: { error: unknown; orderId: string }) {
  const auth = useAuth();
  const signIn = (
    <button type="button" className="link-inline" onClick={() => void auth.signIn(`/orders/${orderId}`)}>
      Sign in
    </button>
  );
  const alert = (content: ReactNode) => (
    <div role="alert" className="alert alert-error">
      {content}
    </div>
  );

  // No answer, or a server error: the request may or may not have been recorded. order-busy is
  // the exception, the service says that nothing was changed.
  if (!(error instanceof ApiError) || (error.status >= 500 && error.problemCode !== "order-busy")) {
    return (
      <ProblemAlert
        error={error}
        context="We do not know whether your cancellation request arrived. Check the order status; trying again is safe."
      />
    );
  }
  if (error.problemCode === "order-already-dispatched") {
    return alert("The order cannot be cancelled: the parcel has already left.");
  }
  if (error.problemCode === "order-not-cancellable") {
    return alert("The order cannot be cancelled: only a confirmed order can be.");
  }
  if (error.problemCode === "order-busy") {
    return alert("The order is busy right now and nothing was changed. Please try again.");
  }
  if (error.status === 401) {
    return alert(<>Your sign-in is no longer valid, so the order was not cancelled. {signIn} and try again.</>);
  }
  if (error.status === 404) {
    return alert(
      <>
        The order was not found, so it was not cancelled.
        {auth.status === "anonymous" && <> Did you order with your account? {signIn} to cancel it.</>}
      </>,
    );
  }
  return <ProblemAlert error={error} context="The order was not cancelled." />;
}
