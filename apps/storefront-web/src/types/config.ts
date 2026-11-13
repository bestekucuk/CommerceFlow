export type AppConfig = {
  /** Prefix of the app's own reverse proxy (Vite dev proxy, nginx in the image). */
  apiBaseUrl: string;
  productApiUrl: string;
  pricingApiUrl: string;
  inventoryApiUrl: string;
  orderApiUrl: string;
  /** BCP 47 locale used for display formatting only. */
  locale: string;
  /** How often the order status page polls while the order is PENDING. */
  orderPollIntervalMs: number;
};
