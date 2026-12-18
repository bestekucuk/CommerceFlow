import { appConfig } from "../config";
import type { components } from "./generated/pricing";
import { ApiError, queryString, request } from "./http";

export type Price = components["schemas"]["Price"];
export type SetPriceRequest = components["schemas"]["SetPriceRequest"];

export type VersionedPrice = { price: Price; etag: string | null };

const base = () => `${appConfig.pricingApiUrl}/v1/prices`;

/** Current price of a SKU, or null when the SKU has no price yet (404). */
export async function getPrice(sku: string): Promise<VersionedPrice | null> {
  try {
    const { data, etag } = await request<Price>(`${base()}/${encodeURIComponent(sku)}`);
    return { price: data, etag };
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return null;
    throw error;
  }
}

export async function listPrices(skus: readonly string[]): Promise<Price[]> {
  if (skus.length === 0) return [];
  const { data } = await request<{ items: Price[] }>(`${base()}${queryString({ sku: skus })}`);
  return data.items;
}

/**
 * Creates a price (etag null: no precondition) or updates it with If-Match.
 * Throws ApiError 412 (changed by someone else) or 428 (If-Match missing).
 */
export async function setPrice(sku: string, body: SetPriceRequest, etag: string | null): Promise<VersionedPrice> {
  const headers: Record<string, string> = etag ? { "If-Match": etag } : {};
  const { data, etag: newEtag } = await request<Price>(`${base()}/${encodeURIComponent(sku)}`, {
    method: "PUT",
    authenticated: true,
    body,
    headers,
  });
  return { price: data, etag: newEtag };
}
