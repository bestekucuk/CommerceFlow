import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { vi } from "vitest";
import { AuthProvider } from "../../src/hooks/useAuth";
import type { AuthClient, AuthUser } from "../../src/services/auth/authClient";

export type RecordedCall = {
  method: string;
  url: string;
  headers: Record<string, string>;
  body: unknown;
};

type Reply = { status: number; body?: unknown; headers?: Record<string, string> };
type Handler = (call: RecordedCall) => Reply | undefined;

/**
 * Replaces global fetch. Each handler is tried in order; the first one returning a reply wins.
 * Unmatched requests answer 599 so a test fails loudly.
 */
export function mockFetch(...handlers: Handler[]) {
  const calls: RecordedCall[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers: Record<string, string> = {};
    new Headers(init?.headers).forEach((value, key) => {
      headers[key] = value;
    });
    const call: RecordedCall = {
      method: init?.method ?? "GET",
      url: typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
      headers,
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
    };
    calls.push(call);
    for (const handler of handlers) {
      const reply = handler(call);
      if (reply) {
        const isProblem = reply.status >= 400;
        return new Response(reply.body === undefined ? null : JSON.stringify(reply.body), {
          status: reply.status,
          headers: { "Content-Type": isProblem ? "application/problem+json" : "application/json", ...reply.headers },
        });
      }
    }
    return new Response(JSON.stringify({ title: `Unmatched ${call.method} ${call.url}` }), { status: 599 });
  });
  vi.stubGlobal("fetch", fn);
  return { calls, fn };
}

/** Matches method + exact path (query string included when given). */
export function on(method: string, path: string, reply: Reply | ((call: RecordedCall) => Reply)): Handler {
  return (call) => {
    if (call.method !== method) return undefined;
    const callPath = path.includes("?") ? call.url : call.url.split("?")[0];
    if (callPath !== path) return undefined;
    return typeof reply === "function" ? reply(call) : reply;
  };
}

/** Like `on`, but answers with the replies in order, repeating the last one. */
export function sequence(method: string, path: string, replies: Reply[]): Handler {
  let index = 0;
  return on(method, path, () => {
    const reply = replies[Math.min(index, replies.length - 1)];
    index += 1;
    if (!reply) throw new Error("sequence needs at least one reply");
    return reply;
  });
}

export function renderWithProviders(
  ui: ReactElement,
  { route = "/", path = "*", authClient = null }: { route?: string; path?: string; authClient?: AuthClient | null } = {},
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <AuthProvider client={authClient}>
      <MemoryRouter initialEntries={[route]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <Routes>
          <Route path={path} element={ui} />
          <Route path="*" element={<LocationProbe />} />
        </Routes>
      </MemoryRouter>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

export const customer: AuthUser = {
  sub: "u-1",
  email: "ayse@example.com",
  name: "Ayşe Yılmaz",
  givenName: "Ayşe",
  accessToken: "token-1",
  expiresAt: null,
};

/** In-memory AuthClient; `session` is the user a silent sign-in restores. */
export function fakeAuthClient(session: AuthUser | null = null) {
  const listeners = new Set<(user: AuthUser | null) => void>();
  return {
    restore: vi.fn(async () => session),
    signIn: vi.fn(async (_options: { returnTo: string; register?: boolean }) => undefined),
    completeSignIn: vi.fn(async () => ({ user: customer, returnTo: "/checkout" })),
    completeSilentSignIn: vi.fn(async () => undefined),
    signOut: vi.fn(async () => undefined),
    onUserChange: (listener: (user: AuthUser | null) => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    emit: (user: AuthUser | null) => listeners.forEach((l) => l(user)),
  } satisfies AuthClient & { emit: (user: AuthUser | null) => void };
}

function LocationProbe() {
  return <p data-testid="location">{useLocation().pathname}</p>;
}
