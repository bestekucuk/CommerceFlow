import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ProductListPage } from "../../src/features/products/ProductListPage";
import { mockFetch, on, renderWithProviders } from "./support";

function product(id: string, name: string, sku: string) {
  return { id, name, description: null, categoryId: null, status: "DRAFT", skus: [{ sku, name: sku }], createdAt: "2026-11-13T10:00:00Z" };
}

describe("ProductListPage", () => {
  it("lists products and pages with the cursor", async () => {
    const { calls } = mockFetch(
      on("GET", "/api/product/v1/products?limit=50", {
        status: 200,
        body: { items: [product("00000000-0000-4000-8000-000000000001", "Trail Shoe", "SHOE-42")], nextCursor: "c2" },
      }),
      on("GET", "/api/product/v1/products?limit=50&cursor=c2", {
        status: 200,
        body: { items: [product("00000000-0000-4000-8000-000000000002", "Rain Jacket", "JACKET-M")], nextCursor: null },
      }),
    );
    renderWithProviders(<ProductListPage />, { route: "/products", path: "/products" });

    expect(await screen.findByRole("link", { name: "Trail Shoe" })).toHaveAttribute(
      "href",
      "/products/00000000-0000-4000-8000-000000000001",
    );
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));

    expect(await screen.findByRole("link", { name: "Rain Jacket" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
    expect(calls.map((c) => c.url)).toEqual([
      "/api/product/v1/products?limit=50",
      "/api/product/v1/products?limit=50&cursor=c2",
    ]);
  });

  it("explains a missing list endpoint and still allows opening a product by id", async () => {
    mockFetch(on("GET", "/api/product/v1/products", { status: 404, body: { title: "Not Found" } }));
    renderWithProviders(<ProductListPage />, { route: "/products", path: "/products" });

    expect(await screen.findByRole("alert")).toHaveTextContent(/does not offer the product list yet/);
    await userEvent.type(screen.getByLabelText("Open product by id"), "00000000-0000-4000-8000-000000000009");
    await userEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(await screen.findByTestId("location")).toHaveTextContent("/products/00000000-0000-4000-8000-000000000009");
  });
});
