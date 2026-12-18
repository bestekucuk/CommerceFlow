import { useEffect, useState, type ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useStaff } from "../../hooks/useStaff";
import type { StaffRole } from "../../services/auth/staffAuth";

function Centered({ title, children }: { title: string; children: ReactNode }) {
  return (
    <main className="sign-in">
      <section className="card" aria-labelledby="auth-heading">
        <div className="brand-mark" aria-hidden="true">
          CF
        </div>
        <h1 id="auth-heading">{title}</h1>
        {children}
      </section>
    </main>
  );
}

/** Shows the back office only to signed-in staff. The services enforce the same rules. */
export function StaffOnly({ children }: { children: ReactNode }) {
  const staff = useStaff();
  const location = useLocation();

  if (staff.user === undefined) {
    return (
      <Centered title="CommerceFlow Admin">
        <p role="status" className="muted">
          Checking your session…
        </p>
      </Centered>
    );
  }
  if (staff.user === null) {
    return (
      <Centered title="CommerceFlow Admin">
        <p className="muted">Sign in with your staff account.</p>
        {staff.error && (
          <p role="alert" className="alert alert-error">
            {staff.error}
          </p>
        )}
        <button type="button" onClick={() => void staff.signIn(location.pathname + location.search)}>
          Sign in
        </button>
      </Centered>
    );
  }
  if (staff.user.roles.length === 0) {
    return (
      <Centered title="No access">
        <p>
          <strong>{staff.user.email ?? staff.user.name}</strong> is not a staff account.
        </p>
        <button type="button" onClick={() => void staff.signOut()}>
          Sign out and use another account
        </button>
      </Centered>
    );
  }
  return <>{children}</>;
}

/** For a whole page that is useless without the role. */
export function RequireRole({ role, children }: { role: StaffRole; children: ReactNode }) {
  if (useStaff().can(role)) return <>{children}</>;
  return (
    <div role="alert" className="alert alert-warning">
      This page needs the role <code>{role}</code>. <Link to="/products">Back to products</Link>
    </div>
  );
}

/** Keycloak redirects here with ?code=...&state=... (or ?error=...). */
export function SignInCallbackPage() {
  const { completeSignIn } = useStaff();
  const navigate = useNavigate();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let active = true;
    completeSignIn().then(
      (returnTo) => active && navigate(returnTo, { replace: true }),
      () => active && setFailed(true),
    );
    return () => {
      active = false;
    };
    // once per page load: the code cannot be used twice
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return (
    <Centered title={failed ? "Sign-in not completed" : "Signing you in…"}>
      {failed ? (
        <>
          <p role="alert" className="alert alert-error">
            The sign-in was cancelled or has expired.
          </p>
          <Link to="/" className="button">
            Try again
          </Link>
        </>
      ) : (
        <p role="status" className="muted">
          One moment.
        </p>
      )}
    </Centered>
  );
}

/** Runs inside the hidden iframe of a silent sign-in. */
export function SilentCallbackPage() {
  const { completeSilentSignIn } = useStaff();
  useEffect(() => {
    void completeSilentSignIn().catch(() => undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return null;
}
