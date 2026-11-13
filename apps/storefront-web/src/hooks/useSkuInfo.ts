import { useQuery } from "@tanstack/react-query";
import { listStock, type StockItem } from "../services/api/inventoryApi";
import { listPrices, type Price } from "../services/api/pricingApi";

export type SkuInfo = {
  prices: Map<string, Price>;
  stock: Map<string, StockItem>;
  isPending: boolean;
  pricesError: unknown;
  stockError: unknown;
};

/** Current prices and stock for a set of SKUs (display only; checkout uses a quote). */
export function useSkuInfo(skus: readonly string[]): SkuInfo {
  const key = [...new Set(skus)].sort();
  const enabled = key.length > 0;
  const prices = useQuery({ queryKey: ["prices", key], queryFn: () => listPrices(key), enabled });
  const stock = useQuery({ queryKey: ["stock", key], queryFn: () => listStock(key), enabled });
  return {
    prices: new Map((prices.data ?? []).map((p) => [p.sku, p])),
    stock: new Map((stock.data ?? []).map((s) => [s.sku, s])),
    isPending: enabled && (prices.isPending || stock.isPending),
    pricesError: prices.error,
    stockError: stock.error,
  };
}

export type Availability = "IN_STOCK" | "LOW_STOCK" | "OUT_OF_STOCK" | "UNKNOWN";

export const LOW_STOCK_THRESHOLD = 5;

export function availabilityOf(item: StockItem | undefined): Availability {
  if (!item) return "UNKNOWN";
  if (item.available <= 0) return "OUT_OF_STOCK";
  if (item.available <= LOW_STOCK_THRESHOLD) return "LOW_STOCK";
  return "IN_STOCK";
}

/** CSS modifier for the availability dot. */
export function availabilityClass(availability: Availability): string {
  switch (availability) {
    case "IN_STOCK":
      return "availability in";
    case "LOW_STOCK":
      return "availability low";
    case "OUT_OF_STOCK":
    case "UNKNOWN":
      return "availability out";
  }
}

export function availabilityLabel(item: StockItem | undefined): string {
  switch (availabilityOf(item)) {
    case "IN_STOCK":
      return "In stock";
    case "LOW_STOCK":
      return `Only ${item?.available ?? 0} left`;
    case "OUT_OF_STOCK":
      return "Out of stock";
    case "UNKNOWN":
      return "Not available";
  }
}
