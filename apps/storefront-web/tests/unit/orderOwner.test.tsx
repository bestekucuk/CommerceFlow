import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { writeCart } from "../../src/features/cart/cartStorage";
import { CheckoutPage } from "../../src/features/checkout/CheckoutPage";
import { OrderStatusPage } from "../../src/features/orders/OrderStatusPage";
import { quote } from "./fixtures";
import { customer, fakeAuthClient, mockFetch, on, renderWithProviders } from "./support";

const ID = "06f1ae60-e237-4d13-9d99-f535de524398";
const URL = `/api/order/v1/orders/${ID}`;
const order = {
  orderId: ID,
  status: "CONFIRMED",
  rejectionReason: null,
  lines: [{ sku: "SHOE-42", quantity: 1, unitPrice: { amountMinor: 100, currency: "TRY" }, lineTotal: { amountMinor: 100, currency: "TRY" } }],
  total: { amountMinor: 100, currency: "TRY" },
  createdAt: "2026-12-18T10:00:00Z",
  updatedAt: "2026-12-18T10:00:00Z",
};
const ownerOnly = on("GET", URL, (call) =>
  call.headers["authorization"] === "Bearer token-1" ? { status: 200, body: order } : { status: 404, body: { title: "Order not found", status: 404 } },
);

describe("an order that belongs to a customer", () => {
  it("is loaded with the restored session, never anonymously first", async () => {
    const { calls } = mockFetch(ownerOnly);
    renderWithProviders(<OrderStatusPage />, { route: `/orders/${ID}`, path: "/orders/:orderId", authClient: fakeAuthClient(customer) });
    expect(await screen.findByText("Confirmed.")).toBeInTheDocument();
    expect(calls.filter((c) => c.url === URL && !c.headers["authorization"])).toHaveLength(0);
  });

  it("offers sign-in when nobody is signed in", async () => {
    mockFetch(ownerOnly);
    const auth = fakeAuthClient();
    renderWithProviders(<OrderStatusPage />, { route: `/orders/${ID}`, path: "/orders/:orderId", authClient: auth });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(auth.signIn).toHaveBeenCalledWith({ returnTo: `/orders/${ID}`, register: false });
  });

  it("cannot be placed before the session is restored, or it would be a guest order", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    mockFetch(on("POST", "/api/pricing/v1/quotes", { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 100 }]) }));
    const auth = fakeAuthClient();
    let restored: (user: typeof customer) => void = () => undefined;
    auth.restore.mockReturnValue(new Promise((resolve) => (restored = resolve)));
    renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: auth });
    await screen.findByTestId("quote-total");
    expect(screen.getByRole("button", { name: "Place order" })).toBeDisabled();
    restored(customer);
    await waitFor(() => expect(screen.getByRole("button", { name: "Place order" })).toBeEnabled());
  });

  it.each(["expires", "cannot be restored"])("becomes a guest order only on request when the session %s", async (how) => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    mockFetch(on("POST", "/api/pricing/v1/quotes", { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 100 }]) }));
    const auth = fakeAuthClient(customer);
    if (how === "cannot be restored") auth.restore.mockRejectedValue(new Error("timeout"));
    renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: auth });
    await screen.findByTestId("quote-total");
    if (how === "expires") {
      await screen.findByText(/Signed in as/);
      act(() => auth.emit(null));
    }
    expect(await screen.findByRole("button", { name: "Sign in again" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Place order" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Continue as guest" }));
    expect(screen.getByRole("button", { name: "Place order" })).toBeEnabled();
  });
});
