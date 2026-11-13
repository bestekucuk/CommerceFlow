import { describe, expect, it } from "vitest";
import { ApiError, chunk, queryString, request } from "../../src/services/api/http";
import { mockFetch, on } from "./support";

describe("http client", () => {
  it("returns data and ETag and sends a W3C traceparent", async () => {
    const { calls } = mockFetch(on("GET", "/x", { status: 200, body: { a: 1 }, headers: { ETag: '"3"' } }));
    const result = await request<{ a: number }>("/x");
    expect(result).toEqual({ status: 200, data: { a: 1 }, etag: '"3"' });
    expect(calls[0]?.headers["traceparent"]).toMatch(/^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
  });

  it("throws ApiError with the problem details", async () => {
    mockFetch(
      on("PUT", "/x", {
        status: 409,
        body: { type: "https://commerceflow.dev/problems/stock-below-reserved", title: "Stock below reserved", status: 409 },
      }),
    );
    const error = await request("/x", { method: "PUT", body: {} }).catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).status).toBe(409);
    expect((error as ApiError).problemCode).toBe("stock-below-reserved");
  });

  it("repeats array query parameters and skips empty ones", () => {
    expect(queryString({ sku: ["A-1", "B-2"], limit: 50, cursor: null })).toBe("?sku=A-1&sku=B-2&limit=50");
    expect(queryString({ cursor: undefined })).toBe("");
  });

  it("splits unique SKUs into parts of the API limit", () => {
    const skus = Array.from({ length: 205 }, (_, i) => `SKU-${i}`);
    expect(chunk([...skus, "SKU-0"], 100).map((part) => part.length)).toEqual([100, 100, 5]);
    expect(chunk([], 100)).toEqual([]);
  });
});
