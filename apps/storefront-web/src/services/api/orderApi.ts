// =====================================================================================
// TODO(order-service contract): ASSUMED API. order-service has no OpenAPI contract yet
// (contracts/openapi/order-service.v1.yaml is missing). Every order call in this app goes
// through this module, so only this file changes when the real contract lands:
// generate types from the spec, replace the hand-written types below with
// components["schemas"][...] and adjust paths and field names.
//
// Assumed endpoints (behind the proxy prefix /api/order):
//   POST /v1/orders            header Idempotency-Key
//                              body   { quoteId, email, shippingAddress }
//                              201 or 202 -> { orderId, status }
//   GET  /v1/orders/{orderId}  200 -> Order (below)
// =====================================================================================
import type { Money } from "../../lib/money";
import { appConfig } from "../config";
import { request } from "./http";

/** TODO(order-service contract): assumed field names. */
export type ShippingAddress = {
  fullName: string;
  line1: string;
  line2: string | null;
  city: string;
  postalCode: string;
  /** ISO 3166-1 alpha-2, e.g. "TR". */
  countryCode: string;
};

/** TODO(order-service contract): assumed status values of the order saga (ADR-0009). */
export type OrderStatus = "PENDING" | "CONFIRMED" | "REJECTED";

export type CreateOrderResponse = {
  orderId: string;
  status: OrderStatus;
};

/** TODO(order-service contract): assumed line shape (mirrors the quote lines). */
export type OrderLine = {
  sku: string;
  quantity: number;
  unitPrice: Money;
  lineTotal: Money;
};

export type Order = {
  orderId: string;
  status: OrderStatus;
  lines: OrderLine[];
  total: Money;
  rejectionReason?: string | null;
};

export function isTerminal(status: OrderStatus | undefined): boolean {
  return status === "CONFIRMED" || status === "REJECTED";
}

const base = () => `${appConfig.orderApiUrl}/v1/orders`;

/**
 * Places a guest order against a pricing quote. Send the same idempotencyKey when retrying
 * the same checkout attempt so a retry never creates a second order.
 */
export async function createOrder(
  quoteId: string,
  email: string,
  shippingAddress: ShippingAddress,
  idempotencyKey: string,
): Promise<CreateOrderResponse> {
  const { data } = await request<CreateOrderResponse>(base(), {
    method: "POST",
    headers: { "Idempotency-Key": idempotencyKey },
    body: { quoteId, email, shippingAddress },
  });
  return data;
}

export async function getOrder(orderId: string): Promise<Order> {
  const { data } = await request<Order>(`${base()}/${encodeURIComponent(orderId)}`);
  return data;
}
