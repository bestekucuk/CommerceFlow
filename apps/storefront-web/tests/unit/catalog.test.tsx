import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { readCart } from "../../src/features/cart/cartStorage";
import { ProductDetailPage } from "../../src/features/catalog/ProductDetailPage";
import { ProductListPage } from "../../src/features/catalog/ProductListPage";
import { jacket, price, shoe, SHOE_ID, stock } from "./fixtures";
import { mockFetch, on, renderWithProviders } from "./support";

describe("ProductListPage", () => {
  it("shows products with their lowest price and availability", async () => {
    const { calls } = mockFetch(
      on("GET", "/api/product/v1/products", { status: 200, body: { items: [shoe, jacket], nextCursor: null } }),
      on("GET", "/api/pricing/v1/prices", { status: 200, body: { items: [price("SHOE-42", 129900), price("SHOE-43", 119900)] } }),
      on("GET", "/api/inventory/v1/stock", { status: 200, body: { items: [stock("SHOE-42", 3), stock("JACKET-M", 2, 2)] } }),
    );
    renderWithProviders(<ProductListPage />, { route: "/", path: "/" });

    const shoeCard = (await screen.findByRole("link", { name: "Trail Shoe" })).closest("li");
    if (!shoeCard) throw new Error("card missing");
    expect(await within(shoeCard).findByText(/from ₺1\.199,00/)).toBeInTheDocument();
    expect(within(shoeCard).getByText("In stock")).toBeInTheDocument();

    const jacketCard = screen.getByRole("link", { name: "Rain Jacket" }).closest("li");
    if (!jacketCard) throw new Error("card missing");
    expect(within(jacketCard).getByText("Price not available")).toBeInTheDocument();
    expect(within(jacketCard).getByText("Out of stock")).toBeInTheDocument();

    const priceCall = calls.find((c) => c.url.startsWith("/api/pricing/"));
    expect(priceCall?.url).toBe("/api/pricing/v1/prices?sku=JACKET-M&sku=SHOE-42&sku=SHOE-43");
  });
});

describe("shops", () => {
  const pump = { ...shoe, name: "Pump", brand: "Maison", seller: "Carrie's Closet", imageUrl: "/catalog/pump.jpg" };

  it("shows brand, photo and a link to the shop", async () => {
    mockFetch(
      on("GET", "/api/product/v1/products", { status: 200, body: { items: [pump, jacket], nextCursor: null } }),
      on("GET", "/api/pricing/v1/prices", { status: 200, body: { items: [] } }),
      on("GET", "/api/inventory/v1/stock", { status: 200, body: { items: [] } }),
    );
    const { container } = renderWithProviders(<ProductListPage />, { route: "/", path: "/" });

    expect(await screen.findByText("Maison")).toBeInTheDocument();
    const shops = screen.getByRole("navigation", { name: "Shops" });
    expect(within(shops).getAllByRole("link")).toHaveLength(1);
    expect(within(shops).getByRole("link", { name: "Carrie's Closet" })).toHaveAttribute("href", "/sellers/Carrie's%20Closet");
    const photo = container.querySelector("img");
    expect(photo).toHaveAttribute("src", "/catalog/pump.jpg");

    if (photo) fireEvent.error(photo);
    expect(container.querySelector("img")).toBeNull(); // placeholder instead of a broken picture
  });

  it("asks only for the products of the shop on its page", async () => {
    const { calls } = mockFetch(
      on("GET", "/api/product/v1/products", { status: 200, body: { items: [pump], nextCursor: null } }),
      on("GET", "/api/pricing/v1/prices", { status: 200, body: { items: [] } }),
      on("GET", "/api/inventory/v1/stock", { status: 200, body: { items: [] } }),
    );
    renderWithProviders(<ProductListPage />, { route: "/sellers/Carrie's%20Closet", path: "/sellers/:seller" });

    expect(await screen.findByRole("heading", { name: "Carrie's Closet" })).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Pump" })).toBeInTheDocument();
    const url = calls.find((c) => c.url.startsWith("/api/product/"))?.url ?? "";
    expect(new URL(url, "http://x").searchParams.get("seller")).toBe("Carrie's Closet");
  });
});

describe("ProductDetailPage", () => {
  function renderDetail() {
    mockFetch(
      on("GET", `/api/product/v1/products/${SHOE_ID}`, { status: 200, body: shoe }),
      on("GET", "/api/pricing/v1/prices", { status: 200, body: { items: [price("SHOE-42", 129900), price("SHOE-43", 129900)] } }),
      on("GET", "/api/inventory/v1/stock", { status: 200, body: { items: [stock("SHOE-42", 10), stock("SHOE-43", 1, 1)] } }),
    );
    renderWithProviders(<ProductDetailPage />, { route: `/products/${SHOE_ID}`, path: "/products/:productId" });
  }

  it("adds the chosen quantity of a SKU to the cart in localStorage", async () => {
    renderDetail();
    expect(await screen.findByRole("heading", { name: "Trail Shoe" })).toBeInTheDocument();
    const quantity = await screen.findByLabelText("Quantity", { selector: "#qty-SHOE-42" });
    await screen.findAllByText(/₺1\.299,00/);
    await userEvent.clear(quantity);
    await userEvent.type(quantity, "3");
    await userEvent.click(screen.getByRole("button", { name: "Add Size 42 to cart" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Added 3 × Size 42 to the cart.");
    expect(readCart()).toEqual([{ sku: "SHOE-42", quantity: 3 }]);
  });

  it("does not sell a SKU that is out of stock", async () => {
    renderDetail();
    expect(await screen.findByText("Out of stock")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add Size 43 to cart" })).toBeDisabled();
  });
});
