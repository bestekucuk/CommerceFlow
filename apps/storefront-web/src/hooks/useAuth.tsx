import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { customerKey, registerCustomer } from "../services/api/customerApi";
import { setAccessTokenProvider } from "../services/api/http";
import { AUTH_CALLBACK_PATH, AUTH_SILENT_PATH, type AuthClient, type AuthUser } from "../services/auth/authClient";

export type AuthStatus = "disabled" | "restoring" | "anonymous" | "authenticated";

export type AuthState = {
  status: AuthStatus;
  user: AuthUser | null;
  /**
   * The session expired, or could not be restored, without the customer signing out. Orders
   * must not silently become guest orders: ask to sign in or to go on as a guest.
   */
  sessionLost: boolean;
  continueAsGuest: () => void;
  /** Set when Keycloak could not be reached for a sign-in redirect. */
  error: string | null;
  signIn: (returnTo?: string) => Promise<void>;
  register: (returnTo?: string) => Promise<void>;
  signOut: () => Promise<void>;
  /** Used by the callback page once the code exchange succeeded. */
  setUser: (user: AuthUser) => void;
  client: AuthClient | null;
};

const disabledState: AuthState = {
  status: "disabled",
  user: null,
  sessionLost: false,
  continueAsGuest: () => undefined,
  error: null,
  signIn: async () => undefined,
  register: async () => undefined,
  signOut: async () => undefined,
  setUser: () => undefined,
  client: null,
};

const AuthContext = createContext<AuthState>(disabledState);

const UNAVAILABLE =
  "Sign-in is not available right now (the identity provider could not be reached). You can still check out as a guest.";

const SIGN_OUT_INCOMPLETE =
  "You are signed out on this page, but the identity provider could not be reached, so you may be signed in again after a reload. On a shared computer, close the browser.";

export function AuthProvider({ client, children }: { client: AuthClient | null; children: ReactNode }) {
  // Decided once: after the callback navigates on, the fresh session must not be restored again
  // (a failing silent sign-in would sign the customer out right after signing in).
  const [onAuthPage] = useState(
    () => window.location.pathname === AUTH_CALLBACK_PATH || window.location.pathname === AUTH_SILENT_PATH,
  );
  const [user, setUserState] = useState<AuthUser | null>(null);
  const [status, setStatus] = useState<AuthStatus>(client ? (onAuthPage ? "anonymous" : "restoring") : "disabled");
  const [error, setError] = useState<string | null>(null);
  const [sessionLost, setSessionLost] = useState(false);
  const tokenRef = useRef<string | null>(null);
  const queryClient = useQueryClient();

  const setUser = useCallback((next: AuthUser | null, lost = false) => {
    setSessionLost(lost);
    tokenRef.current = next?.accessToken ?? null;
    setUserState(next);
    setStatus(next ? "authenticated" : "anonymous");
  }, []);

  useEffect(() => {
    setAccessTokenProvider(() => tokenRef.current);
    return () => setAccessTokenProvider(() => null);
  }, []);

  useEffect(() => {
    if (!client) return undefined;
    let active = true;
    const unsubscribe = client.onUserChange((next) => {
      if (!active) return;
      if (next) setUser(next);
      else if (tokenRef.current) setUser(null, true); // signing out clears the token first
    });
    if (!onAuthPage) {
      client.restore().then(
        (restored) => active && setUser(restored),
        () => active && setUser(null, true),
      );
    }
    return () => {
      active = false;
      unsubscribe();
    };
  }, [client, onAuthPage, setUser]);

  // Make sure customer-service knows the customer: once per signed-in customer (sub), in the
  // background. A failure (service down, no customer role) must never affect sign-in, browsing or
  // checkout, so it is swallowed; the account page registers again when it needs the record.
  const registeredSub = useRef<string | null>(null);
  const sub = user?.sub ?? null;
  useEffect(() => {
    if (!sub) return undefined;
    // Leaving this customer (sign-out, expiry, account switch): forget everything loaded for them.
    const forget = () => {
      for (const key of ["customer", "orders", "order"]) queryClient.removeQueries({ queryKey: [key] });
    };
    if (registeredSub.current !== sub) {
      registeredSub.current = sub;
      // A changed e-mail is taken over by the registration: reload a profile that is shown already.
      // A profile request still running may have read the old e-mail: stop it, then load again.
      registerCustomer()
        .then(async () => {
          await queryClient.cancelQueries({ queryKey: customerKey(sub) });
          await queryClient.invalidateQueries({ queryKey: customerKey(sub) });
        })
        .catch(() => undefined);
    }
    return () => {
      registeredSub.current = null;
      forget();
    };
  }, [sub, queryClient]);

  const redirect = useCallback(
    async (register: boolean, returnTo?: string) => {
      if (!client) return;
      setError(null);
      try {
        await client.signIn({ returnTo: returnTo ?? currentPath(), register });
      } catch {
        setError(UNAVAILABLE);
      }
    },
    [client],
  );

  const value = useMemo<AuthState>(
    () =>
      client
        ? {
            status,
            user,
            sessionLost,
            continueAsGuest: () => setSessionLost(false),
            error,
            signIn: (returnTo) => redirect(false, returnTo),
            register: (returnTo) => redirect(true, returnTo),
            signOut: async () => {
              setUser(null);
              setError(null);
              try {
                await client.signOut();
              } catch {
                setError(SIGN_OUT_INCOMPLETE);
              }
            },
            setUser: (next) => setUser(next),
            client,
          }
        : disabledState,
    [client, status, user, sessionLost, error, redirect, setUser],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

function currentPath(): string {
  return `${window.location.pathname}${window.location.search}`;
}

export function useAuth(): AuthState {
  return useContext(AuthContext);
}

export function initialsOf(name: string): string {
  return (
    name
      .trim()
      .split(/\s+/)
      .slice(0, 2)
      .map((part) => part[0]?.toUpperCase() ?? "")
      .join("") || "?"
  );
}
