import { Link, useSearchParams } from "react-router-dom";
import { initialsOf, useAuth } from "../../hooks/useAuth";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useCustomer } from "../../hooks/useCustomer";
import { safeReturnTo } from "../../lib/returnTo";
import { AddressBook } from "./AddressBook";
import { ProfileCard } from "./ProfileCard";

/** Sign-in / registration entry point and, once signed in, the customer's account. */
export function AccountPage() {
  const auth = useAuth();
  const [params] = useSearchParams();
  const returnTo = safeReturnTo(params.get("returnTo"));

  if (auth.status === "disabled") {
    return (
      <section className="panel auth-status" aria-labelledby="account-heading">
        <h2 id="account-heading">Account</h2>
        <p className="muted">Customer accounts are not enabled in this environment. You can check out as a guest.</p>
        <Link to="/" className="button">
          Continue shopping
        </Link>
      </section>
    );
  }

  if (auth.status === "restoring") {
    return (
      <section className="panel auth-status" aria-labelledby="account-heading">
        <div className="spinner" aria-hidden="true" />
        <h2 id="account-heading">Account</h2>
        <p role="status" className="muted">
          Checking your session…
        </p>
      </section>
    );
  }

  if (auth.status === "authenticated" && auth.user) {
    const user = auth.user;
    return (
      <section aria-labelledby="account-heading" className="account">
        <div className="panel profile-card">
          <div className="avatar avatar-lg" aria-hidden="true">
            {initialsOf(user.name)}
          </div>
          <div>
            <p className="eyebrow-dark">Signed in</p>
            <h2 id="account-heading">Hello, {user.givenName ?? user.name}</h2>
            {user.email && <p className="muted">{user.email}</p>}
          </div>
          <button type="button" className="secondary" onClick={() => void auth.signOut()}>
            Sign out
          </button>
        </div>
        <div className="account-grid">
          <CustomerSections key={user.sub} sub={user.sub} name={user.name} email={user.email} />
          <div className="panel">
            <h3>Orders</h3>
            <p className="muted small">See the orders you placed while signed in and follow their status.</p>
            <Link to="/orders" className="button">
              Your orders
            </Link>{" "}
            <Link to="/" className="button secondary">
              Continue shopping
            </Link>
          </div>
        </div>
      </section>
    );
  }

  return (
    <section aria-labelledby="account-heading" className="auth">
      <div className="auth-intro">
        <h2 id="account-heading">Welcome to CommerceFlow</h2>
        <p className="muted">Sign in to check out faster, or create a free account. No account? Guest checkout works too.</p>
      </div>
      {auth.error && (
        <p role="alert" className="alert alert-error">
          {auth.error}
        </p>
      )}
      <div className="auth-grid">
        <div className="panel auth-card">
          <div className="auth-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
              <circle cx="12" cy="8" r="4" />
              <path d="M4 21a8 8 0 0 1 16 0" />
            </svg>
          </div>
          <h3>I have an account</h3>
          <p className="muted small">Welcome back. Sign in with your e-mail and password.</p>
          <button type="button" className="block" onClick={() => void auth.signIn(returnTo)}>
            Sign in
          </button>
        </div>
        <div className="panel auth-card auth-card-accent">
          <div className="auth-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
              <circle cx="10" cy="8" r="4" />
              <path d="M2 21a8 8 0 0 1 13.5-5.8M19 14v6M16 17h6" />
            </svg>
          </div>
          <h3>I am new here</h3>
          <ul className="benefits">
            <li>Your details are filled in at checkout</li>
            <li>One place for your orders and addresses</li>
            <li>Free, takes under a minute</li>
          </ul>
          <button type="button" className="accent block" onClick={() => void auth.register(returnTo)}>
            Create account
          </button>
        </div>
      </div>
      <p className="auth-foot">
        <Link to={returnTo === "/" ? "/" : returnTo}>Continue as a guest</Link>
        <span aria-hidden="true"> · </span>
        <span className="muted small">You will be taken to our secure sign-in page and brought back here.</span>
      </p>
    </section>
  );
}

/** Profile and address book from customer-service; the account page still works when it is down. */
function CustomerSections({ sub, name, email }: { sub: string; name: string; email: string | null }) {
  const customer = useCustomer();
  if (customer.data) {
    return (
      <>
        {customer.isRefetchError && (
          <div className="panel">
            <ProblemAlert error={customer.error} context="Your details could not be refreshed, so they may be out of date." />
            <button type="button" className="secondary" onClick={() => void customer.refetch()}>
              Try again
            </button>
          </div>
        )}
        <ProfileCard customer={customer.data} sub={sub} />
        <AddressBook customer={customer.data} sub={sub} />
      </>
    );
  }
  return (
    <div className="panel">
      <h3>Your details</h3>
      {customer.isPending ? (
        <p role="status" className="muted">
          Loading your details and addresses…
        </p>
      ) : (
        <>
          <ProblemAlert error={customer.error} context="Your details and addresses could not be loaded." />
          <button type="button" className="secondary" onClick={() => void customer.refetch()}>
            Try again
          </button>
        </>
      )}
      <dl className="details">
        <div>
          <dt>Name</dt>
          <dd>{name}</dd>
        </div>
        <div>
          <dt>E-mail</dt>
          <dd>{email ?? "—"}</dd>
        </div>
      </dl>
    </div>
  );
}
