import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";
import { App } from "../../src/app/App";
import { OrderDetailPage } from "../../src/features/orders/OrderDetailPage";
import { OrderListPage } from "../../src/features/orders/OrderListPage";
import { fakeStaffAuth, mockFetch, on, renderWithProviders, staffUser } from "./support";

const ID1 = "00000000-0000-4000-8000-000000000001";
const ID2 = "00000000-0000-4000-8000-000000000002";

function summary(orderId: string, status: "PENDING" | "CONFIRMED" | "REJECTED", amountMinor: number, rejectionReason: string | null = null) {
  return {
    orderId,
    status,
    rejectionReason,
    total: { amountMinor, currency: "TRY" },
    itemCount: 2,
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: "2026-12-01T10:01:00Z",
  };
}

afterEach(() => window.history.replaceState(null, "", "/"));

describe("OrderListPage", () => {
  it("lists orders with the staff token and loads more with the cursor", async () => {
    const { calls } = mockFetch(
      on("GET", "/api/order/v1/orders?limit=20", {
        status: 200,
        body: { items: [summary(ID1, "CONFIRMED", 129900)], nextCursor: "c2" },
      }),
      on("GET", "/api/order/v1/orders?limit=20&cursor=c2", {
        status: 200,
        body: { items: [summary(ID2, "REJECTED", 5000, "OUT_OF_STOCK")], nextCursor: null },
      }),
    );
    renderWithProviders(<OrderListPage />);

    const first = (await screen.findByRole("link", { name: ID1 })).closest("tr") as HTMLElement;
    expect(screen.getByRole("link", { name: ID1 })).toHaveAttribute("href", `/orders/${ID1}`);
    expect(within(first).getByText("CONFIRMED")).toBeInTheDocument();
    expect(within(first).getAllByRole("cell").map((c) => c.textContent)).toEqual([
      ID1,
      "CONFIRMED",
      "2",
      expect.stringMatching(/^₺1\.299,00$|^1\.299,00\s?₺$|1\.299,00/),
      expect.any(String),
    ]);
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));

    const row = (await screen.findByRole("link", { name: ID2 })).closest("tr") as HTMLElement;
    expect(within(row).getByText("REJECTED")).toBeInTheDocument();
    expect(within(row).getByText("Out of stock")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: ID1 })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    expect(calls.map((c) => c.url)).toEqual(["/api/order/v1/orders?limit=20", "/api/order/v1/orders?limit=20&cursor=c2"]);
  });

  it("shows a failed Load more next to the button and keeps the loaded orders", async () => {
    mockFetch(
      on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [summary(ID1, "PENDING", 100)], nextCursor: "c2" } }),
      on("GET", "/api/order/v1/orders?limit=20&cursor=c2", { status: 503, body: { title: "Unavailable", status: 503 } }),
    );
    renderWithProviders(<OrderListPage />);
    await userEvent.click(await screen.findByRole("button", { name: "Load more" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("More orders could not be loaded.");
    expect(screen.getByRole("link", { name: ID1 })).toBeInTheDocument();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Load more" })).toBeEnabled();
  });

  it("refreshes the list", async () => {
    const { calls } = mockFetch(on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [], nextCursor: null } }));
    renderWithProviders(<OrderListPage />);
    await screen.findByText("No orders yet.");
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(calls).toHaveLength(2));
  });

  it("says so when there are no orders", async () => {
    mockFetch(on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [], nextCursor: null } }));
    renderWithProviders(<OrderListPage />);
    expect(await screen.findByText("No orders yet.")).toBeInTheDocument();
  });

  it("shows loading and then the service error", async () => {
    mockFetch(on("GET", "/api/order/v1/orders?limit=20", { status: 503, body: { title: "Unavailable", status: 503 } }));
    renderWithProviders(<OrderListPage />);
    expect(screen.getByRole("status")).toHaveTextContent("Loading orders");
    expect(await screen.findByRole("alert")).toHaveTextContent("Orders could not be loaded.");
  });

  it("explains a refused request as missing permission", async () => {
    mockFetch(on("GET", "/api/order/v1/orders?limit=20", { status: 403, body: { title: "Forbidden", status: 403 } }));
    renderWithProviders(<OrderListPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/do not have permission.*order-admin/);
  });
});

describe("OrderDetailPage", () => {
  it("shows lines, status and rejection reason", async () => {
    mockFetch(
      on("GET", `/api/order/v1/orders/${ID2}`, {
        status: 200,
        body: {
          ...summary(ID2, "REJECTED", 5000, "PAYMENT_FAILED"),
          lines: [{ sku: "SHOE-42", quantity: 2, unitPrice: { amountMinor: 2500, currency: "TRY" }, lineTotal: { amountMinor: 5000, currency: "TRY" } }],
        },
      }),
    );
    renderWithProviders(<OrderDetailPage />, { route: `/orders/${ID2}`, path: "/orders/:orderId" });

    expect(await screen.findByText("SHOE-42")).toBeInTheDocument();
    expect(screen.getByText("REJECTED")).toBeInTheDocument();
    expect(screen.getByText("Payment failed")).toBeInTheDocument();
    const row = screen.getByText("SHOE-42").closest("tr") as HTMLElement;
    expect(within(row).getAllByRole("cell").map((c) => c.textContent)).toEqual([
      "SHOE-42",
      "2",
      expect.stringMatching(/25,00/),
      expect.stringMatching(/50,00/),
    ]);
  });

  it("reads a malformed order id like a missing order", async () => {
    mockFetch(on("GET", "/api/order/v1/orders/not-an-id", { status: 400, body: { title: "Bad Request", status: 400 } }));
    renderWithProviders(<OrderDetailPage />, { route: "/orders/not-an-id", path: "/orders/:orderId" });
    expect(await screen.findByRole("alert")).toHaveTextContent("This order does not exist.");
  });

  it("explains a refused request as missing permission", async () => {
    mockFetch(on("GET", `/api/order/v1/orders/${ID1}`, { status: 403, body: { title: "Forbidden", status: 403 } }));
    renderWithProviders(<OrderDetailPage />, { route: `/orders/${ID1}`, path: "/orders/:orderId" });
    expect(await screen.findByRole("alert")).toHaveTextContent(/do not have permission.*order-admin/);
  });

  it("says when the order does not exist", async () => {
    mockFetch(on("GET", `/api/order/v1/orders/${ID1}`, { status: 404, body: { title: "Not Found", status: 404 } }));
    renderWithProviders(<OrderDetailPage />, { route: `/orders/${ID1}`, path: "/orders/:orderId" });
    expect(await screen.findByRole("alert")).toHaveTextContent("This order does not exist.");
  });
});

describe("orders and roles", () => {
  it("sends the staff token with the list and the detail request", async () => {
    const { calls } = mockFetch(
      on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [summary(ID1, "CONFIRMED", 100)], nextCursor: null } }),
      on("GET", `/api/order/v1/orders/${ID1}`, {
        status: 200,
        body: { ...summary(ID1, "CONFIRMED", 100), lines: [] },
      }),
    );
    window.history.replaceState(null, "", "/orders");
    render(<App auth={fakeStaffAuth(staffUser(["order-admin"]))} />);
    await userEvent.click(await screen.findByRole("link", { name: ID1 }));
    expect(await screen.findByText("Last update")).toBeInTheDocument();
    expect(calls.map((c) => [c.url, c.headers["authorization"]])).toEqual([
      ["/api/order/v1/orders?limit=20", "Bearer staff-token"],
      [`/api/order/v1/orders/${ID1}`, "Bearer staff-token"],
    ]);
  });

  it("hides the page and the navigation entry from staff without order-admin, and calls nothing", async () => {
    const { calls } = mockFetch();
    window.history.replaceState(null, "", "/orders");
    render(<App auth={fakeStaffAuth(staffUser(["catalog-admin", "pricing-admin", "inventory-admin"]))} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("order-admin");
    expect(screen.queryByRole("link", { name: "Orders" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Orders" })).not.toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("shows the navigation entry and page to order-admin", async () => {
    mockFetch(on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [], nextCursor: null } }));
    window.history.replaceState(null, "", "/orders");
    render(<App auth={fakeStaffAuth(staffUser(["order-admin"]))} />);
    expect(await screen.findByRole("heading", { name: "Orders" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Orders" })).toBeInTheDocument();
  });
});

describe("list after a cancellation", () => {
  it("is read again when staff return to it", async () => {
    const order = { ...summary(ID1, "CONFIRMED", 100), lines: [] };
    const after = { ...order, cancellation: { status: "REQUESTED", requestedAt: "2026-12-01T10:05:00Z" } };
    const { calls } = mockFetch(
      on("GET", "/api/order/v1/orders?limit=20", { status: 200, body: { items: [summary(ID1, "CONFIRMED", 100)], nextCursor: null } }),
      on("GET", `/api/order/v1/orders/${ID1}`, { status: 200, body: order }),
      on("POST", `/api/order/v1/orders/${ID1}/cancellation`, { status: 202, body: after }),
    );
    window.history.replaceState(null, "", "/orders");
    render(<App auth={fakeStaffAuth(staffUser(["order-admin"]))} />);
    await userEvent.click(await screen.findByRole("link", { name: ID1 }));
    await userEvent.click(await screen.findByRole("button", { name: "Cancel order" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel whole order" }));
    await screen.findByText(/Cancellation requested\./);
    await userEvent.click(screen.getByRole("link", { name: /Back to orders/ }));
    await waitFor(() => expect(calls.filter((c) => c.url === "/api/order/v1/orders?limit=20")).toHaveLength(2));
  });
});
