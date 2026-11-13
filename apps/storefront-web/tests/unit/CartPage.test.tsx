import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { CartPage } from "../../src/features/cart/CartPage";
import { readCart, writeCart } from "../../src/features/cart/cartStorage";
import { price, stock } from "./fixtures";
import { mockFetch, on, renderWithProviders } from "./support";

describe("CartPage", () => {
  it("shows an empty cart", () => {
    mockFetch();
    renderWithProviders(<CartPage />);
    expect(screen.getByText("Your cart is empty.")).toBeInTheDocument();
  });

  it("changes quantities and removes lines", async () => {
    writeCart([
      { sku: "SHOE-42", quantity: 1 },
      { sku: "JACKET-M", quantity: 2 },
    ]);
    mockFetch(
      on("GET", "/api/pricing/v1/prices", { status: 200, body: { items: [price("SHOE-42", 129900)] } }),
      on("GET", "/api/inventory/v1/stock", { status: 200, body: { items: [stock("SHOE-42", 10)] } }),
    );
    renderWithProviders(<CartPage />);

    expect(await screen.findByText("₺1.299,00")).toBeInTheDocument();
    const quantity = screen.getByLabelText("Quantity of SHOE-42");
    await userEvent.clear(quantity);
    await userEvent.type(quantity, "4");
    expect(readCart()).toContainEqual({ sku: "SHOE-42", quantity: 4 });

    await userEvent.click(screen.getByRole("button", { name: "Remove JACKET-M" }));
    expect(readCart()).toEqual([{ sku: "SHOE-42", quantity: 4 }]);
    expect(screen.queryByText("JACKET-M")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to checkout" })).toHaveAttribute("href", "/checkout");
  });
});
