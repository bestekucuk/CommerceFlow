import type { Product } from "../../services/api/productApi";

export function sellerPath(seller: string): string {
  return `/sellers/${encodeURIComponent(seller)}`;
}

/** The shops of these products, each once, in alphabetical order. */
export function sellersOf(products: readonly Product[]): string[] {
  return [...new Set(products.flatMap((p) => (p.seller ? [p.seller] : [])))].sort((a, b) => a.localeCompare(b));
}
