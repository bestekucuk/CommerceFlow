import { useCallback, useMemo, useSyncExternalStore } from "react";
import {
  addLine,
  parseCart,
  readCart,
  readRaw,
  removeLine,
  setQuantity,
  subscribe,
  writeCart,
  type CartLine,
} from "../features/cart/cartStorage";

export type Cart = {
  lines: CartLine[];
  /** Total number of units in the cart. */
  count: number;
  add: (sku: string, quantity: number) => void;
  setQuantity: (sku: string, quantity: number) => void;
  remove: (sku: string) => void;
  clear: () => void;
};

export function useCart(): Cart {
  // The raw string is a stable snapshot; parsing happens in useMemo.
  const raw = useSyncExternalStore(subscribe, readRaw, () => null);
  const lines = useMemo(() => parseCart(raw), [raw]);

  const add = useCallback((sku: string, quantity: number) => writeCart(addLine(readCart(), sku, quantity)), []);
  const update = useCallback((sku: string, quantity: number) => writeCart(setQuantity(readCart(), sku, quantity)), []);
  const remove = useCallback((sku: string) => writeCart(removeLine(readCart(), sku)), []);
  const clear = useCallback(() => writeCart([]), []);

  return {
    lines,
    count: lines.reduce((sum, line) => sum + line.quantity, 0),
    add,
    setQuantity: update,
    remove,
    clear,
  };
}
