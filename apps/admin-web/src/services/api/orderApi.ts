import { appConfig } from "../config";
import type { components, operations } from "./generated/order";
import { queryString, request } from "./http";

export type Order = components["schemas"]["Order"];
export type OrderSummary = components["schemas"]["OrderSummary"];
export type OrderLine = components["schemas"]["OrderLine"];
export type OrderStatus = OrderSummary["status"];
export type CancellationStatus = components["schemas"]["Cancellation"]["status"];

/** One page of orders, newest first (keyset pagination). */
export type OrderPage = operations["listOrders"]["responses"][200]["content"]["application/json"];

const base = () => `${appConfig.orderApiUrl}/v1/orders`;

/** One page of orders. With the role order-admin: the orders of all customers. */
export async function listOrders(params: { limit?: number; cursor?: string | null } = {}): Promise<OrderPage> {
  const { data } = await request<OrderPage>(`${base()}${queryString({ limit: params.limit, cursor: params.cursor })}`, {
    authenticated: true,
  });
  return data;
}

/** Throws ApiError 404 when the order does not exist (or is not visible to the caller). */
export async function getOrder(orderId: string): Promise<Order> {
  const { data } = await request<Order>(`${base()}/${encodeURIComponent(orderId)}`, { authenticated: true });
  return data;
}

/**
 * Asks to cancel a confirmed order. The answer (202) only records the request; poll the order for the outcome.
 * Safe to repeat: an order has at most one cancellation.
 */
export async function cancelOrder(orderId: string): Promise<Order> {
  const { data } = await request<Order>(`${base()}/${encodeURIComponent(orderId)}/cancellation`, {
    method: "POST",
    authenticated: true,
  });
  return data;
}
