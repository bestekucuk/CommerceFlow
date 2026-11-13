import { useEffect, useState } from "react";

type QuantityInputProps = {
  id: string;
  value: number;
  max: number;
  onChange: (quantity: number) => void;
  disabled?: boolean;
  /** Visible label; omit when a separate <label htmlFor> exists. */
  "aria-label"?: string;
};

/**
 * Whole-number input that lets the customer clear and retype freely: the draft text is
 * committed only when it is a whole number within 1..max, and reset on blur otherwise.
 */
export function QuantityInput({ id, value, max, onChange, disabled, "aria-label": ariaLabel }: QuantityInputProps) {
  const [draft, setDraft] = useState(String(value));

  useEffect(() => setDraft(String(value)), [value]);

  const parse = (text: string): number | null => {
    if (!/^\d+$/.test(text.trim())) return null;
    const n = Number(text.trim());
    return n >= 1 && n <= max ? n : null;
  };
  const invalid = parse(draft) === null;

  return (
    <input
      id={id}
      type="text"
      inputMode="numeric"
      size={3}
      value={draft}
      disabled={disabled}
      aria-label={ariaLabel}
      aria-invalid={invalid}
      onChange={(e) => {
        setDraft(e.target.value);
        const n = parse(e.target.value);
        if (n !== null && n !== value) onChange(n);
      }}
      onBlur={() => {
        if (invalid) setDraft(String(value));
      }}
    />
  );
}
