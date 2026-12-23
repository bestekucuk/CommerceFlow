/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_API_BASE_URL?: string;
  readonly VITE_PRODUCT_API_URL?: string;
  readonly VITE_PRICING_API_URL?: string;
  readonly VITE_INVENTORY_API_URL?: string;
  readonly VITE_ORDER_API_URL?: string;
  readonly VITE_CUSTOMER_API_URL?: string;
  readonly VITE_LOCALE?: string;
  readonly VITE_OIDC_AUTHORITY?: string;
  readonly VITE_OIDC_CLIENT_ID?: string;
  readonly VITE_DEMO_STORE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
