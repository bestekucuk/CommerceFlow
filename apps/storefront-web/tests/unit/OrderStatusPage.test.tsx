import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { OrderStatusPage } from "../../src/features/orders/OrderStatusPage";
import { mockFetch, renderWithProviders, sequence } from "./support";

function order(status: string, rejectionReason: string | null = null) {
  return {
    status: 200,
    body: {
      orderId: "ord-1",
      status,
      lines: [
        {
          sku: "SHOE-42",
          quantity: 2,
          unitPrice: { amountMinor: 129900, currency: "TRY" },
          lineTotal: { amountMinor: 259800, currency: "TRY" },
        },
      ],
      total: { amountMinor: 259800, currency: "TRY" },
      rejectionReason,
    },
  };
}

function renderOrder() {
  return renderWithProviders(<OrderStatusPage pollIntervalMs={20} />, { route: "/orders/ord-1", path: "/orders/:orderId" });
}

describe("OrderStatusPage", () => {
  it("polls while the order is PENDING and stops when it is CONFIRMED", async () => {
    const { calls } = mockFetch(sequence("GET", "/api/order/v1/orders/ord-1", [order("PENDING"), order("PENDING"), order("CONFIRMED")]));
    renderOrder();

    expect(await screen.findByText("Processing.")).toBeInTheDocument();
    expect(await screen.findByText("Confirmed.")).toBeInTheDocument();
    expect(screen.getAllByText("₺2.598,00").length).toBeGreaterThan(0);

    const callsAtConfirm = calls.length;
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(calls.length).toBe(callsAtConfirm);
    expect(callsAtConfirm).toBe(3);
  });

  it("shows why an order was rejected", async () => {
    mockFetch(sequence("GET", "/api/order/v1/orders/ord-1", [order("REJECTED", "Payment declined")]));
    renderOrder();

    expect(await screen.findByText(/Your order could not be completed: Payment declined/)).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Not completed.");
  });
});
