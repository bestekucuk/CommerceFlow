import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { RequireRole, SignInCallbackPage, SilentCallbackPage, StaffOnly } from "../features/auth/AuthPages";
import { OrderDetailPage } from "../features/orders/OrderDetailPage";
import { OrderListPage } from "../features/orders/OrderListPage";
import { CreateProductPage } from "../features/products/CreateProductPage";
import { ProductDetailPage } from "../features/products/ProductDetailPage";
import { ProductListPage } from "../features/products/ProductListPage";
import { StaffProvider } from "../hooks/useStaff";
import { CALLBACK_PATH, SILENT_PATH, createStaffAuth, type StaffAuth } from "../services/auth/staffAuth";
import { createQueryClient } from "./queryClient";

export function AppRoutes() {
  return (
    <Routes>
      <Route path={SILENT_PATH} element={<SilentCallbackPage />} />
      <Route path={CALLBACK_PATH} element={<SignInCallbackPage />} />
      <Route
        path="*"
        element={
          <StaffOnly>
            <AppShell title="CommerceFlow Admin">
              <Routes>
                <Route path="/" element={<Navigate to="/products" replace />} />
                <Route path="/products" element={<ProductListPage />} />
                <Route
                  path="/products/new"
                  element={
                    <RequireRole role="catalog-admin">
                      <CreateProductPage />
                    </RequireRole>
                  }
                />
                <Route path="/products/:productId" element={<ProductDetailPage />} />
                <Route
                  path="/orders"
                  element={
                    <RequireRole role="order-admin">
                      <OrderListPage />
                    </RequireRole>
                  }
                />
                <Route
                  path="/orders/:orderId"
                  element={
                    <RequireRole role="order-admin">
                      <OrderDetailPage />
                    </RequireRole>
                  }
                />
                <Route path="*" element={<p>Page not found.</p>} />
              </Routes>
            </AppShell>
          </StaffOnly>
        }
      />
    </Routes>
  );
}

/** `auth` is injected in tests. */
export function App({ queryClient, auth }: { queryClient?: QueryClient; auth?: StaffAuth }) {
  const [staffAuth] = useState(() => auth ?? createStaffAuth());
  const [client] = useState(() => queryClient ?? createQueryClient());
  return (
    <QueryClientProvider client={client}>
      <StaffProvider auth={staffAuth}>
        <BrowserRouter>
          <AppRoutes />
        </BrowserRouter>
      </StaffProvider>
    </QueryClientProvider>
  );
}
