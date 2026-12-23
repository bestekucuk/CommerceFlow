import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { OrderHistoryPage } from "../../src/features/orders/OrderHistoryPage";
import { OrderStatusPage } from "../../src/features/orders/OrderStatusPage";
import { customer, fakeAuthClient, mockFetch, on, renderWithProviders, sequence, type RecordedCall } from "./support";

const ID = "06f1ae60-e237-4d13-9d99-f535de524398";
const ORDER = `/api/order/v1/orders/${ID}`;
const CANCEL = `${ORDER}/cancellation`;
const money = { amountMinor: 259800, currency: "TRY" };

function order(status = "CONFIRMED", extra: { shipment?: string; cancellation?: string; refundedAt?: string } = {}) {
  return {
    orderId: ID,
    status,
    lines: [{ sku: "SHOE-42", quantity: 1, unitPrice: money, lineTotal: money }],
    total: money,
    createdAt: "2026-12-18T10:00:00Z",
    updatedAt: "2026-12-18T10:00:00Z",
    ...(extra.shipment ? { shipment: { status: extra.shipment } } : {}),
    ...(extra.cancellation
      ? { cancellation: { status: extra.cancellation, requestedAt: "2026-12-18T11:00:00Z", refundedAt: extra.refundedAt ?? null } }
      : {}),
  };
}

const ok = (body: unknown) => ({ status: 200, body });
const accepted = { status: 202, body: order("CONFIRMED", { cancellation: "REQUESTED" }) };
const problem = (status: number, code: string) => ({ status, body: { type: `https://commerceflow.dev/problems/${code}`, title: code, status } });
const pause = () => new Promise((resolve) => setTimeout(resolve, 100));

function renderOrder({
  pollIntervalMs = 20,
  refundPollLimitMs = 10_000,
  cancellationFastPollMs = 10_000,
  slowPollIntervalMs = 10_000,
  authClient = fakeAuthClient(),
} = {}) {
  return renderWithProviders(
    <OrderStatusPage
      pollIntervalMs={pollIntervalMs}
      refundPollLimitMs={refundPollLimitMs}
      cancellationFastPollMs={cancellationFastPollMs}
      slowPollIntervalMs={slowPollIntervalMs}
    />,
    { route: `/orders/${ID}`, path: "/orders/:orderId", authClient },
  );
}

function setTab(state: "visible" | "hidden") {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
  act(() => {
    window.dispatchEvent(new Event("visibilitychange"));
    document.dispatchEvent(new Event("visibilitychange"));
  });
}

async function cancelIt() {
  await userEvent.click(await screen.findByRole("button", { name: "Cancel order" }));
  await userEvent.click(screen.getByRole("button", { name: "Yes, cancel order" }));
}

const posts = (calls: RecordedCall[]) => calls.filter((c) => c.method === "POST" && c.url === CANCEL);

describe("cancelling an order", () => {
  it.each([
    ["no shipment", order(), true],
    ["a shipment not yet dispatched", order("CONFIRMED", { shipment: "CREATED" }), true],
    ["a dispatched parcel", order("CONFIRMED", { shipment: "DISPATCHED" }), false],
    ["a delivered parcel", order("CONFIRMED", { shipment: "DELIVERED" }), false],
    ["a refused cancellation", order("CONFIRMED", { cancellation: "REFUSED" }), false],
    ["a pending order", order("PENDING"), false],
    ["a rejected order", order("REJECTED"), false],
  ])("offers the button or not: %s", async (_name, body, offered) => {
    mockFetch(on("GET", ORDER, ok(body)));
    renderOrder();
    await screen.findByRole("table");
    expect(screen.queryByRole("button", { name: "Cancel order" }) !== null).toBe(offered);
  });

  it("asks first, with the safe choice focused, and sends nothing when the order is kept", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order())));
    renderOrder();
    const button = await screen.findByRole("button", { name: "Cancel order" });
    button.focus();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("group", { name: /This cannot be undone/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Keep order" })).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(screen.getByRole("button", { name: "Cancel order" })).toHaveFocus());
    expect(posts(calls)).toHaveLength(0);
  });

  it("follows the request until the order is cancelled and refunded, then stops polling", async () => {
    const { calls } = mockFetch(
      sequence("GET", ORDER, [
        ok(order()),
        ok(order("CONFIRMED", { cancellation: "REQUESTED" })),
        ok(order("CONFIRMED", { cancellation: "REQUESTED" })),
        ok(order("CANCELLED", { cancellation: "ACCEPTED" })),
        ok(order("CANCELLED", { cancellation: "ACCEPTED" })),
        ok(order("CANCELLED", { cancellation: "ACCEPTED", refundedAt: "2026-12-18T11:01:00Z" })),
      ]),
      on("POST", CANCEL, accepted),
    );
    renderOrder();
    await cancelIt();

    expect(await screen.findByText("Cancellation requested.")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("status")).toHaveFocus());
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
    expect(await screen.findByText(/refund of ₺2\.598,00 is on its way/)).toBeInTheDocument();
    expect(screen.queryByText(/was refunded/)).not.toBeInTheDocument();
    expect(await screen.findByText(/₺2\.598,00 was refunded on/)).toBeInTheDocument();

    const count = calls.length;
    await pause();
    expect(calls).toHaveLength(count);
    expect(posts(calls)).toHaveLength(1);
  });

  it("says that the parcel is on its way when the cancellation is refused, and stops polling", async () => {
    const { calls } = mockFetch(
      sequence("GET", ORDER, [ok(order()), ok(order("CONFIRMED", { shipment: "DISPATCHED", cancellation: "REFUSED" }))]),
      on("POST", CANCEL, accepted),
    );
    renderOrder();
    await cancelIt();
    expect(await screen.findByText(/could not be cancelled: it is already on its way/)).toBeInTheDocument();
    const count = calls.length;
    await pause();
    expect(calls).toHaveLength(count);
  });

  it("stops asking for a refund after a while without claiming it, and can check again", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order("CANCELLED", { cancellation: "ACCEPTED" }))));
    renderOrder({ refundPollLimitMs: 80 });
    expect(await screen.findByText(/on its way but not completed yet/)).toBeInTheDocument();
    await pause();
    const count = calls.length;
    expect(count).toBeGreaterThan(1);
    await pause();
    expect(calls).toHaveLength(count);
    expect(screen.queryByText(/was refunded/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Check refund again" }));
    await waitFor(() => expect(calls).toHaveLength(count + 1));
  });

  it("sends the request once, however often the button is clicked", async () => {
    const { calls, fn } = mockFetch(on("GET", ORDER, ok(order())));
    renderOrder();
    await userEvent.click(await screen.findByRole("button", { name: "Cancel order" }));
    let answer: (response: Response) => void = () => undefined;
    fn.mockClear();
    fn.mockImplementation(() => new Promise<Response>((resolve) => (answer = resolve)));
    const yes = screen.getByRole("button", { name: "Yes, cancel order" });
    yes.click();
    yes.click();
    expect(await screen.findByRole("button", { name: "Sending…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Keep order" })).toBeDisabled();
    expect(fn).toHaveBeenCalledTimes(1);
    answer(new Response(JSON.stringify(accepted.body), { status: 202 }));
    expect(await screen.findByText("Cancellation requested.")).toBeInTheDocument();
    expect(fn.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
    expect(calls).toHaveLength(1); // only the first read went to the replaced fake
  });

  it("sends the owner's token", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, accepted));
    renderOrder({ authClient: fakeAuthClient(customer) });
    await cancelIt();
    await screen.findByText("Cancellation requested.");
    expect(posts(calls)[0]).toMatchObject({ url: CANCEL, headers: { authorization: "Bearer token-1" }, body: undefined });
  });

  it("sends no token for a guest", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, accepted));
    renderOrder();
    await cancelIt();
    await screen.findByText("Cancellation requested.");
    expect(posts(calls)[0]?.headers["authorization"]).toBeUndefined();
  });

  it.each([
    ["order-already-dispatched", order("CONFIRMED", { shipment: "DISPATCHED" }), /parcel has already left/],
    ["order-not-cancellable", order("REJECTED"), /only a confirmed order can be/],
  ])("explains a 409 %s and reloads the order", async (code, after, text) => {
    const { calls } = mockFetch(sequence("GET", ORDER, [ok(order()), ok(after)]), on("POST", CANCEL, problem(409, code)));
    renderOrder();
    await cancelIt();
    expect(await screen.findByRole("alert")).toHaveTextContent(text);
    await waitFor(() => expect(calls.filter((c) => c.method === "GET")).toHaveLength(2));
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it("explains a 404 to a guest", async () => {
    mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, problem(404, "not-found")));
    renderOrder();
    await cancelIt();
    expect(await screen.findByRole("alert")).toHaveTextContent(/order was not found.*Sign in to cancel it/);
  });

  it("asks a signed-in customer to sign in again after a 401", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, problem(401, "unauthenticated")));
    const authClient = fakeAuthClient(customer);
    renderOrder({ authClient });
    await cancelIt();
    expect(await screen.findByRole("alert")).toHaveTextContent(/sign-in is no longer valid/);
    expect(posts(calls)[0]?.headers["authorization"]).toBe("Bearer token-1");
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }));
    expect(authClient.signIn).toHaveBeenCalledWith({ returnTo: `/orders/${ID}`, register: false });
  });

  it.each([500, 502, 504])("does not claim that nothing happened after a %i", async (status) => {
    mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, problem(status, "internal")));
    renderOrder();
    await cancelIt();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/do not know whether your cancellation request arrived/);
    expect(alert).not.toHaveTextContent(/was not cancelled/);
    expect(screen.getByRole("button", { name: "Cancel order" })).toBeEnabled();
  });

  it.each([400, 403])("says that the order was not cancelled after a %i", async (status) => {
    mockFetch(on("GET", ORDER, ok(order())), on("POST", CANCEL, problem(status, "invalid-request")));
    renderOrder();
    await cancelIt();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/The order was not cancelled/);
    expect(alert).not.toHaveTextContent(/do not know/);
  });

  it("keeps the accepted cancellation when an older read answers late", async () => {
    const { fn } = mockFetch(
      sequence("GET", ORDER, [ok(order()), ok(order("CONFIRMED", { cancellation: "REQUESTED" }))]),
      sequence("POST", CANCEL, [problem(503, "order-busy"), accepted]),
    );
    const respond = fn.getMockImplementation()!;
    let reads = 0;
    let answerLate: () => void = () => undefined;
    // the second read (the reload after the failed attempt) hangs, and later shows the old state
    fn.mockImplementation((input, init) => {
      if ((init?.method ?? "GET") === "GET" && ++reads === 2) {
        return new Promise<Response>((resolve) => {
          answerLate = () => resolve(new Response(JSON.stringify(order()), { status: 200 }));
        });
      }
      return respond(input, init);
    });
    renderOrder();
    await cancelIt();
    await screen.findByRole("alert");
    await waitFor(() => expect(reads).toBe(2));
    await cancelIt();
    await screen.findByText("Cancellation requested.");

    await act(async () => {
      answerLate();
      await pause();
    });
    expect(screen.getByText("Cancellation requested.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel order" })).not.toBeInTheDocument();
  });

  it("lets a busy order be tried again", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order())), sequence("POST", CANCEL, [problem(503, "order-busy"), accepted]));
    renderOrder();
    await cancelIt();
    expect(await screen.findByRole("alert")).toHaveTextContent(/busy right now.*try again/i);
    await waitFor(() => expect(screen.getByRole("button", { name: "Cancel order" })).toHaveFocus());
    await cancelIt();
    expect(await screen.findByText("Cancellation requested.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(posts(calls)).toHaveLength(2);
  });

  it("does not claim anything after a network error", async () => {
    const { fn } = mockFetch(on("GET", ORDER, ok(order())));
    const answer = fn.getMockImplementation()!;
    fn.mockImplementation((input, init) =>
      init?.method === "POST" ? Promise.reject(new TypeError("Failed to fetch")) : answer(input, init),
    );
    renderOrder();
    await cancelIt();
    expect(await screen.findByRole("alert")).toHaveTextContent(/do not know whether your cancellation request arrived/);
    expect(screen.getByRole("button", { name: "Cancel order" })).toBeEnabled();
  });

  it("asks less often when shipping takes long to decide", async () => {
    const { calls } = mockFetch(on("GET", ORDER, ok(order("CONFIRMED", { cancellation: "REQUESTED" }))));
    renderOrder({ cancellationFastPollMs: 100, slowPollIntervalMs: 300 });
    await screen.findByText("Cancellation requested.");
    await act(() => new Promise((resolve) => setTimeout(resolve, 200)));
    const fast = calls.length;
    expect(fast).toBeGreaterThan(2);
    await act(() => new Promise((resolve) => setTimeout(resolve, 700)));
    expect(calls.length - fast).toBeGreaterThan(0);
    expect(calls.length - fast).toBeLessThanOrEqual(3);
  });

  it("reads once more when the refund limit ends, also in a hidden tab", async () => {
    setTab("hidden");
    const { calls } = mockFetch(
      sequence("GET", ORDER, [
        ok(order("CANCELLED", { cancellation: "ACCEPTED" })),
        ok(order("CANCELLED", { cancellation: "ACCEPTED", refundedAt: "2026-12-18T11:01:00Z" })),
      ]),
    );
    renderOrder({ pollIntervalMs: 10_000, refundPollLimitMs: 80 });
    expect(await screen.findByText(/was refunded on/)).toBeInTheDocument();
    expect(calls).toHaveLength(2);
  });

  it.each([
    ["an undecided cancellation", order("CONFIRMED", { cancellation: "REQUESTED" }), 1],
    ["an open refund", order("CANCELLED", { cancellation: "ACCEPTED" }), 1],
    ["a confirmed order, which waits for nothing", order(), 0],
  ])("reads again when the tab becomes visible: %s", async (_name, body, reads) => {
    const { calls } = mockFetch(on("GET", ORDER, ok(body)));
    renderOrder({ pollIntervalMs: 10_000 });
    await screen.findByRole("table");
    setTab("hidden");
    await pause();
    expect(calls).toHaveLength(1);
    setTab("visible");
    await act(pause);
    expect(calls).toHaveLength(1 + reads);
  });

  it("says when the order could not be refreshed", async () => {
    mockFetch(
      sequence("GET", ORDER, [ok(order("CONFIRMED", { cancellation: "REQUESTED" })), problem(500, "internal")]),
    );
    renderOrder();
    expect(await screen.findByRole("alert")).toHaveTextContent(/could not be refreshed/);
    expect(screen.getByText("Cancellation requested.")).toBeInTheDocument();
  });

  it("disables checking the refund again while it is reading", async () => {
    const { fn } = mockFetch(on("GET", ORDER, ok(order("CANCELLED", { cancellation: "ACCEPTED" }))));
    renderOrder({ pollIntervalMs: 10_000, refundPollLimitMs: 50 });
    await screen.findByText(/not completed yet/);
    await waitFor(() => expect(screen.getByRole("button", { name: "Check refund again" })).toBeEnabled());
    fn.mockImplementation(() => new Promise<Response>(() => undefined));
    await userEvent.click(screen.getByRole("button", { name: "Check refund again" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Check refund again" })).toBeDisabled());
  });

  it("labels a cancelled order in the history", async () => {
    mockFetch(
      on("POST", "/api/customer/v1/customers/me", ok({})),
      on("GET", "/api/order/v1/orders", ok({ items: [{ ...order("CANCELLED"), itemCount: 1 }], nextCursor: null })),
    );
    renderWithProviders(<OrderHistoryPage />, { authClient: fakeAuthClient(customer) });
    expect(await screen.findByText(/· Cancelled/)).toBeInTheDocument();
  });
});
