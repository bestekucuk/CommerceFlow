export const SHOE_ID = "0b8f3c1e-8a65-4c3b-9d1a-1b2c3d4e5f60";
export const JACKET_ID = "1c9f3c1e-8a65-4c3b-9d1a-1b2c3d4e5f61";

export const shoe = {
  id: SHOE_ID,
  name: "Trail Shoe",
  description: "Lightweight trail running shoe",
  categoryId: null,
  status: "ACTIVE",
  skus: [
    { sku: "SHOE-42", name: "Size 42" },
    { sku: "SHOE-43", name: "Size 43" },
  ],
  createdAt: "2026-11-13T10:00:00Z",
};

export const jacket = {
  id: JACKET_ID,
  name: "Rain Jacket",
  description: null,
  categoryId: null,
  status: "ACTIVE",
  skus: [{ sku: "JACKET-M", name: "Medium" }],
  createdAt: "2026-11-13T10:00:00Z",
};

export function price(sku: string, amountMinor: number, currency = "TRY") {
  return { sku, price: { amountMinor, currency }, version: 1, updatedAt: "2026-11-13T10:00:00Z" };
}

export function stock(sku: string, onHand: number, reserved = 0) {
  return { sku, productId: SHOE_ID, onHand, reserved, available: onHand - reserved, version: 1 };
}

export function quote(lines: { sku: string; quantity: number; unit: number }[], expiresAt = "2099-01-01T00:00:00Z") {
  const quoteLines = lines.map((l) => ({
    sku: l.sku,
    quantity: l.quantity,
    unitPrice: { amountMinor: l.unit, currency: "TRY" },
    lineTotal: { amountMinor: l.unit * l.quantity, currency: "TRY" },
  }));
  return {
    id: "9a1b2c3d-0000-4000-8000-00000000abcd",
    lines: quoteLines,
    total: { amountMinor: quoteLines.reduce((sum, l) => sum + l.lineTotal.amountMinor, 0), currency: "TRY" },
    createdAt: "2026-11-13T10:00:00Z",
    expiresAt,
    expired: false,
  };
}
