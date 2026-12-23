import { appConfig } from "../config";
import type { components } from "./generated/customer";
import { ApiError, request } from "./http";

// Types come from contracts/openapi/customer-service.v1.yaml (npm run api:generate).
// Every operation works on the signed-in customer only; there is no customer id in any URL.
export type Customer = components["schemas"]["Customer"];
export type SavedAddress = components["schemas"]["Address"];
export type AddressRequest = components["schemas"]["AddressRequest"];
export type ProfileRequest = components["schemas"]["ProfileRequest"];

/** Query key of the signed-in customer's profile (per subject, so one customer never sees another's data). */
export const customerKey = (sub: string | undefined) => ["customer", sub ?? null] as const;

const base = () => `${appConfig.customerApiUrl}/v1/customers/me`;

/** Creates the customer's record, or takes over a changed e-mail. Repeating it is harmless. */
export async function registerCustomer(): Promise<Customer> {
  const { data } = await request<Customer>(base(), { method: "POST", authenticated: true });
  return data;
}

export async function getCustomer(): Promise<Customer> {
  const { data } = await request<Customer>(base(), { authenticated: true });
  return data;
}

/** The profile; when the record does not exist yet (sign-in registration still running) it is created. */
export async function getOrRegisterCustomer(): Promise<Customer> {
  try {
    return await getCustomer();
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return registerCustomer();
    throw error;
  }
}

/** Replaces name and phone; null or a missing field clears it. */
export async function updateProfile(body: ProfileRequest): Promise<Customer> {
  const { data } = await request<Customer>(base(), { method: "PUT", authenticated: true, body });
  return data;
}

export async function addAddress(body: AddressRequest): Promise<SavedAddress> {
  const { data } = await request<SavedAddress>(`${base()}/addresses`, { method: "POST", authenticated: true, body });
  return data;
}

export async function replaceAddress(id: string, body: AddressRequest): Promise<SavedAddress> {
  const { data } = await request<SavedAddress>(`${base()}/addresses/${encodeURIComponent(id)}`, {
    method: "PUT",
    authenticated: true,
    body,
  });
  return data;
}

export async function removeAddress(id: string): Promise<void> {
  await request<void>(`${base()}/addresses/${encodeURIComponent(id)}`, { method: "DELETE", authenticated: true });
}
