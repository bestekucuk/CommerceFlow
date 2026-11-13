import { appConfig } from "../config";
import type { components } from "./generated/product";
import { queryString, request } from "./http";

export type Product = components["schemas"]["Product"];
export type Sku = components["schemas"]["Sku"];
export type CreateProductRequest = components["schemas"]["CreateProductRequest"];

/**
 * ASSUMED SHAPE — product-service has no list endpoint in contracts/openapi yet.
 * Assumed: GET /v1/products?limit=50&cursor=... -> { items: Product[], nextCursor: string | null }.
 * TODO(CF-066): replace with the generated type once the endpoint is in product-service.v1.yaml.
 */
export type ProductPage = {
  items: Product[];
  nextCursor: string | null;
};

const base = () => `${appConfig.productApiUrl}/v1/products`;

export async function listProducts(params: { limit?: number; cursor?: string | null } = {}): Promise<ProductPage> {
  const { data } = await request<ProductPage>(`${base()}${queryString({ limit: params.limit ?? 50, cursor: params.cursor })}`);
  return data;
}

export async function getProduct(id: string): Promise<Product> {
  const { data } = await request<Product>(`${base()}/${encodeURIComponent(id)}`);
  return data;
}

export async function createProduct(body: CreateProductRequest): Promise<Product> {
  const { data } = await request<Product>(base(), { method: "POST", body });
  return data;
}
