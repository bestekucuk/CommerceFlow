import { describe, expect, it } from "vitest";
import {
  addLine,
  CART_STORAGE_KEY,
  CartFullError,
  clampQuantity,
  MAX_LINES,
  readCart,
  removeLine,
  setQuantity,
  writeCart,
} from "../../src/features/cart/cartStorage";

describe("cart storage", () => {
  it("stores only SKU and quantity under a versioned key", () => {
    writeCart([{ sku: "SHOE-42", quantity: 2 }]);
    expect(JSON.parse(window.localStorage.getItem(CART_STORAGE_KEY) ?? "null")).toEqual({
      version: 1,
      lines: [{ sku: "SHOE-42", quantity: 2 }],
    });
    expect(readCart()).toEqual([{ sku: "SHOE-42", quantity: 2 }]);
  });

  it("removes the key when the cart becomes empty", () => {
    writeCart([{ sku: "SHOE-42", quantity: 2 }]);
    writeCart([]);
    expect(window.localStorage.getItem(CART_STORAGE_KEY)).toBeNull();
  });

  it.each([
    ["not json", "{oops"],
    ["wrong version", JSON.stringify({ version: 2, lines: [] })],
    ["price smuggled in", JSON.stringify({ version: 1, lines: [{ sku: "SHOE-42", quantity: 0 }] })],
    ["bad sku", JSON.stringify({ version: 1, lines: [{ sku: "x", quantity: 1 }] })],
    ["fraction", JSON.stringify({ version: 1, lines: [{ sku: "SHOE-42", quantity: 1.5 }] })],
  ])("treats invalid stored data as an empty cart (%s)", (_name, raw) => {
    window.localStorage.setItem(CART_STORAGE_KEY, raw);
    expect(readCart()).toEqual([]);
  });

  it("merges the same SKU and caps quantities at 99", () => {
    let lines = addLine([], "SHOE-42", 2);
    lines = addLine(lines, "SHOE-42", 3);
    expect(lines).toEqual([{ sku: "SHOE-42", quantity: 5 }]);
    lines = addLine(lines, "SHOE-42", 500);
    expect(lines).toEqual([{ sku: "SHOE-42", quantity: 99 }]);
  });

  it("updates and removes lines", () => {
    let lines = addLine(addLine([], "SHOE-42", 1), "JACKET-M", 1);
    lines = setQuantity(lines, "JACKET-M", 4);
    expect(lines).toEqual([
      { sku: "SHOE-42", quantity: 1 },
      { sku: "JACKET-M", quantity: 4 },
    ]);
    expect(removeLine(lines, "SHOE-42")).toEqual([{ sku: "JACKET-M", quantity: 4 }]);
  });

  it("clamps quantities to 1..99", () => {
    expect(clampQuantity(0)).toBe(1);
    expect(clampQuantity(-3)).toBe(1);
    expect(clampQuantity(Number.NaN)).toBe(1);
    expect(clampQuantity(2.7)).toBe(2);
    expect(clampQuantity(1000)).toBe(99);
  });

  it("refuses more than 50 different SKUs (quote limit)", () => {
    const lines = Array.from({ length: MAX_LINES }, (_, i) => ({ sku: `SKU-${i}`, quantity: 1 }));
    expect(() => addLine(lines, "ONE-MORE", 1)).toThrow(CartFullError);
    expect(addLine(lines, "SKU-0", 1)[0]).toEqual({ sku: "SKU-0", quantity: 2 });
  });
});
