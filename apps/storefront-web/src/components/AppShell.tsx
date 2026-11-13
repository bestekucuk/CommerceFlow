import type { ReactNode } from "react";
import { Link, NavLink } from "react-router-dom";
import { useCart } from "../hooks/useCart";

type AppShellProps = {
  title: string;
  children: ReactNode;
};

export function AppShell({ title, children }: AppShellProps) {
  const cart = useCart();
  return (
    <>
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
    </>
  );
}
