import { appConfig } from "../config";
import type { components } from "./generated/inventory";
import { ApiError, queryString, request } from "./http";

export type StockItem = components["schemas"]["StockItem"];

export type VersionedStock = { stock: StockItem; etag: string | null };

const base = () => `${appConfig.inventoryApiUrl}/v1/stock`;

/** Stock of a SKU, or null when inventory-service has no item yet (404). */
export async function getStock(sku: string): Promise<VersionedStock | null> {
  try {
    const { data, etag } = await request<StockItem>(`${base()}/${encodeURIComponent(sku)}`);
    return { stock: data, etag };
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return null;
    throw error;
  }
}

export async function listStock(skus: readonly string[]): Promise<StockItem[]> {
  if (skus.length === 0) return [];
  const { data } = await request<{ items: StockItem[] }>(`${base()}${queryString({ sku: skus })}`);
  return data.items;
}

/**
 * Records a stock count with If-Match. Throws ApiError 409 (stock-below-reserved),
 * 412 (changed by someone else) or 428 (If-Match missing).
 */
export async function setOnHand(sku: string, onHand: number, etag: string | null): Promise<VersionedStock> {
  const headers: Record<string, string> = etag ? { "If-Match": etag } : {};
  const { data, etag: newEtag } = await request<StockItem>(`${base()}/${encodeURIComponent(sku)}/on-hand`, {
    method: "PUT",
    authenticated: true,
    body: { onHand },
    headers,
  });
  return { stock: data, etag: newEtag };
}
