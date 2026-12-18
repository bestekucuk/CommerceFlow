import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { setAccessTokenProvider } from "../services/api/http";
import { CALLBACK_PATH, SILENT_PATH, type StaffAuth, type StaffRole, type StaffUser } from "../services/auth/staffAuth";

type StaffState = {
  /** undefined while the session is being restored, null when nobody is signed in. */
  user: StaffUser | null | undefined;
  error: string | null;
  can: (role: StaffRole) => boolean;
  signIn: (returnTo: string) => Promise<void>;
  /** Finishes the redirect from Keycloak; returns where to go next. */
  completeSignIn: () => Promise<string>;
  completeSilentSignIn: () => Promise<void>;
  signOut: () => Promise<void>;
};

const StaffContext = createContext<StaffState | null>(null);

export function StaffProvider({ auth, children }: { auth: StaffAuth; children: ReactNode }) {
  // Decided once: the callback page sets the user itself and must not be restored over.
  const [onAuthPage] = useState(() => [CALLBACK_PATH, SILENT_PATH].includes(window.location.pathname));
  const [user, setUserState] = useState<StaffUser | null | undefined>(onAuthPage ? null : undefined);
  const [error, setError] = useState<string | null>(null);
  const token = useRef<string | null>(null);
  // The code works once; React StrictMode runs effects twice in development.
  const completing = useRef<Promise<string> | null>(null);

  const setUser = useCallback((next: StaffUser | null) => {
    token.current = next?.accessToken ?? null;
    setUserState(next);
  }, []);

  useEffect(() => {
    setAccessTokenProvider(() => token.current);
    return () => setAccessTokenProvider(() => null);
  }, []);

  useEffect(() => {
    let active = true;
    const stop = auth.onChange((next) => active && setUser(next));
    if (!onAuthPage) void auth.restore().then((restored) => active && setUser(restored));
    return () => {
      active = false;
      stop();
    };
  }, [auth, onAuthPage, setUser]);

  const value = useMemo<StaffState>(
    () => ({
      user,
      error,
      can: (role) => user?.roles.includes(role) ?? false,
      async signIn(returnTo) {
        setError(null);
        try {
          await auth.signIn(returnTo);
        } catch {
          setError("Sign-in is not available: the identity provider could not be reached.");
        }
      },
      completeSignIn() {
        completing.current ??= auth.completeSignIn().then((result) => {
          setUser(result.user);
          return result.returnTo;
        });
        return completing.current;
      },
      completeSilentSignIn: () => auth.completeSilentSignIn(),
      async signOut() {
        setUser(null);
        setError(null);
        try {
          await auth.signOut();
        } catch {
          setError("The identity provider could not be reached, so a reload may sign you in again. On a shared computer, close the browser.");
        }
      },
    }),
    [auth, user, error, setUser],
  );
  return <StaffContext.Provider value={value}>{children}</StaffContext.Provider>;
}

export function useStaff(): StaffState {
  const state = useContext(StaffContext);
  if (!state) throw new Error("useStaff needs a StaffProvider");
  return state;
}
