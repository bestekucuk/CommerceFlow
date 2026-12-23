import { InMemoryWebStorage, UserManager, WebStorageStateStore, type User } from "oidc-client-ts";
import { appConfig } from "../config";

// Staff sign-in (ADR-0015): Authorization Code + PKCE against Keycloak, tokens in memory only.
// Interim until the admin BFF (CF-024) keeps the tokens out of the browser (ADR-0010).

export const STAFF_ROLES = ["catalog-admin", "pricing-admin", "inventory-admin", "order-admin"] as const;
export type StaffRole = (typeof STAFF_ROLES)[number];

export type StaffUser = {
  name: string;
  email: string | null;
  /** Decides only what the page offers; every service checks the token itself. */
  roles: readonly StaffRole[];
  accessToken: string;
};

/** Seam between React and the OIDC library, so tests use a fake. */
export interface StaffAuth {
  restore(): Promise<StaffUser | null>;
  signIn(returnTo: string): Promise<void>;
  completeSignIn(): Promise<{ user: StaffUser; returnTo: string }>;
  completeSilentSignIn(): Promise<void>;
  signOut(): Promise<void>;
  /** Called after a token renewal (user) and when the session ends (null). */
  onChange(listener: (user: StaffUser | null) => void): () => void;
}

export const CALLBACK_PATH = "/auth/callback";
export const SILENT_PATH = "/auth/silent";

/** Path inside this app, or "/". Parsed like the browser does: "/\\host" is another host. */
export function inAppPath(value: unknown): string {
  if (typeof value !== "string" || !value.startsWith("/")) return "/";
  try {
    const url = new URL(value, window.location.origin);
    const inside = url.origin === window.location.origin && !url.pathname.startsWith("//");
    return inside ? url.pathname + url.search + url.hash : "/";
  } catch {
    return "/";
  }
}

/** Staff roles in the access token (`realm_access.roles`); none when it cannot be read. */
export function rolesOf(accessToken: string): StaffRole[] {
  try {
    const payload = (accessToken.split(".")[1] ?? "").replace(/-/g, "+").replace(/_/g, "/");
    const claims = JSON.parse(atob(payload)) as { realm_access?: { roles?: unknown } };
    const roles = claims.realm_access?.roles;
    return Array.isArray(roles) ? STAFF_ROLES.filter((role) => roles.includes(role)) : [];
  } catch {
    return [];
  }
}

function toStaffUser({ profile, access_token }: User): StaffUser {
  return {
    name: profile.name ?? profile.preferred_username ?? profile.email ?? "Staff",
    email: profile.email ?? null,
    roles: rolesOf(access_token),
    accessToken: access_token,
  };
}

export function createStaffAuth(authority = appConfig.oidcAuthority, clientId = appConfig.oidcClientId): StaffAuth {
  const { origin } = window.location;
  const manager = new UserManager({
    authority,
    client_id: clientId,
    redirect_uri: origin + CALLBACK_PATH,
    silent_redirect_uri: origin + SILENT_PATH,
    post_logout_redirect_uri: `${origin}/`,
    response_type: "code",
    scope: "openid profile email",
    userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    stateStore: new WebStorageStateStore({ store: window.sessionStorage }),
    automaticSilentRenew: true,
  });

  return {
    restore: () =>
      manager.signinSilent().then(
        (user) => (user ? toStaffUser(user) : null),
        () => null, // nobody signed in, or Keycloak unreachable
      ),
    signIn: (returnTo) => manager.signinRedirect({ state: { returnTo: inAppPath(returnTo) } }),
    async completeSignIn() {
      const user = await manager.signinRedirectCallback();
      return { user: toStaffUser(user), returnTo: inAppPath((user.state as { returnTo?: unknown } | undefined)?.returnTo) };
    },
    completeSilentSignIn: () => manager.signinSilentCallback(),
    async signOut() {
      const idToken = (await manager.getUser())?.id_token;
      await manager.removeUser();
      await manager.signoutRedirect(idToken ? { id_token_hint: idToken } : undefined);
    },
    onChange(listener) {
      const { events } = manager;
      const renewed = (user: User) => listener(toStaffUser(user));
      const ended = () => listener(null);
      events.addUserLoaded(renewed);
      events.addUserUnloaded(ended);
      events.addAccessTokenExpired(ended);
      return () => {
        events.removeUserLoaded(renewed);
        events.removeUserUnloaded(ended);
        events.removeAccessTokenExpired(ended);
      };
    },
  };
}
