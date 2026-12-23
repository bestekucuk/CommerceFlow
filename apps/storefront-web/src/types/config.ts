export type AppConfig = {
  /** Prefix of the app's own reverse proxy (Vite dev proxy, nginx in the image). */
  apiBaseUrl: string;
  productApiUrl: string;
  pricingApiUrl: string;
  inventoryApiUrl: string;
  orderApiUrl: string;
  customerApiUrl: string;
  /** BCP 47 locale used for display formatting only. */
  locale: string;
  /** OpenID Connect issuer (Keycloak realm URL); empty turns customer sign-in off. */
  oidcAuthority: string;
  /** Public OIDC client of this app (Authorization Code + PKCE). */
  oidcClientId: string;
  /** How often the order status page polls while the order is PENDING. */
  orderPollIntervalMs: number;
  /** Public demo: every page says that nothing is charged or shipped. */
  demoStore: boolean;
};
