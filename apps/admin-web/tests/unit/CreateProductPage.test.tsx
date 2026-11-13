import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { CreateProductPage } from "../../src/features/products/CreateProductPage";
import { mockFetch, on, renderWithProviders } from "./support";

const product = {
  id: "0b8f3c1e-8a65-4c3b-9d1a-1b2c3d4e5f60",
  name: "Trail Shoe",
  description: null,
  categoryId: null,
  status: "DRAFT",
  skus: [{ sku: "SHOE-42", name: "Size 42" }],
  createdAt: "2026-11-13T10:00:00Z",
};

function renderPage() {
  return renderWithProviders(<CreateProductPage />, { route: "/products/new", path: "/products/new" });
}

describe("CreateProductPage", () => {
  it("shows validation messages and sends nothing when the form is invalid", async () => {
    const { calls } = mockFetch();
    renderPage();
    await userEvent.type(screen.getByLabelText("SKU code 1"), "x");
    await userEvent.click(screen.getByRole("button", { name: "Create product" }));

    expect(await screen.findByText("Enter a product name")).toBeInTheDocument();
    expect(screen.getByText(/3-40 characters/)).toBeInTheDocument();
    expect(screen.getByText("Enter a SKU name")).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveAttribute("aria-invalid", "true");
    expect(calls).toHaveLength(0);
  });

  it("rejects duplicate SKU codes in the form", async () => {
    mockFetch();
    renderPage();
    await userEvent.type(screen.getByLabelText("Name"), "Trail Shoe");
    await userEvent.type(screen.getByLabelText("SKU code 1"), "SHOE-42");
    await userEvent.type(screen.getByLabelText("SKU name 1"), "Size 42");
    await userEvent.click(screen.getByRole("button", { name: "Add SKU" }));
    await userEvent.type(screen.getByLabelText("SKU code 2"), "shoe-42");
    await userEvent.type(screen.getByLabelText("SKU name 2"), "Again");
    await userEvent.click(screen.getByRole("button", { name: "Create product" }));

    expect(await screen.findByText("SKU codes must be unique")).toBeInTheDocument();
  });

  it("creates the product with upper-case SKUs and opens it", async () => {
    const { calls } = mockFetch(on("POST", "/api/product/v1/products", { status: 201, body: product }));
    renderPage();
    await userEvent.type(screen.getByLabelText("Name"), "Trail Shoe");
    await userEvent.type(screen.getByLabelText("SKU code 1"), "shoe-42");
    await userEvent.type(screen.getByLabelText("SKU name 1"), "Size 42");
    await userEvent.click(screen.getByRole("button", { name: "Create product" }));

    expect(await screen.findByTestId("location")).toHaveTextContent(`/products/${product.id}`);
    expect(calls[0]?.body).toEqual({
      name: "Trail Shoe",
      description: null,
      skus: [{ sku: "SHOE-42", name: "Size 42" }],
    });
  });

  it("explains a duplicate SKU reported by product-service (409)", async () => {
    mockFetch(
      on("POST", "/api/product/v1/products", {
        status: 409,
        body: { title: "Duplicate SKU", status: 409, detail: "SKU SHOE-42 already exists" },
      }),
    );
    renderPage();
    await userEvent.type(screen.getByLabelText("Name"), "Trail Shoe");
    await userEvent.type(screen.getByLabelText("SKU code 1"), "SHOE-42");
    await userEvent.type(screen.getByLabelText("SKU name 1"), "Size 42");
    await userEvent.click(screen.getByRole("button", { name: "Create product" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/already exists on another product/);
    expect(alert).toHaveTextContent("SKU SHOE-42 already exists");
  });
});
