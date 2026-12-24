import type { ReactNode } from "react";
import { Link, NavLink, useLocation } from "react-router-dom";
import { initialsOf, useAuth } from "../hooks/useAuth";
import { useCart } from "../hooks/useCart";
import { appConfig } from "../services/config";

type AppShellProps = {
  title: string;
  children: ReactNode;
};

export function AppShell({ title, children }: AppShellProps) {
  const cart = useCart();
  return (
    <>
      {appConfig.demoStore && (
        <p className="demo-notice" role="note">
          Demo store: no payment is taken and nothing is shipped. Please do not enter real personal data.
        </p>
      )}
      <header className="app-header">
        <div className="header-inner">
          <h1>
            <Link to="/" className="brand">
              <span className="brand-mark" aria-hidden="true">
                CF
              </span>
              {title}
            </Link>
          </h1>
          <nav aria-label="Main" className="main-nav">
            <NavLink to="/" end>
              Products
            </NavLink>
            <AccountLink />
            <NavLink to="/cart" className="cart-pill" aria-label={`Cart, ${cart.count} items`}>
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
                <path d="M6 7h12l-1 13H7L6 7Z" strokeLinejoin="round" />
                <path d="M9 7a3 3 0 0 1 6 0" />
              </svg>
              Cart
              <span className="cart-count">{cart.count}</span>
            </NavLink>
          </nav>
        </div>
      </header>
      <main>{children}</main>
      <footer className="app-footer">
        <Link to="/photo-credits">Photo credits</Link>
      </footer>
    </>
  );
}

function AccountLink() {
  const auth = useAuth();
  const location = useLocation();
  if (auth.status === "disabled") return null;
  if (auth.status === "authenticated" && auth.user) {
    return (
      <NavLink to="/account" className="account-link" aria-label={`Account of ${auth.user.name}`}>
        <span className="avatar" aria-hidden="true">
          {initialsOf(auth.user.name)}
        </span>
        <span className="account-name">{auth.user.givenName ?? auth.user.name}</span>
      </NavLink>
    );
  }
  const returnTo = location.pathname === "/account" ? "/" : `${location.pathname}${location.search}`;
  return (
    <NavLink to={`/account?returnTo=${encodeURIComponent(returnTo)}`} className="account-link" aria-busy={auth.status === "restoring"}>
      Sign in
    </NavLink>
  );
}
