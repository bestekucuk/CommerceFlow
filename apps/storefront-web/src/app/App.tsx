import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { AccountPage } from "../features/account/AccountPage";
import { AuthCallbackPage, SilentCallbackPage } from "../features/account/AuthCallbackPage";
import { CartPage } from "../features/cart/CartPage";
import { PhotoCreditsPage } from "../features/catalog/PhotoCreditsPage";
import { ProductDetailPage } from "../features/catalog/ProductDetailPage";
import { ProductListPage } from "../features/catalog/ProductListPage";
import { CheckoutPage } from "../features/checkout/CheckoutPage";
import { OrderHistoryPage } from "../features/orders/OrderHistoryPage";
import { OrderStatusPage } from "../features/orders/OrderStatusPage";
import { AuthProvider } from "../hooks/useAuth";
import { AUTH_CALLBACK_PATH, AUTH_SILENT_PATH, createDefaultAuthClient, type AuthClient } from "../services/auth/authClient";
import { createQueryClient } from "./queryClient";

export function AppRoutes() {
  return (
    <Routes>
      {/* Runs inside a hidden iframe: no page chrome. */}
      <Route path={AUTH_SILENT_PATH} element={<SilentCallbackPage />} />
      <Route
        path="*"
        element={
          <AppShell title="CommerceFlow Store">
            <Routes>
              <Route path="/" element={<ProductListPage />} />
              <Route path="/products/:productId" element={<ProductDetailPage />} />
              <Route path="/sellers/:seller" element={<ProductListPage />} />
              <Route path="/photo-credits" element={<PhotoCreditsPage />} />
              <Route path="/cart" element={<CartPage />} />
              <Route path="/checkout" element={<CheckoutPage />} />
              <Route path="/orders" element={<OrderHistoryPage />} />
              <Route path="/orders/:orderId" element={<OrderStatusPage />} />
              <Route path="/account" element={<AccountPage />} />
              <Route path={AUTH_CALLBACK_PATH} element={<AuthCallbackPage />} />
              <Route path="*" element={<p>Page not found.</p>} />
            </Routes>
          </AppShell>
        }
      />
    </Routes>
  );
}

type AppProps = {
  queryClient?: QueryClient;
  /** Injected in tests; null turns sign-in off. Defaults to the configured OIDC client. */
  authClient?: AuthClient | null;
};

export function App({ queryClient, authClient }: AppProps) {
  const [client] = useState(() => queryClient ?? createQueryClient());
  const [auth] = useState(() => (authClient === undefined ? createDefaultAuthClient() : authClient));
  return (
    <QueryClientProvider client={client}>
      <AuthProvider client={auth}>
        <BrowserRouter>
          <AppRoutes />
        </BrowserRouter>
      </AuthProvider>
    </QueryClientProvider>
  );
}
