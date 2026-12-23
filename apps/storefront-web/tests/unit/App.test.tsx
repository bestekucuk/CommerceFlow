import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { App } from "../../src/app/App";
import { writeCart } from "../../src/features/cart/cartStorage";
import { appConfig } from "../../src/services/config";
import { mockFetch, on } from "./support";

describe("App", () => {
  afterEach(() => {
    appConfig.demoStore = false;
  });

  it("says that it is a demo only when built as one", async () => {
    mockFetch(on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } }));
    const { unmount } = render(<App authClient={null} />);
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
    expect(screen.queryByRole("note")).not.toBeInTheDocument();
    unmount();
    appConfig.demoStore = true;
    render(<App authClient={null} />);
    expect(screen.getByRole("note")).toHaveTextContent("no payment is taken and nothing is shipped");
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
  });

  it("renders the store title, the catalog and the cart count", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 2 }]);
    mockFetch(on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } }));
    render(<App authClient={null} />);
    expect(screen.getByRole("heading", { level: 1, name: "CommerceFlow Store" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Cart, 2 items" })).toHaveTextContent("Cart2");
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
  });
});
