import type { AppConfig } from "../types/config";

// Public build-time configuration. Never put secrets in VITE_* variables.
// Services are reached only through this app's reverse proxy under /api/<service>/
// (ADR-0012); no component addresses a service host.
const apiBaseUrl = import.meta.env.VITE_API_BASE_URL ?? "/api";

export const appConfig: AppConfig = {
  apiBaseUrl,
  productApiUrl: import.meta.env.VITE_PRODUCT_API_URL ?? `${apiBaseUrl}/product`,
  pricingApiUrl: import.meta.env.VITE_PRICING_API_URL ?? `${apiBaseUrl}/pricing`,
  inventoryApiUrl: import.meta.env.VITE_INVENTORY_API_URL ?? `${apiBaseUrl}/inventory`,
  orderApiUrl: import.meta.env.VITE_ORDER_API_URL ?? `${apiBaseUrl}/order`,
  customerApiUrl: import.meta.env.VITE_CUSTOMER_API_URL ?? `${apiBaseUrl}/customer`,
  locale: import.meta.env.VITE_LOCALE ?? "tr-TR",
  // Keycloak is not behind the /api proxy: the browser must reach the issuer itself.
  oidcAuthority: import.meta.env.VITE_OIDC_AUTHORITY ?? "http://localhost:8180/realms/commerceflow",
  oidcClientId: import.meta.env.VITE_OIDC_CLIENT_ID ?? "storefront-web",
  orderPollIntervalMs: 2000,
  demoStore: import.meta.env.VITE_DEMO_STORE === "true",
};
