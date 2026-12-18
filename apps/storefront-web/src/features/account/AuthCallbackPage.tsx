import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useAuth } from "../../hooks/useAuth";
import type { AuthClient, AuthUser } from "../../services/auth/authClient";

// The code may be exchanged only once; React StrictMode runs effects twice in development.
let pending: { key: string; result: Promise<{ user: AuthUser; returnTo: string }> } | null = null;

function completeOnce(client: AuthClient): Promise<{ user: AuthUser; returnTo: string }> {
  const key = window.location.search;
  if (!pending || pending.key !== key) pending = { key, result: client.completeSignIn() };
  return pending.result;
}

/** Keycloak redirects here with ?code=...&state=... (or ?error=...). */
export function AuthCallbackPage() {
  const { client, setUser } = useAuth();
  const navigate = useNavigate();
  const [failure, setFailure] = useState<string | null>(null);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const providerError = params.get("error");
    if (providerError) {
      setFailure(
        providerError === "access_denied"
          ? "Sign-in was cancelled."
          : `Sign-in did not complete (${providerError}). Please try again.`,
      );
      return;
    }
    if (!client) {
      setFailure("Accounts are not enabled in this environment.");
      return;
    }
    let active = true;
    completeOnce(client)
      .then(({ user, returnTo }) => {
        if (!active) return;
        pending = null; // do not keep the token beyond the auth state
        setUser(user);
        navigate(returnTo, { replace: true });
      })
      .catch(() => {
        if (active) setFailure("Your sign-in link has expired or was already used. Please sign in again.");
      });
    return () => {
      active = false;
    };
  }, [client, navigate, setUser]);

  return (
    <section className="panel auth-status" aria-labelledby="callback-heading">
      {failure ? (
        <>
          <h2 id="callback-heading">Sign-in not completed</h2>
          <p role="alert" className="alert alert-error">
            {failure}
          </p>
          <div className="row" style={{ justifyContent: "center" }}>
            <Link to="/account" className="button">
              Back to sign in
            </Link>
            <Link to="/" className="button secondary">
              Continue shopping
            </Link>
          </div>
        </>
      ) : (
        <>
          <div className="spinner" aria-hidden="true" />
          <h2 id="callback-heading">Signing you in…</h2>
          <p role="status" className="muted">
            One moment, we are finishing your sign-in.
          </p>
        </>
      )}
    </section>
  );
}

/** Rendered inside the hidden iframe of a silent sign-in or token renewal. */
export function SilentCallbackPage() {
  const { client } = useAuth();
  useEffect(() => {
    void client?.completeSilentSignIn().catch(() => undefined);
  }, [client]);
  return null;
}
