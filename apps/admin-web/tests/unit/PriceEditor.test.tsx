import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { PriceEditor } from "../../src/features/pricing/PriceEditor";
import { mockFetch, on, renderWithProviders, sequence } from "./support";

const URL = "/api/pricing/v1/prices/SHOE-42";

function price(amountMinor: number, version: number) {
  return {
    status: 200,
    body: { sku: "SHOE-42", price: { amountMinor, currency: "TRY" }, version, updatedAt: "2026-11-13T10:00:00Z" },
    headers: { ETag: `"${version}"` },
  };
}

async function enterAmount(value: string) {
  const input = await screen.findByLabelText("Amount");
  await waitFor(() => expect(input).not.toHaveValue(""));
  await userEvent.clear(input);
  await userEvent.type(input, value);
  await userEvent.click(screen.getByRole("button", { name: "Save price" }));
}

describe("PriceEditor", () => {
  it("updates the price with If-Match and the amount in minor units", async () => {
    const { calls } = mockFetch(on("GET", URL, price(129900, 3)), on("PUT", URL, price(149950, 4)));
    renderWithProviders(<PriceEditor sku="SHOE-42" />);

    expect(await screen.findByText(/1\.299,00/)).toBeInTheDocument();
    await enterAmount("1499.50");

    expect(await screen.findByText("Price saved.")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(put?.headers["if-match"]).toBe('"3"');
    expect(put?.body).toEqual({ amountMinor: 149950, currency: "TRY" });
    expect(screen.getByText(/1\.499,50/)).toBeInTheDocument();
  });

  it("creates a missing price without If-Match", async () => {
    const { calls } = mockFetch(on("GET", URL, { status: 404, body: { title: "Not found" } }), on("PUT", URL, { ...price(1000, 0), status: 201 }));
    renderWithProviders(<PriceEditor sku="SHOE-42" />);

    expect(await screen.findByText(/No price yet/)).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("Amount"), "10");
    await userEvent.click(screen.getByRole("button", { name: "Save price" }));

    expect(await screen.findByText("Price saved.")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(put?.headers["if-match"]).toBeUndefined();
  });

  it("on 412 asks to re-read, then reloads the current price", async () => {
    const { calls } = mockFetch(
      sequence("GET", URL, [price(129900, 3), price(139900, 5)]),
      on("PUT", URL, { status: 412, body: { title: "Precondition failed", status: 412 } }),
    );
    renderWithProviders(<PriceEditor sku="SHOE-42" />);
    await enterAmount("1499.50");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/changed by someone else/);
    expect(alert).toHaveTextContent(/1\.499,50/);
    expect(screen.getByRole("button", { name: "Save price" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Reload current price" }));

    expect(await screen.findByText(/1\.399,00/)).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(screen.getByLabelText("Amount")).toHaveValue("1399.00");
    expect(calls.filter((c) => c.method === "GET")).toHaveLength(2);
  });

  it("treats 428 (missing If-Match) as a re-read prompt too", async () => {
    mockFetch(on("GET", URL, price(129900, 3)), on("PUT", URL, { status: 428, body: { title: "Precondition required" } }));
    renderWithProviders(<PriceEditor sku="SHOE-42" />);
    await enterAmount("1");

    expect(await screen.findByRole("button", { name: "Reload current price" })).toBeInTheDocument();
  });

  it("validates the amount before calling the service", async () => {
    const { calls } = mockFetch(on("GET", URL, price(129900, 3)));
    renderWithProviders(<PriceEditor sku="SHOE-42" />);
    await enterAmount("12.345");

    expect(await screen.findByText(/Use digits and an optional decimal part/)).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(0);
  });
});
