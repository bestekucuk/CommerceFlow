import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { readCart, writeCart } from "../../src/features/cart/cartStorage";
import { CheckoutPage } from "../../src/features/checkout/CheckoutPage";
import { quote } from "./fixtures";
import { mockFetch, on, renderWithProviders, sequence } from "./support";

const QUOTES = "/api/pricing/v1/quotes";
const ORDERS = "/api/order/v1/orders";

function renderCheckout() {
  return renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout" });
}

async function fillForm() {
  await userEvent.type(screen.getByLabelText("E-mail"), "ayse@example.com");
  await userEvent.type(screen.getByLabelText("Full name"), "Ayşe Yılmaz");
  await userEvent.type(screen.getByLabelText("Address"), "Bağdat Cad. 1");
  await userEvent.type(screen.getByLabelText("Postal code"), "34710");
  await userEvent.type(screen.getByLabelText("City"), "İstanbul");
}

describe("CheckoutPage", () => {
  it("prices the cart with a quote and shows the quote total", async () => {
    writeCart([
      { sku: "SHOE-42", quantity: 2 },
      { sku: "JACKET-M", quantity: 1 },
    ]);
    const { calls } = mockFetch(
      on("POST", QUOTES, {
        status: 201,
        body: quote([
          { sku: "SHOE-42", quantity: 2, unit: 129900 },
          { sku: "JACKET-M", quantity: 1, unit: 50050 },
        ]),
      }),
    );
    renderCheckout();

    expect(await screen.findByTestId("quote-total")).toHaveTextContent("₺3.098,50");
    expect(calls[0]?.body).toEqual({
      lines: [
        { sku: "SHOE-42", quantity: 2 },
        { sku: "JACKET-M", quantity: 1 },
      ],
    });
  });

  it("validates the guest details before placing the order", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    const { calls } = mockFetch(on("POST", QUOTES, { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 100 }]) }));
    renderCheckout();
    await screen.findByTestId("quote-total");
    await userEvent.type(screen.getByLabelText("E-mail"), "not-an-email");
    await userEvent.click(screen.getByRole("button", { name: "Place order" }));

    expect(await screen.findByText("Enter a valid e-mail address")).toBeInTheDocument();
    expect(screen.getByText("Enter your full name")).toBeInTheDocument();
    expect(calls.filter((c) => c.url === ORDERS)).toHaveLength(0);
  });

  it("places the order against the quote with an idempotency key, clears the cart and opens the order", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    const { calls } = mockFetch(
      on("POST", QUOTES, { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 129900 }]) }),
      on("POST", ORDERS, { status: 202, body: { orderId: "ord-1", status: "PENDING" } }),
    );
    renderCheckout();
    await screen.findByTestId("quote-total");
    await fillForm();
    await userEvent.click(screen.getByRole("button", { name: "Place order" }));

    expect(await screen.findByTestId("location")).toHaveTextContent("/orders/ord-1");
    const order = calls.find((c) => c.url === ORDERS);
    expect(order?.headers["idempotency-key"]).toMatch(/^[0-9a-f-]{36}$/);
    expect(order?.body).toEqual({
      quoteId: "9a1b2c3d-0000-4000-8000-00000000abcd",
      email: "ayse@example.com",
      shippingAddress: {
        fullName: "Ayşe Yılmaz",
        line1: "Bağdat Cad. 1",
        line2: null,
        city: "İstanbul",
        postalCode: "34710",
        countryCode: "TR",
      },
    });
    expect(readCart()).toEqual([]);
  });

  it("reuses the same idempotency key when the same attempt is retried", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    const { calls } = mockFetch(
      on("POST", QUOTES, { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 129900 }]) }),
      sequence("POST", ORDERS, [
        { status: 503, body: { title: "Service Unavailable", status: 503 } },
        { status: 202, body: { orderId: "ord-2", status: "PENDING" } },
      ]),
    );
    renderCheckout();
    await screen.findByTestId("quote-total");
    await fillForm();
    await userEvent.click(screen.getByRole("button", { name: "Place order" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Your order was not placed.");

    await userEvent.click(screen.getByRole("button", { name: "Place order" }));
    expect(await screen.findByTestId("location")).toHaveTextContent("/orders/ord-2");

    const keys = calls.filter((c) => c.url === ORDERS).map((c) => c.headers["idempotency-key"]);
    expect(keys).toHaveLength(2);
    expect(keys[0]).toBe(keys[1]);
  });

  it("re-quotes instead of ordering when the quote has expired", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    const { calls } = mockFetch(
      sequence("POST", QUOTES, [
        { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 129900 }], "2000-01-01T00:00:00Z") },
        { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 139900 }]) },
      ]),
    );
    renderCheckout();
    await screen.findByTestId("quote-total");
    await fillForm();
    await userEvent.click(screen.getByRole("button", { name: "Place order" }));

    expect(await screen.findByText(/price quote expired/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("quote-total")).toHaveTextContent("₺1.399,00"));
    expect(calls.filter((c) => c.url === ORDERS)).toHaveLength(0);
    expect(calls.filter((c) => c.url === QUOTES)).toHaveLength(2);
  });

  it("lists unpriced SKUs (422) and lets the customer remove them", async () => {
    writeCart([
      { sku: "SHOE-42", quantity: 1 },
      { sku: "JACKET-M", quantity: 1 },
    ]);
    mockFetch(
      on("POST", QUOTES, (call) => {
        const body = call.body as { lines: { sku: string }[] };
        return body.lines.some((l) => l.sku === "JACKET-M")
          ? { status: 422, body: { title: "Unpriced SKU", status: 422, skus: ["JACKET-M"] } }
          : { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 129900 }]) };
      }),
    );
    renderCheckout();

    expect(await screen.findByRole("alert")).toHaveTextContent("cannot be bought right now");
    await userEvent.click(screen.getByRole("button", { name: "Remove JACKET-M" }));

    expect(await screen.findByTestId("quote-total")).toHaveTextContent("₺1.299,00");
    expect(readCart()).toEqual([{ sku: "SHOE-42", quantity: 1 }]);
  });
});
