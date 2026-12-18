import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { App } from "../../src/app/App";
import { fakeStaffAuth, mockFetch, on } from "./support";

describe("App", () => {
  it("renders the application title and opens the product list", async () => {
    mockFetch(on("GET", "/api/product/v1/products", { status: 200, body: { items: [], nextCursor: null } }));
    render(<App auth={fakeStaffAuth()} />);
    expect(await screen.findByText("No products yet.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "CommerceFlow Admin" })).toBeInTheDocument();
  });
});
