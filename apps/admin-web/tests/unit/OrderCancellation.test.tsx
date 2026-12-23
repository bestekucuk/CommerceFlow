import { onlineManager } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { OrderDetailPage } from "../../src/features/orders/OrderDetailPage";
import { OrderStatusBadge } from "../../src/features/orders/orderLabels";
import type { Order } from "../../src/services/api/orderApi";
import { mockFetch, on, renderWithProviders, sequence } from "./support";

const ID = "00000000-0000-4000-8000-000000000001";
const ORDER_PATH = `/api/order/v1/orders/${ID}`;
const CANCEL_PATH = `${ORDER_PATH}/cancellation`;
const REQUESTED_AT = "2026-12-01T10:05:00Z";

const confirmed: Order = {
  orderId: ID,
  status: "CONFIRMED",
  lines: [],
  total: { amountMinor: 129900, currency: "TRY" },
  createdAt: "2026-12-01T10:00:00Z",
  updatedAt: "2026-12-01T10:01:00Z",
};
const requested: Order = { ...confirmed, cancellation: { status: "REQUESTED", requestedAt: REQUESTED_AT } };
const cancelled: Order = { ...confirmed, status: "CANCELLED", cancellation: { status: "ACCEPTED", requestedAt: REQUESTED_AT } };
const refunded: Order = {
  ...cancelled,
  cancellation: { status: "ACCEPTED", requestedAt: REQUESTED_AT, refundedAt: "2026-12-01T10:06:00Z" },
};
const refused: Order = { ...confirmed, cancellation: { status: "REFUSED", requestedAt: REQUESTED_AT } };

const ok = (body: Order) => ({ status: 200, body });
const problem = (status: number, code: string, title = code) => ({
  status,
  body: { type: `https://commerceflow.dev/problems/${code}`, title, status },
});
const renderPage = () => renderWithProviders(<OrderDetailPage />, { route: `/orders/${ID}`, path: "/orders/:orderId" });
const openDialog = async () => {
  await userEvent.click(await screen.findByRole("button", { name: "Cancel order" }));
  return screen.getByRole("dialog", { name: "Cancel this order?" });
};
const confirm = async () => {
  await userEvent.click(within(await openDialog()).getByRole("button", { name: "Cancel whole order" }));
};
const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

const setVisibility = (state: DocumentVisibilityState) => {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
  act(() => void document.dispatchEvent(new Event("visibilitychange", { bubbles: true })));
};

afterEach(() => {
  vi.useRealTimers();
  onlineManager.setOnline(true);
});

describe("cancel button", () => {
  it.each<[string, Order]>([
    ["no shipment", confirmed],
    ["a created shipment", { ...confirmed, shipment: { status: "CREATED" } }],
  ])("is offered for a confirmed order with %s", async (_name, order) => {
    mockFetch(on("GET", ORDER_PATH, ok(order)));
    renderPage();
    expect(await screen.findByRole("button", { name: "Cancel order" })).toBeEnabled();
  });

  it.each<[string, Order]>([
    ["pending", { ...confirmed, status: "PENDING" }],
    ["rejected", { ...confirmed, status: "REJECTED" }],
    ["cancelled", refunded],
    ["dispatched", { ...confirmed, shipment: { status: "DISPATCHED" } }],
    ["delivered", { ...confirmed, shipment: { status: "DELIVERED" } }],
    ["being cancelled", requested],
    ["refused", refused],
  ])("is not offered for a %s order", async (_name, order) => {
    mockFetch(on("GET", ORDER_PATH, ok(order)));
    renderPage();
    await screen.findByText("Last update");
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it("has a label and badge for CANCELLED", () => {
    renderWithProviders(<OrderStatusBadge status="CANCELLED" />);
    expect(screen.getByText("CANCELLED")).toHaveClass("badge-neutral");
  });
});

describe("confirmation", () => {
  it("names the consequences, starts on Keep order and sends nothing when declined", async () => {
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(confirmed)));
    renderPage();
    const dialog = await openDialog();
    expect(dialog).toHaveAccessibleDescription(/whole order is cancelled and the full amount of .*1\.299,00.* is refunded/);
    const keep = within(dialog).getByRole("button", { name: "Keep order" });
    expect(keep).toHaveFocus();
    await userEvent.click(keep);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel order" })).toHaveFocus();
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(0);
  });

  it("closes on Escape without sending", async () => {
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(confirmed)));
    renderPage();
    // jsdom does not turn the key into the dialog's cancel event
    fireEvent(await openDialog(), new Event("cancel", { cancelable: true }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(0);
  });

  it("sends one authenticated POST without a body, also on a double click", async () => {
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(confirmed)), on("POST", CANCEL_PATH, { status: 202, body: requested }));
    renderPage();
    await userEvent.dblClick(within(await openDialog()).getByRole("button", { name: "Cancel whole order" }));
    expect(await screen.findByText(/Cancellation requested\./)).toHaveAttribute("role", "status");
    const posts = calls.filter((c) => c.method === "POST");
    expect(posts).toHaveLength(1);
    expect(posts[0]).toMatchObject({ url: CANCEL_PATH, body: undefined });
    expect(posts[0]?.headers["authorization"]).toBe("Bearer staff-token");
    expect(screen.getByRole("heading", { name: "Cancellation" })).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it("can be confirmed with the keyboard alone", async () => {
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(confirmed)), on("POST", CANCEL_PATH, { status: 202, body: requested }));
    renderPage();
    const trigger = await screen.findByRole("button", { name: "Cancel order" });
    trigger.focus();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("button", { name: "Keep order" })).toHaveFocus();
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    expect(await screen.findByText(/Cancellation requested\./)).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
  });

  it("fails at once when offline and is not sent later", async () => {
    mockFetch(on("GET", ORDER_PATH, ok(confirmed)));
    const answered = fetch;
    let posts = 0;
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.method !== "POST") return answered(input, init);
      posts += 1;
      return Promise.reject(new TypeError("Failed to fetch"));
    });
    renderPage();
    await screen.findByRole("button", { name: "Cancel order" });
    act(() => onlineManager.setOnline(false));
    await confirm();
    expect(await screen.findByRole("alert")).toHaveTextContent("The service could not be reached");
    expect(posts).toBe(1);
    await act(async () => onlineManager.setOnline(true));
    expect(posts).toBe(1);
  });

  it("is not overwritten by a read that answers after the 202", async () => {
    mockFetch(on("GET", ORDER_PATH, ok(confirmed)), on("POST", CANCEL_PATH, { status: 202, body: requested }));
    const answered = fetch;
    let reads = 0;
    let answerPost = () => {};
    let answerSlowRead = () => {};
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const response = await answered(input, init);
      if (init?.method === "POST") await new Promise<void>((resolve) => (answerPost = resolve));
      else if (++reads === 2) await new Promise<void>((resolve) => (answerSlowRead = resolve));
      return response;
    });
    renderPage();
    await confirm();
    // a reconnect makes the query read again while the POST is still open
    act(() => onlineManager.setOnline(false));
    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(reads).toBe(2));

    await act(async () => answerPost());
    expect(await screen.findByText(/Cancellation requested\./)).toBeInTheDocument();
    await act(async () => {
      answerSlowRead();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(screen.getByText(/Cancellation requested\./)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it("disables the button while the request is on its way", async () => {
    mockFetch(on("GET", ORDER_PATH, ok(confirmed)));
    const answered = fetch;
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
      init?.method === "POST" ? new Promise<Response>(() => {}) : answered(input, init),
    );
    renderPage();
    await confirm();
    expect(screen.getByRole("button", { name: "Sending…" })).toBeDisabled();
  });
});

describe("outcome", () => {
  it("polls until accepted and refunded, saying pending meanwhile, then stops", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = mockFetch(
      on("POST", CANCEL_PATH, { status: 202, body: requested }),
      sequence("GET", ORDER_PATH, [ok(confirmed), ok(cancelled), ok(refunded)]),
    );
    renderPage();
    await confirm();
    await screen.findByText(/Cancellation requested\./);

    await advance(3000);
    expect(await screen.findByText("The order is cancelled. The refund is pending.")).toBeInTheDocument();
    expect(screen.getByText("CANCELLED")).toBeInTheDocument();
    expect(screen.getByText("Pending")).toBeInTheDocument();
    expect(screen.queryByText(/has been refunded/)).not.toBeInTheDocument();

    await advance(3000);
    expect(await screen.findByText("The order is cancelled and the full amount has been refunded.")).toBeInTheDocument();
    const reads = calls.length;
    await advance(30_000);
    expect(calls).toHaveLength(reads);
  });

  it("shows a refusal because the parcel had left", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    mockFetch(on("POST", CANCEL_PATH, { status: 202, body: requested }), sequence("GET", ORDER_PATH, [ok(confirmed), ok(refused)]));
    renderPage();
    await confirm();
    await screen.findByText(/Cancellation requested\./);
    await advance(3000);
    expect(await screen.findByText(/refused: the parcel was already dispatched/)).toBeInTheDocument();
    expect(screen.getByText("Refused (already dispatched)")).toBeInTheDocument();
    expect(screen.getByText("CONFIRMED")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it.each<[string, Order]>([
    ["decision", requested],
    ["refund", cancelled],
  ])("gives up polling for the %s after two minutes and offers a manual check", async (_name, order) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(order)));
    renderPage();
    await screen.findByText("Last update");
    await advance(123_000);
    expect(await screen.findByText(/Automatic checking has stopped/)).toBeInTheDocument();
    const reads = calls.length;
    expect(reads).toBeGreaterThan(30);
    await advance(60_000);
    expect(calls).toHaveLength(reads);
    expect(screen.queryByText(/has been refunded/)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Check again" }));
    expect(screen.getByRole("heading", { name: "Cancellation" })).toHaveFocus();
    await advance(3000);
    expect(calls.length).toBeGreaterThan(reads + 1);
    expect(screen.queryByText(/Automatic checking has stopped/)).not.toBeInTheDocument();
  });
});

describe("polling limit", () => {
  it("reads once at the limit and on return to a hidden tab", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = mockFetch(on("GET", ORDER_PATH, ok(requested)));
    renderPage();
    await screen.findByText("Last update");
    setVisibility("hidden");
    await advance(110_000);
    expect(calls).toHaveLength(1);
    await advance(20_000);
    expect(calls).toHaveLength(2);
    setVisibility("visible");
    await waitFor(() => expect(calls).toHaveLength(3));
  });

  it("starts again when the request is accepted", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let current = requested;
    const { calls } = mockFetch(on("GET", ORDER_PATH, () => ok(current)));
    renderPage();
    await screen.findByText("Last update");
    await advance(100_000);
    current = cancelled;
    await advance(3000);
    await screen.findByText(/The refund is pending/);
    await advance(60_000);
    expect(screen.queryByText(/Automatic checking has stopped/)).not.toBeInTheDocument();
    const reads = calls.length;
    await advance(6000);
    expect(calls.length).toBeGreaterThan(reads);
  });
});

describe("refused requests", () => {
  it.each([
    [409, "order-already-dispatched", /parcel has already left/, { ...confirmed, shipment: { status: "DISPATCHED" } } as Order],
    [409, "order-not-cancellable", /Only a confirmed order can be cancelled/, { ...confirmed, status: "REJECTED" } as Order],
  ])("explains %s %s and reads the order again", async (status, code, message, after) => {
    const { calls } = mockFetch(on("POST", CANCEL_PATH, problem(status, code)), sequence("GET", ORDER_PATH, [ok(confirmed), ok(after)]));
    renderPage();
    await confirm();
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument());
    expect(calls.map((c) => c.method)).toEqual(["GET", "POST", "GET"]);
  });

  it.each([
    [400, "invalid-request", /was not accepted/],
    [401, "unauthenticated", /session has ended/],
    [403, "forbidden", /do not have permission to cancel.*order-admin/],
    [404, "not-found", /not found, so nothing was cancelled/],
    [503, "order-busy", /Try again in a moment/],
  ])("explains %s %s and allows another attempt", async (status, code, message) => {
    const { calls } = mockFetch(
      sequence("POST", CANCEL_PATH, [problem(status, code), { status: 202, body: requested }]),
      on("GET", ORDER_PATH, ok(confirmed)),
    );
    renderPage();
    await confirm();
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(screen.queryByText(/may or may not have arrived/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel order" })).toBeEnabled();
    await confirm();
    await waitFor(() => expect(calls.filter((c) => c.method === "POST")).toHaveLength(2));
  });

  it("does not claim an outcome after a server error", async () => {
    mockFetch(on("POST", CANCEL_PATH, problem(500, "internal")), on("GET", ORDER_PATH, ok(confirmed)));
    renderPage();
    await confirm();
    expect(await screen.findByText(/may or may not have arrived/)).toBeInTheDocument();
  });

  it("reports a network error without claiming an outcome", async () => {
    mockFetch(on("GET", ORDER_PATH, ok(confirmed)));
    const answered = fetch;
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
      init?.method === "POST" ? Promise.reject(new TypeError("Failed to fetch")) : answered(input, init),
    );
    renderPage();
    await confirm();
    expect(await screen.findByRole("alert")).toHaveTextContent("The service could not be reached");
    expect(screen.getByText(/may or may not have arrived/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel order" })).toBeEnabled();
  });
});
