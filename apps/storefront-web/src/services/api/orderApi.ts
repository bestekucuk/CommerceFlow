import { appConfig } from "../config";
import type { components } from "./generated/order";
import { queryString, request } from "./http";

// Types come from contracts/openapi/order-service.v1.yaml (npm run api:generate).
export type Order = components["schemas"]["Order"];
export type OrderStatus = Order["status"];
export type OrderLine = components["schemas"]["OrderLine"];
export type ShippingAddress = components["schemas"]["Address"];
type CreateOrderRequest = components["schemas"]["CreateOrderRequest"];

/**
 * Whether the saga is over; PENDING means it still runs. A CONFIRMED order can still become
 * CANCELLED, so see also isAwaitingCancellation and isAwaitingRefund.
 */
export function isTerminal(status: OrderStatus | undefined): boolean {
  return status === "CONFIRMED" || status === "REJECTED" || status === "CANCELLED";
}

/** A cancellation was asked for and shipping has not decided yet. */
export function isAwaitingCancellation(order: Order | undefined): boolean {
  return order?.status === "CONFIRMED" && order.cancellation?.status === "REQUESTED";
}

/** Cancelled, but the refund is not reported as done. */
export function isAwaitingRefund(order: Order | undefined): boolean {
  return order?.status === "CANCELLED" && !order.cancellation?.refundedAt;
}

/** A hint for showing the cancel button; order-service decides. */
export function isCancellable(order: Order): boolean {
  return order.status === "CONFIRMED" && !order.cancellation && (order.shipment?.status ?? "CREATED") === "CREATED";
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

/**
 * Asks to cancel a confirmed order (202, asynchronous: poll the order). A repeat is harmless,
 * an order has at most one cancellation.
 */
export async function cancelOrder(orderId: string): Promise<Order> {
  const { data } = await request<Order>(`${base()}/${encodeURIComponent(orderId)}/cancellation`, {
    method: "POST",
    authenticated: true,
  });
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
