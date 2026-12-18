import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "../../src/app/App";
import { AccountPage } from "../../src/features/account/AccountPage";
import { writeCart } from "../../src/features/cart/cartStorage";
import { CheckoutPage } from "../../src/features/checkout/CheckoutPage";
import { safeReturnTo } from "../../src/lib/returnTo";
import { setAccessTokenProvider } from "../../src/services/api/http";
import { getOrder } from "../../src/services/api/orderApi";
import { listProducts } from "../../src/services/api/productApi";
import { quote } from "./fixtures";
import { customer, fakeAuthClient, mockFetch, on, renderWithProviders } from "./support";

const products = on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } });

afterEach(() => window.history.replaceState(null, "", "/"));

describe("sign-in and registration", () => {
  it("offers sign-in and registration and returns to the page the customer came from", async () => {
    const auth = fakeAuthClient();
    renderWithProviders(<AccountPage />, { route: "/account?returnTo=%2Fcart", path: "/account", authClient: auth });

    await userEvent.click(await screen.findByRole("button", { name: "Create account" }));
    expect(auth.signIn).toHaveBeenLastCalledWith({ returnTo: "/cart", register: true });
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }));
    expect(auth.signIn).toHaveBeenLastCalledWith({ returnTo: "/cart", register: false });
  });

  it.each(["//evil.example", "/\\evil.example", "/\t/evil.example", "/\n/evil.example", "/.//evil.example", "https://evil.example", "javascript:alert(1)"])(
    "ignores the return address %j outside the store",
    async (value) => {
      const auth = fakeAuthClient();
      const route = `/account?returnTo=${encodeURIComponent(value)}`;
      renderWithProviders(<AccountPage />, { route, path: "/account", authClient: auth });
      await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
      expect(auth.signIn).toHaveBeenCalledWith({ returnTo: "/", register: false });
      expect(screen.getByRole("link", { name: "Continue as a guest" })).toHaveAttribute("href", "/");
    },
  );

  it("keeps query and hash of an address inside the store", () => {
    expect(safeReturnTo("/products/1?size=42#reviews")).toBe("/products/1?size=42#reviews");
  });

  it("sends the access token to order-service only", async () => {
    const { calls } = mockFetch(
      products,
      on("GET", "/api/order/v1/orders/ord-1", { status: 404, body: { title: "Not found", status: 404 } }),
    );
    setAccessTokenProvider(() => "token-1");
    await listProducts();
    await getOrder("ord-1").catch(() => undefined);
    setAccessTokenProvider(() => null);
    expect(calls[0]?.headers["authorization"]).toBeUndefined();
    expect(calls[1]?.headers["authorization"]).toBe("Bearer token-1");
  });

  it("warns when the identity provider could not end the session", async () => {
    const auth = fakeAuthClient(customer);
    auth.signOut.mockRejectedValueOnce(new Error("network"));
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: auth });
    await userEvent.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("you may be signed in again after a reload");
  });

  it("says so when the identity provider cannot be reached", async () => {
    const auth = fakeAuthClient();
    auth.signIn.mockRejectedValueOnce(new Error("network"));
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: auth });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign-in is not available right now");
  });

  it("finishes the sign-in on the callback page and keeps the session", async () => {
    writeCart([]);
    mockFetch(products);
    const auth = fakeAuthClient();
    auth.completeSignIn.mockResolvedValue({ user: customer, returnTo: "/" });
    window.history.replaceState(null, "", "/auth/callback?code=abc&state=xyz");
    render(<App authClient={auth} />);

    expect(await screen.findByRole("link", { name: "Account of Ayşe Yılmaz" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");
    // restoring here could sign the customer out again
    expect(auth.restore).not.toHaveBeenCalled();
  });

  it("shows a cancelled sign-in instead of failing", async () => {
    mockFetch(products);
    window.history.replaceState(null, "", "/auth/callback?error=access_denied");
    render(<App authClient={fakeAuthClient()} />);
    expect(await screen.findByText("Sign-in was cancelled.")).toBeInTheDocument();
  });

  it("restores a session, signs out, and reacts to an expired session", async () => {
    const auth = fakeAuthClient(customer);
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: auth });
    expect(await screen.findByRole("heading", { name: "Hello, Ayşe" })).toBeInTheDocument();
    act(() => auth.emit(null));
    expect(await screen.findByRole("button", { name: "Create account" })).toBeInTheDocument();
    act(() => auth.emit(customer));
    await userEvent.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(auth.signOut).toHaveBeenCalled();
    expect(await screen.findByRole("button", { name: "Create account" })).toBeInTheDocument();
  });

  it("fills in name and e-mail at checkout for a signed-in customer", async () => {
    vi.useRealTimers();
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    mockFetch(on("POST", "/api/pricing/v1/quotes", { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 100 }]) }));
    renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: fakeAuthClient(customer) });
    await waitFor(() => expect(screen.getByLabelText("E-mail")).toHaveValue("ayse@example.com"));
    expect(screen.getByLabelText("Full name")).toHaveValue("Ayşe Yılmaz");
  });
});
