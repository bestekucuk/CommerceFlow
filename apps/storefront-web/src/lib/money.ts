// Money is integer minor units + ISO 4217 currency (contracts). The storefront only formats
// money for display; totals always come from pricing-service quotes, never from the browser.

export type Money = {
  amountMinor: number;
  currency: string;
};

export function currencyFractionDigits(currency: string): number {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}

/** 129900, 2 digits -> "1299.00"; exact, string based. */
export function minorToDecimalString(amountMinor: number, digits: number): string {
  if (!Number.isSafeInteger(amountMinor)) {
    throw new RangeError(`amountMinor must be a safe integer, got ${amountMinor}`);
  }
  const negative = amountMinor < 0;
  const abs = BigInt(Math.abs(amountMinor)).toString();
  if (digits === 0) return `${negative ? "-" : ""}${abs}`;
  const padded = abs.padStart(digits + 1, "0");
  const integerPart = padded.slice(0, padded.length - digits);
  const fraction = padded.slice(padded.length - digits);
  return `${negative ? "-" : ""}${integerPart}.${fraction}`;
}

/** Locale-aware display, e.g. { 129900, "TRY" } -> "₺1.299,00" in tr-TR. */
export function formatMoney(money: Money, locale: string): string {
  const digits = currencyFractionDigits(money.currency);
  const decimal = minorToDecimalString(money.amountMinor, digits) as `${number}`;
  return new Intl.NumberFormat(locale, {
    style: "currency",
    currency: money.currency,
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  }).format(decimal);
}
