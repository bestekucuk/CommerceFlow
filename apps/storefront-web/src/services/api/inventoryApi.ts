import { appConfig } from "../config";
import type { components } from "./generated/inventory";
import { chunk, queryString, request } from "./http";

export type StockItem = components["schemas"]["StockItem"];

/** Stock of the SKUs; unknown SKUs are simply missing. Splits into calls of 100. */
export async function listStock(skus: readonly string[]): Promise<StockItem[]> {
  const pages = await Promise.all(
    chunk(skus, 100).map((part) =>
      request<{ items: StockItem[] }>(`${appConfig.inventoryApiUrl}/v1/stock${queryString({ sku: part })}`),
    ),
  );
  return pages.flatMap((page) => page.data.items);
}
