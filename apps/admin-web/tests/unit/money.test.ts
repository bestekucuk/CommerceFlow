import { describe, expect, it } from "vitest";
import { formatMoney, minorToDecimalString, minorToInput, parseMoneyInput } from "../../src/lib/money";

describe("money", () => {
  it("formats minor units exactly for display", () => {
    expect(formatMoney({ amountMinor: 129900, currency: "TRY" }, "tr-TR")).toMatch(/1\.299,00/);
    expect(formatMoney({ amountMinor: 5, currency: "USD" }, "en-US")).toBe("$0.05");
    expect(formatMoney({ amountMinor: 1500, currency: "JPY" }, "en-US")).toBe("¥1,500");
  });

  it("keeps large amounts exact (no float rounding)", () => {
    expect(minorToDecimalString(9007199254740991, 2)).toBe("90071992547409.91");
    expect(formatMoney({ amountMinor: 9007199254740991, currency: "USD" }, "en-US")).toBe("$90,071,992,547,409.91");
  });

  it("converts minor units to decimal strings", () => {
    expect(minorToDecimalString(0, 2)).toBe("0.00");
    expect(minorToDecimalString(7, 2)).toBe("0.07");
    expect(minorToDecimalString(-150, 2)).toBe("-1.50");
    expect(minorToDecimalString(42, 0)).toBe("42");
    expect(minorToInput(129900, "TRY")).toBe("1299.00");
  });

  it("parses staff input into minor units without floats", () => {
    expect(parseMoneyInput("1299", "TRY")).toBe(129900);
    expect(parseMoneyInput("1299.5", "TRY")).toBe(129950);
    expect(parseMoneyInput("1299,99", "TRY")).toBe(129999);
    expect(parseMoneyInput(" 0.10 ", "EUR")).toBe(10);
    expect(parseMoneyInput("0.29", "USD")).toBe(29); // 0.29 * 100 is 28.999... in floats
    expect(parseMoneyInput("1500", "JPY")).toBe(1500);
  });

  it("rejects invalid input", () => {
    expect(parseMoneyInput("", "TRY")).toBeNull();
    expect(parseMoneyInput("12.345", "TRY")).toBeNull();
    expect(parseMoneyInput("-1", "TRY")).toBeNull();
    expect(parseMoneyInput("1.299,00", "TRY")).toBeNull();
    expect(parseMoneyInput("abc", "TRY")).toBeNull();
    expect(parseMoneyInput("1.5", "JPY")).toBeNull();
    expect(parseMoneyInput("99999999999999999999", "TRY")).toBeNull();
  });
});
