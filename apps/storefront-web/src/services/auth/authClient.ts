import { ErrorResponse, InMemoryWebStorage, UserManager, WebStorageStateStore, type User } from "oidc-client-ts";
import { safeReturnTo } from "../../lib/returnTo";
import { appConfig } from "../config";

// Customer sign-in with OpenID Connect (ADR-0010): Authorization Code + PKCE against Keycloak.
// Passwords never reach this app; Keycloak shows the sign-in and registration forms.
// Tokens live in memory only (never localStorage); after a reload the session is restored
// with a silent sign-in against the Keycloak session cookie.

export type AuthUser = {
  sub: string;
  email: string | null;
  name: string;
  givenName: string | null;
  accessToken: string;
  /** Seconds since epoch. */
  expiresAt: number | null;
};

export type SignInOptions = {
  /** In-app path to return to after Keycloak redirects back. */
  returnTo: string;
  /** Open Keycloak's registration form instead of the sign-in form (prompt=create). */
  register?: boolean;
};

/** Seam between the React auth state and the OIDC library, so tests use a fake. */
export interface AuthClient {
  /** Restores an existing Keycloak session silently; null when nobody is signed in. Fails when that is unknown. */
  restore(): Promise<AuthUser | null>;
  /** Redirects the browser to Keycloak. */
  signIn(options: SignInOptions): Promise<void>;
  /** Handles /auth/callback: exchanges the code (PKCE) and returns where to go next. */
  completeSignIn(): Promise<{ user: AuthUser; returnTo: string }>;
  /** Handles /auth/silent inside the hidden iframe. */
  completeSilentSignIn(): Promise<void>;
  /** Ends the Keycloak session and returns to the store. */
  signOut(): Promise<void>;
  /** Called on token renewal (user) and expiry or sign-out (null). */
  onUserChange(listener: (user: AuthUser | null) => void): () => void;
}

export const AUTH_CALLBACK_PATH = "/auth/callback";
export const AUTH_SILENT_PATH = "/auth/silent";

export function toAuthUser(user: User): AuthUser {
  const profile = user.profile;
  const email = typeof profile.email === "string" ? profile.email : null;
  const name =
    (typeof profile.name === "string" && profile.name) ||
    (typeof profile.preferred_username === "string" && profile.preferred_username) ||
    email ||
    "Customer";
  return {
    sub: profile.sub,
    email,
    name,
    givenName: typeof profile.given_name === "string" ? profile.given_name : null,
    accessToken: user.access_token,
    expiresAt: user.expires_at ?? null,
  };
}

export function createOidcAuthClient(authority: string, clientId: string): AuthClient {
  const origin = window.location.origin;
  const manager = new UserManager({
    authority,
    client_id: clientId,
    redirect_uri: `${origin}${AUTH_CALLBACK_PATH}`,
    silent_redirect_uri: `${origin}${AUTH_SILENT_PATH}`,
    post_logout_redirect_uri: `${origin}/`,
    response_type: "code",
    scope: "openid profile email",
    userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    stateStore: new WebStorageStateStore({ store: window.sessionStorage }),
    automaticSilentRenew: true,
    monitorSession: false,
  });

  return {
    async restore() {
      try {
        const user = await manager.signinSilent();
        return user ? toAuthUser(user) : null;
      } catch (e) {
        // Keycloak's answer for "nobody is signed in"; anything else (timeout, outage) is unknown
        if (e instanceof ErrorResponse && ["login_required", "interaction_required"].includes(e.error ?? "")) return null;
        throw e;
      }
    },
    async signIn({ returnTo, register }) {
      await manager.signinRedirect({
        state: { returnTo: safeReturnTo(returnTo) },
        ...(register ? { prompt: "create" } : {}),
      });
    },
    async completeSignIn() {
      const user = await manager.signinRedirectCallback();
      const state = user.state as { returnTo?: unknown } | undefined;
      return { user: toAuthUser(user), returnTo: safeReturnTo(state?.returnTo) };
    },
    async completeSilentSignIn() {
      await manager.signinSilentCallback();
    },
    async signOut() {
      const user = await manager.getUser();
      await manager.removeUser();
      await manager.signoutRedirect(user?.id_token ? { id_token_hint: user.id_token } : undefined);
    },
    onUserChange(listener) {
      const loaded = (user: User) => listener(toAuthUser(user));
      const unloaded = () => listener(null);
      manager.events.addUserLoaded(loaded);
      manager.events.addUserUnloaded(unloaded);
      manager.events.addAccessTokenExpired(unloaded);
      manager.events.addUserSignedOut(unloaded);
      return () => {
        manager.events.removeUserLoaded(loaded);
        manager.events.removeUserUnloaded(unloaded);
        manager.events.removeAccessTokenExpired(unloaded);
        manager.events.removeUserSignedOut(unloaded);
      };
    },
  };
}

/** The configured client, or null when sign-in is turned off (VITE_OIDC_AUTHORITY=""). */
export function createDefaultAuthClient(): AuthClient | null {
  if (!appConfig.oidcAuthority) return null;
  return createOidcAuthClient(appConfig.oidcAuthority, appConfig.oidcClientId);
}
