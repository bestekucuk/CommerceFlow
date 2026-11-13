import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import { AppShell } from "../components/AppShell";
import { CartPage } from "../features/cart/CartPage";
import { ProductDetailPage } from "../features/catalog/ProductDetailPage";
import { ProductListPage } from "../features/catalog/ProductListPage";
import { CheckoutPage } from "../features/checkout/CheckoutPage";
import { OrderStatusPage } from "../features/orders/OrderStatusPage";
import { createQueryClient } from "./queryClient";

export function AppRoutes() {
  return (
    <AppShell title="CommerceFlow Store">
      <Routes>
        <Route path="/" element={<ProductListPage />} />
        <Route path="/products/:productId" element={<ProductDetailPage />} />
        <Route path="/cart" element={<CartPage />} />
        <Route path="/checkout" element={<CheckoutPage />} />
        <Route path="/orders/:orderId" element={<OrderStatusPage />} />
        <Route path="*" element={<p>Page not found.</p>} />
      </Routes>
    </AppShell>
  );
}

export function App({ queryClient }: { queryClient?: QueryClient }) {
  const [client] = useState(() => queryClient ?? createQueryClient());
  return (
    <QueryClientProvider client={client}>
      <BrowserRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <AppRoutes />
      </BrowserRouter>
    </QueryClientProvider>
  );
}
