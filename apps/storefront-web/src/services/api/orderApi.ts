import { appConfig } from "../config";
import type { components } from "./generated/order";
import { queryString, request } from "./http";

// Types come from contracts/openapi/order-service.v1.yaml (npm run api:generate).
export type Order = components["schemas"]["Order"];
export type OrderStatus = Order["status"];
export type OrderLine = components["schemas"]["OrderLine"];
export type ShippingAddress = components["schemas"]["Address"];
type CreateOrderRequest = components["schemas"]["CreateOrderRequest"];

/** CONFIRMED and REJECTED are final; PENDING means the saga still runs. */
export function isTerminal(status: OrderStatus | undefined): boolean {
  return status === "CONFIRMED" || status === "REJECTED";
}

const base = () => `${appConfig.orderApiUrl}/v1/orders`;

/**
 * Places a guest order against a pricing quote. Send the same idempotencyKey when retrying
 * the same checkout attempt so a retry never creates a second order.
 */
export async function createOrder(body: CreateOrderRequest, idempotencyKey: string): Promise<Order> {
  const { data } = await request<Order>(base(), {
    method: "POST",
    authenticated: true,
    headers: { "Idempotency-Key": idempotencyKey },
    body,
  });
  return data;
}

export async function getOrder(orderId: string): Promise<Order> {
  const { data } = await request<Order>(`${base()}/${encodeURIComponent(orderId)}`, { authenticated: true });
  return data;
}

export type OrderSummary = components["schemas"]["OrderSummary"];
export type OrderPage = { items: OrderSummary[]; nextCursor: string | null };

/**
 * One page of the signed-in customer's own orders, newest first (keyset pagination: pass the
 * previous page's nextCursor). The service returns only the caller's orders.
 */
export async function listOrders(cursor?: string | null, limit = 20): Promise<OrderPage> {
  const { data } = await request<OrderPage>(`${base()}${queryString({ limit, cursor })}`, { authenticated: true });
  return data;
}
