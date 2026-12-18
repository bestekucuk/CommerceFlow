/**
 * Turns an untrusted "return to" value into a path inside this app, or "/".
 * Parsing it the way the browser does is the point: prefix checks miss forms such as
 * "/\\evil.example" or "/<tab>/evil.example", which browsers read as another host.
 */
export function safeReturnTo(value: unknown): string {
  if (typeof value !== "string" || !value.startsWith("/")) return "/";
  try {
    const url = new URL(value, window.location.origin);
    if (url.origin !== window.location.origin || url.pathname.startsWith("//")) return "/";
    return `${url.pathname}${url.search}${url.hash}`;
  } catch {
    return "/";
  }
}
