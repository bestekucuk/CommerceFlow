import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";
import { App } from "../../src/app/App";
import { PriceEditor } from "../../src/features/pricing/PriceEditor";
import { StockEditor } from "../../src/features/inventory/StockEditor";
import { setPrice } from "../../src/services/api/pricingApi";
import { createProduct, listProducts } from "../../src/services/api/productApi";
import { setOnHand } from "../../src/services/api/inventoryApi";
import { setAccessTokenProvider } from "../../src/services/api/http";
import { inAppPath, rolesOf } from "../../src/services/auth/staffAuth";
import { fakeStaffAuth, mockFetch, on, renderWithProviders, staffUser } from "./support";

const products = on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } });

afterEach(() => window.history.replaceState(null, "", "/"));

describe("staff sign-in", () => {
  it("shows nothing but the sign-in button to anonymous visitors", async () => {
    const { calls } = mockFetch(products);
    window.history.replaceState(null, "", "/products/new");
    const auth = fakeStaffAuth(null);
    render(<App auth={auth} />);
    await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(auth.signIn).toHaveBeenCalledWith("/products/new");
    expect(screen.queryByRole("navigation")).not.toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("says so when the identity provider is down", async () => {
    const auth = fakeStaffAuth(null);
    auth.signIn.mockRejectedValueOnce(new Error("network"));
    render(<App auth={auth} />);
    await userEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("identity provider could not be reached");
  });

  it("refuses an account without a staff role, e.g. a store customer", async () => {
    const auth = fakeStaffAuth(staffUser([]));
    render(<App auth={auth} />);
    expect(await screen.findByRole("heading", { name: "No access" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Sign out/ }));
    expect(auth.signOut).toHaveBeenCalled();
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
  });

  it("completes the redirect once and opens the requested page", async () => {
    mockFetch(products);
    window.history.replaceState(null, "", "/auth/callback?code=c&state=s");
    const auth = fakeStaffAuth(null);
    render(<App auth={auth} />);
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
    expect(auth.completeSignIn).toHaveBeenCalledTimes(1);
    expect(auth.restore).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe("/products");
  });
});

describe("roles", () => {
  it("offers only what the roles allow", async () => {
    mockFetch(products);
    window.history.replaceState(null, "", "/products/new");
    render(<App auth={fakeStaffAuth(staffUser(["pricing-admin"]))} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("catalog-admin");
    expect(screen.queryByRole("link", { name: "New product" })).not.toBeInTheDocument();
  });

  it("makes price and stock read-only without their role", async () => {
    mockFetch(
      on("GET", "/api/pricing/v1/prices/A", { status: 404, body: {} }),
      on("GET", "/api/inventory/v1/stock/A", { status: 200, body: { sku: "A", onHand: 3, reserved: 0, available: 3, version: 1 } }),
    );
    renderWithProviders(
      <>
        <PriceEditor sku="A" />
        <StockEditor sku="A" />
      </>,
      { auth: fakeStaffAuth(staffUser(["catalog-admin"])) },
    );
    expect(await screen.findByText(/needs the role pricing-admin/)).toBeInTheDocument();
    expect(await screen.findByText(/needs the role inventory-admin/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Save/ })).not.toBeInTheDocument();
  });

  it("are read from the access token, and from nothing unreadable", () => {
    const token = (claims: unknown) => `h.${btoa(JSON.stringify(claims)).replace(/=+$/, "")}.s`;
    expect(rolesOf(token({ realm_access: { roles: ["customer", "pricing-admin"] } }))).toEqual(["pricing-admin"]);
    expect(rolesOf(token({}))).toEqual([]);
    expect(rolesOf("garbage")).toEqual([]);
  });
});

describe("requests", () => {
  it("send the token only with operations that change data", async () => {
    const ok = { status: 200, body: {} };
    const { calls } = mockFetch(
      products,
      on("POST", "/api/product/v1/products", ok),
      on("PUT", "/api/pricing/v1/prices/A", ok),
      on("PUT", "/api/inventory/v1/stock/A/on-hand", ok),
    );
    setAccessTokenProvider(() => "staff-token");
    await listProducts();
    await createProduct({ name: "x", skus: [] });
    await setPrice("A", { amountMinor: 1, currency: "TRY" }, null);
    await setOnHand("A", 1, null);
    setAccessTokenProvider(() => null);
    expect(calls.map((c) => c.headers["authorization"])).toEqual([undefined, "Bearer staff-token", "Bearer staff-token", "Bearer staff-token"]);
  });

  it("explain an ended session", async () => {
    mockFetch(
      on("GET", "/api/pricing/v1/prices/A", { status: 404, body: {} }),
      on("PUT", "/api/pricing/v1/prices/A", { status: 401, body: { title: "Sign-in required", status: 401 } }),
    );
    renderWithProviders(<PriceEditor sku="A" />);
    await userEvent.type(await screen.findByLabelText("Amount"), "10");
    await waitFor(() => expect(screen.getByRole("button", { name: "Save price" })).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: "Save price" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Your session has ended");
  });

  it.each(["//evil.example", "/\\evil.example", "/\t/evil.example", "https://evil.example", 5])("never return to %j", (value) => {
    expect(inAppPath(value)).toBe("/");
  });
});
