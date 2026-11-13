import { z } from "zod";

// Browser-side cart (ADR-0012): SKU + quantity only. Prices are never stored here; checkout
// asks pricing-service for a quote.

export const CART_STORAGE_KEY = "commerceflow.cart.v1";
export const MAX_QUANTITY = 99; // pricing quote limit per line
export const MAX_LINES = 50; // pricing quote limit per basket

export type CartLine = { sku: string; quantity: number };

const cartSchema = z.object({
  version: z.literal(1),
  lines: z
    .array(
      z.object({
        sku: z.string().regex(/^[A-Z0-9][A-Z0-9-]{2,39}$/),
        quantity: z.number().int().min(1).max(MAX_QUANTITY),
      }),
    )
    .max(MAX_LINES),
});

function storage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** Raw stored text; used as the snapshot identity for useSyncExternalStore. */
export function readRaw(): string | null {
  try {
    return storage()?.getItem(CART_STORAGE_KEY) ?? null;
  } catch {
    return null;
  }
}

/** Parses stored text; anything invalid or tampered with yields an empty cart. */
export function parseCart(raw: string | null): CartLine[] {
  if (!raw) return [];
  try {
    const parsed = cartSchema.safeParse(JSON.parse(raw));
    if (!parsed.success) return [];
    // Merge duplicates defensively.
    return mergeLines(parsed.data.lines);
  } catch {
    return [];
  }
}

function mergeLines(lines: readonly CartLine[]): CartLine[] {
  const merged = new Map<string, number>();
  for (const line of lines) merged.set(line.sku, Math.min(MAX_QUANTITY, (merged.get(line.sku) ?? 0) + line.quantity));
  return [...merged].map(([sku, quantity]) => ({ sku, quantity }));
}

export function readCart(): CartLine[] {
  return parseCart(readRaw());
}

const listeners = new Set<() => void>();

export function writeCart(lines: readonly CartLine[]): void {
  try {
    const s = storage();
    if (!s) return;
    if (lines.length === 0) s.removeItem(CART_STORAGE_KEY);
    else s.setItem(CART_STORAGE_KEY, JSON.stringify({ version: 1, lines }));
  } catch {
    // Storage full or blocked: the cart simply is not persisted.
  }
  listeners.forEach((listener) => listener());
}

/** Subscribes to changes from this tab and (via the storage event) from other tabs. */
export function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  const onStorage = (event: StorageEvent) => {
    if (event.key === CART_STORAGE_KEY || event.key === null) listener();
  };
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", onStorage);
  };
}

export class CartFullError extends Error {
  constructor() {
    super(`The cart can hold at most ${MAX_LINES} different items.`);
    this.name = "CartFullError";
  }
}

export function addLine(lines: readonly CartLine[], sku: string, quantity: number): CartLine[] {
  const existing = lines.find((l) => l.sku === sku);
  if (existing) {
    return lines.map((l) => (l.sku === sku ? { sku, quantity: Math.min(MAX_QUANTITY, l.quantity + quantity) } : l));
  }
  if (lines.length >= MAX_LINES) throw new CartFullError();
  return [...lines, { sku, quantity: clampQuantity(quantity) }];
}

export function setQuantity(lines: readonly CartLine[], sku: string, quantity: number): CartLine[] {
  return lines.map((l) => (l.sku === sku ? { sku, quantity: clampQuantity(quantity) } : l));
}

export function removeLine(lines: readonly CartLine[], sku: string): CartLine[] {
  return lines.filter((l) => l.sku !== sku);
}

export function clampQuantity(quantity: number): number {
  if (!Number.isFinite(quantity)) return 1;
  return Math.max(1, Math.min(MAX_QUANTITY, Math.trunc(quantity)));
}
