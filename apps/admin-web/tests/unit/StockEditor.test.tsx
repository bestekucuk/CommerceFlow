import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { StockEditor } from "../../src/features/inventory/StockEditor";
import { mockFetch, on, renderWithProviders, sequence } from "./support";

const GET_URL = "/api/inventory/v1/stock/SHOE-42";
const PUT_URL = "/api/inventory/v1/stock/SHOE-42/on-hand";

function stock(onHand: number, reserved: number, version: number) {
  return {
    status: 200,
    body: {
      sku: "SHOE-42",
      productId: "0b8f3c1e-8a65-4c3b-9d1a-1b2c3d4e5f60",
      onHand,
      reserved,
      available: onHand - reserved,
      version,
    },
    headers: { ETag: `"${version}"` },
  };
}

async function enterCount(value: string) {
  const input = await screen.findByLabelText("Counted on hand");
  await waitFor(() => expect(input).not.toHaveValue(""));
  await userEvent.clear(input);
  await userEvent.type(input, value);
  await userEvent.click(screen.getByRole("button", { name: "Save count" }));
}

describe("StockEditor", () => {
  it("records the count with If-Match", async () => {
    const { calls } = mockFetch(on("GET", GET_URL, stock(10, 2, 7)), on("PUT", PUT_URL, stock(25, 2, 8)));
    renderWithProviders(<StockEditor sku="SHOE-42" />);
    await enterCount("25");

    expect(await screen.findByText("Stock count saved.")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(put?.headers["if-match"]).toBe('"7"');
    expect(put?.body).toEqual({ onHand: 25 });
    expect(screen.getByTestId("stock-SHOE-42-available")).toHaveTextContent("Available23");
  });

  it("explains 409 stock-below-reserved and re-reads the reserved count", async () => {
    const { calls } = mockFetch(
      sequence("GET", GET_URL, [stock(10, 4, 7), stock(10, 6, 8)]),
      on("PUT", PUT_URL, {
        status: 409,
        body: { type: "https://commerceflow.dev/problems/stock-below-reserved", title: "Stock below reserved", status: 409 },
      }),
    );
    renderWithProviders(<StockEditor sku="SHOE-42" />);
    await enterCount("3");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Count below reserved stock.");
    expect(alert).toHaveTextContent(/3 is less than the/);
    await waitFor(() => expect(alert).toHaveTextContent(/6 units reserved/));
    expect(calls.filter((c) => c.method === "GET")).toHaveLength(2);
  });

  it("on 412 asks to re-read the stock", async () => {
    mockFetch(
      sequence("GET", GET_URL, [stock(10, 0, 7), stock(12, 0, 9)]),
      on("PUT", PUT_URL, { status: 412, body: { title: "Precondition failed" } }),
    );
    renderWithProviders(<StockEditor sku="SHOE-42" />);
    await enterCount("11");

    expect(await screen.findByRole("alert")).toHaveTextContent(/changed by someone else/);
    await userEvent.click(screen.getByRole("button", { name: "Reload current stock" }));
    await waitFor(() => expect(screen.getByLabelText("Counted on hand")).toHaveValue("12"));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("rejects decimals before calling the service", async () => {
    const { calls } = mockFetch(on("GET", GET_URL, stock(10, 0, 7)));
    renderWithProviders(<StockEditor sku="SHOE-42" />);
    await enterCount("2.5");

    expect(await screen.findByText("Enter a whole number, 0 or more")).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(0);
  });

  it("says when the stock item does not exist yet", async () => {
    mockFetch(on("GET", GET_URL, { status: 404, body: { title: "Not found" } }));
    renderWithProviders(<StockEditor sku="SHOE-42" />);

    expect(await screen.findByText(/No stock item yet/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Check again" })).toBeInTheDocument();
  });
});
