// Thin typed HTTP layer. Every backend call in this app goes through src/api/*Api.ts,
// which use this module; components never call fetch directly.

export type Problem = {
  type?: string;
  title?: string;
  status?: number;
  detail?: string | null;
  instance?: string;
  correlationId?: string;
  [extension: string]: unknown;
};

export class ApiError extends Error {
  readonly status: number;
  readonly problem: Problem | undefined;

  constructor(status: number, problem: Problem | undefined) {
    super(problem?.detail ?? problem?.title ?? `Request failed with status ${status}`);
    this.name = "ApiError";
    this.status = status;
    this.problem = problem;
  }

  /** Last path segment of the problem type URI, e.g. "stock-below-reserved". */
  get problemCode(): string | undefined {
    const type = this.problem?.type;
    if (!type) return undefined;
    const segments = type.split(/[/#]/).filter((s) => s.length > 0);
    return segments[segments.length - 1];
  }
}

export type ApiResponse<T> = {
  status: number;
  data: T;
  /** ETag header (optimistic concurrency version), when the service sent one. */
  etag: string | null;
};

type RequestOptions = {
  /** Send the signed-in customer's access token (only to services in its audience). */
  authenticated?: boolean;
  method?: "GET" | "POST" | "PUT" | "DELETE";
  body?: unknown;
  headers?: Record<string, string>;
  signal?: AbortSignal;
};

function randomHex(bytes: number): string {
  const buffer = new Uint8Array(bytes);
  crypto.getRandomValues(buffer);
  return Array.from(buffer, (b) => b.toString(16).padStart(2, "0")).join("");
}

/**
 * W3C trace context for a new trace started in the browser.
 * TODO(CF-090): replace with the OpenTelemetry web SDK so browser spans are exported.
 */
export function newTraceparent(): string {
  return `00-${randomHex(16)}-${randomHex(8)}-01`;
}

let accessTokenProvider: () => string | null = () => null;

/**
 * Set by the auth state. The token is sent as a bearer token only by calls that ask for it
 * (`authenticated`), i.e. to the services in its audience.
 * Services do not validate it yet (CF-068); guests send no Authorization header.
 */
export function setAccessTokenProvider(provider: () => string | null): void {
  accessTokenProvider = provider;
}

async function readProblem(response: Response): Promise<Problem | undefined> {
  const text = await response.text();
  if (!text) return undefined;
  try {
    const parsed: unknown = JSON.parse(text);
    return typeof parsed === "object" && parsed !== null ? (parsed as Problem) : undefined;
  } catch {
    return { detail: text };
  }
}

export async function request<T>(url: string, options: RequestOptions = {}): Promise<ApiResponse<T>> {
  const headers: Record<string, string> = {
    Accept: "application/json, application/problem+json",
    traceparent: newTraceparent(),
    ...options.headers,
  };
  const token = options.authenticated ? accessTokenProvider() : null;
  if (token) headers["Authorization"] = `Bearer ${token}`;
  const init: RequestInit = { method: options.method ?? "GET", headers };
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(options.body);
  }
  if (options.signal) init.signal = options.signal;

  const response = await fetch(url, init);
  if (!response.ok) {
    throw new ApiError(response.status, await readProblem(response));
  }
  const text = await response.text();
  return {
    status: response.status,
    data: (text ? JSON.parse(text) : undefined) as T,
    etag: response.headers.get("ETag"),
  };
}

/** Unique values split into parts of at most `size` (the APIs accept 100 SKUs per call). */
export function chunk(values: readonly string[], size: number): string[][] {
  const unique = [...new Set(values)];
  const parts: string[][] = [];
  for (let i = 0; i < unique.length; i += size) parts.push(unique.slice(i, i + size));
  return parts;
}

/** Builds a query string; array values are repeated (form style, explode=true). */
export function queryString(params: Record<string, string | number | readonly string[] | undefined | null>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null) continue;
    if (Array.isArray(value)) {
      for (const item of value) search.append(key, String(item));
    } else {
      search.append(key, String(value));
    }
  }
  const qs = search.toString();
  return qs ? `?${qs}` : "";
}
