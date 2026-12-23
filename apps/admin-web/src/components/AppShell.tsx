import type { ReactNode } from "react";
import { NavLink } from "react-router-dom";
import { useStaff } from "../hooks/useStaff";

type AppShellProps = {
  title: string;
  children: ReactNode;
};

const BoxIcon = () => (
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
    <path d="M21 8 12 3 3 8v8l9 5 9-5V8Z" strokeLinejoin="round" />
    <path d="m3 8 9 5 9-5M12 13v8" strokeLinejoin="round" />
  </svg>
);

const PlusIcon = () => (
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
    <rect x="3" y="3" width="18" height="18" rx="5" />
    <path d="M12 8v8M8 12h8" strokeLinecap="round" />
  </svg>
);

const ReceiptIcon = () => (
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
    <path d="M6 3h12v18l-3-2-3 2-3-2-3 2V3Z" strokeLinejoin="round" />
    <path d="M9 8h6M9 12h6" strokeLinecap="round" />
  </svg>
);

export function AppShell({ title, children }: AppShellProps) {
  const { user, can, signOut } = useStaff();
  return (
    <div className="layout">
      <aside className="sidebar">
        <div className="brand">
          <div className="brand-mark" aria-hidden="true">
            CF
          </div>
          <h1>
            {title}
            <span aria-hidden="true">Back office</span>
          </h1>
        </div>
        <nav aria-label="Main" className="side-nav">
          <span className="nav-label">Catalog</span>
          <NavLink to="/products" end>
            <BoxIcon />
            Products
          </NavLink>
          {can("catalog-admin") && (
            <NavLink to="/products/new">
              <PlusIcon />
              New product
            </NavLink>
          )}
          {can("order-admin") && (
            <>
              <span className="nav-label">Sales</span>
              <NavLink to="/orders">
                <ReceiptIcon />
                Orders
              </NavLink>
            </>
          )}
        </nav>
        <div className="sidebar-foot">
          <strong>{user?.name}</strong>
          {user?.email}
          <button type="button" className="secondary" onClick={() => void signOut()}>
            Sign out
          </button>
        </div>
      </aside>
      <main className="content">{children}</main>
    </div>
  );
}
