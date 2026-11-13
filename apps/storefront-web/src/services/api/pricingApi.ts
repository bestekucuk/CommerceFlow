import { appConfig } from "../config";
import type { components } from "./generated/pricing";
import { chunk, queryString, request } from "./http";

export type Price = components["schemas"]["Price"];
export type Quote = components["schemas"]["Quote"];
export type CreateQuoteRequest = components["schemas"]["CreateQuoteRequest"];

/** Current prices of the SKUs; unpriced SKUs are simply missing. Splits into calls of 100. */
export async function listPrices(skus: readonly string[]): Promise<Price[]> {
  const pages = await Promise.all(
    chunk(skus, 100).map((part) =>
      request<{ items: Price[] }>(`${appConfig.pricingApiUrl}/v1/prices${queryString({ sku: part })}`),
    ),
  );
  return pages.flatMap((page) => page.data.items);
}

/**
 * Prices the basket and freezes the result (ADR-0012: prices never come from the browser).
 * Throws ApiError 422 with `skus` when some SKU has no price (unpriced-sku).
 */
export async function createQuote(body: CreateQuoteRequest): Promise<Quote> {
  const { data } = await request<Quote>(`${appConfig.pricingApiUrl}/v1/quotes`, { method: "POST", body });
  return data;
}
