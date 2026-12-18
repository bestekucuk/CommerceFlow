import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "../../src/app/App";
import { AccountPage } from "../../src/features/account/AccountPage";
import { writeCart } from "../../src/features/cart/cartStorage";
import { CheckoutPage } from "../../src/features/checkout/CheckoutPage";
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

  it("ignores return addresses outside the store", async () => {
    const auth = fakeAuthClient();
    renderWithProviders(<AccountPage />, { route: "/account?returnTo=%2F%2Fevil.example", path: "/account", authClient: auth });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(auth.signIn).toHaveBeenCalledWith({ returnTo: "/", register: false });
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
    const { calls } = mockFetch(products);
    const auth = fakeAuthClient();
    auth.completeSignIn.mockResolvedValue({ user: customer, returnTo: "/" });
    window.history.replaceState(null, "", "/auth/callback?code=abc&state=xyz");
    render(<App authClient={auth} />);

    expect(await screen.findByRole("link", { name: "Account of Ayşe Yılmaz" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");
    // restoring here could sign the customer out again
    expect(auth.restore).not.toHaveBeenCalled();
    await waitFor(() => expect(calls.at(-1)?.headers["authorization"]).toBe("Bearer token-1"));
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
