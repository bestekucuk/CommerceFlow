import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { App } from "../../src/app/App";
import { writeCart } from "../../src/features/cart/cartStorage";
import { mockFetch, on } from "./support";

describe("App", () => {
  it("renders the store title, the catalog and the cart count", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 2 }]);
    mockFetch(on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } }));
    render(<App authClient={null} />);
    expect(screen.getByRole("heading", { level: 1, name: "CommerceFlow Store" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Cart, 2 items" })).toHaveTextContent("Cart2");
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
  });
});
