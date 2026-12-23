export type AppConfig = {
  /** Prefix of the app's own reverse proxy (Vite dev proxy, nginx in the image). */
  apiBaseUrl: string;
  productApiUrl: string;
  pricingApiUrl: string;
  inventoryApiUrl: string;
  orderApiUrl: string;
  /** OIDC issuer (Keycloak realm) that signs staff in. */
  oidcAuthority: string;
  oidcClientId: string;
  /** BCP 47 locale used for display formatting only. */
  locale: string;
};
