import { appConfig } from "../config";
import type { components, operations } from "./generated/product";
import { queryString, request } from "./http";

export type Product = components["schemas"]["Product"];
export type Sku = components["schemas"]["Sku"];
export type CreateProductRequest = components["schemas"]["CreateProductRequest"];

/** One page of the catalog, newest first (keyset pagination). */
export type ProductPage = operations["listProducts"]["responses"][200]["content"]["application/json"];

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
  const { data } = await request<Product>(base(), { method: "POST", authenticated: true, body });
  return data;
}
