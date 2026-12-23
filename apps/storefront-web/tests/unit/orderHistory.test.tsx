import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { AuthUser } from "../../src/services/auth/authClient";
import { OrderHistoryPage } from "../../src/features/orders/OrderHistoryPage";
import { customer, fakeAuthClient, mockFetch, on, renderWithProviders } from "./support";

const LIST = "/api/order/v1/orders?limit=20";

function summary(n: number, status = "CONFIRMED") {
  const id = `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`;
  return {
    orderId: id,
    status,
    total: { amountMinor: 129900, currency: "TRY" },
    itemCount: n,
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: "2026-12-01T10:05:00Z",
  };
}

function renderHistory(session: AuthUser | null = customer, auth = fakeAuthClient(session)) {
  return renderWithProviders(<OrderHistoryPage />, { route: "/orders", path: "/orders", authClient: auth });
}

describe("OrderHistoryPage", () => {
  it("lists the orders with links to the order page and loads more with the cursor", async () => {
    const { calls } = mockFetch(
      on("GET", LIST, { status: 200, body: { items: [summary(2), summary(1, "PENDING")], nextCursor: "abc" } }),
      on("GET", `${LIST}&cursor=abc`, { status: 200, body: { items: [summary(3, "REJECTED")], nextCursor: null } }),
    );
    renderHistory();
    const list = await screen.findByRole("list", { name: /Orders/ });
    expect(list.querySelectorAll("li")).toHaveLength(2);
    expect(screen.getAllByRole("link", { name: /Order from/ })[0]).toHaveAttribute("href", "/orders/00000000-0000-4000-8000-000000000002");
    expect(calls[0]?.headers["authorization"]).toBe("Bearer token-1");
    expect(screen.getAllByText(/₺1\.299,00/)).toHaveLength(2);

    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText(/Rejected/)).toBeInTheDocument();
    expect(list.querySelectorAll("li")).toHaveLength(3);
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  });

  it("shows an empty state", async () => {
    mockFetch(on("GET", LIST, { status: 200, body: { items: [], nextCursor: null } }));
    renderHistory();
    expect(await screen.findByText("You have not placed any orders yet.")).toBeInTheDocument();
  });

  it("shows the problem and retries", async () => {
    let failing = true;
    mockFetch(on("GET", LIST, () => (failing ? { status: 500, body: { title: "Boom", status: 500 } } : { status: 200, body: { items: [summary(1)], nextCursor: null } })));
    renderHistory();
    expect(await screen.findByRole("alert")).toHaveTextContent("Boom");
    failing = false;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("link", { name: /Order from/ })).toBeInTheDocument();
  });

  it("asks guests to sign in without calling the service", async () => {
    const { calls } = mockFetch();
    renderHistory(null);
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("keeps the loaded orders and offers one retry when 'load more' fails", async () => {
    let failing = true;
    mockFetch(
      on("GET", LIST, { status: 200, body: { items: [summary(2)], nextCursor: "abc" } }),
      on("GET", `${LIST}&cursor=abc`, () =>
        failing ? { status: 500, body: { title: "Boom", status: 500 } } : { status: 200, body: { items: [summary(1)], nextCursor: null } },
      ),
    );
    renderHistory();
    await userEvent.click(await screen.findByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("More orders could not be loaded");
    expect(screen.getAllByRole("link", { name: /Order from/ })).toHaveLength(1);
    expect(screen.getAllByRole("button")).toHaveLength(1);
    failing = false;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findAllByRole("link", { name: /Order from/ })).toHaveLength(2);
    // the button is gone: focus moved to the first new order, and it was announced
    await waitFor(() => expect(screen.getAllByRole("link", { name: /Order from/ })[1]).toHaveFocus());
    expect(screen.getByRole("status")).toHaveTextContent("1 more order loaded");
  });

  it("forgets the orders when the session expires", async () => {
    const auth = fakeAuthClient(customer);
    mockFetch(on("GET", LIST, { status: 200, body: { items: [summary(1)], nextCursor: null } }));
    renderHistory(customer, auth);
    expect(await screen.findByRole("link", { name: /Order from/ })).toBeInTheDocument();
    act(() => auth.emit(null));
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Order from/ })).not.toBeInTheDocument();
  });
});
