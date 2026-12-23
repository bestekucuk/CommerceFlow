import type { ProxyOptions } from "vite";
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// Dev reverse proxy (ADR-0012): the browser only calls /api/<service>/..., the proxy
// strips the prefix and forwards to the service. Override targets with env variables.
const targets: Record<string, string> = {
  product: process.env.PRODUCT_API_TARGET ?? "http://localhost:8081",
  pricing: process.env.PRICING_API_TARGET ?? "http://localhost:8086",
  inventory: process.env.INVENTORY_API_TARGET ?? "http://localhost:8083",
  order: process.env.ORDER_API_TARGET ?? "http://localhost:8082",
  customer: process.env.CUSTOMER_API_TARGET ?? "http://localhost:8085",
};

const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  Object.entries(targets).map(([name, target]) => [
    `/api/${name}/`,
    { target, changeOrigin: true, rewrite: (path: string) => path.replace(new RegExp(`^/api/${name}`), "") },
  ]),
);

export default defineConfig({
  plugins: [react()],
  server: { port: 5174, strictPort: true, proxy },
  preview: { port: 7174, strictPort: true, proxy },
  test: {
    environment: "jsdom",
    include: ["tests/unit/**/*.test.{ts,tsx}"],
    setupFiles: ["tests/setup.ts"],
    // The form tests need seconds on a busy machine. A test that times out keeps typing
    // and breaks the next one, so the limit is generous.
    testTimeout: 20_000,
  },
});
