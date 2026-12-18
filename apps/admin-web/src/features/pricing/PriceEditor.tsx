import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { useStaff } from "../../hooks/useStaff";
import { ApiError } from "../../services/api/http";
import { getPrice, setPrice, type VersionedPrice } from "../../services/api/pricingApi";
import { ConflictNotice } from "../../components/ConflictNotice";
import { ProblemAlert } from "../../components/ProblemAlert";
import { formatMoney, minorToInput, parseMoneyInput, type Money } from "../../lib/money";
import { appConfig } from "../../services/config";

export const CURRENCIES = ["TRY", "EUR", "USD", "GBP"] as const;
const MAX_PRICE_MINOR = 10_000_000_000_000; // contract maximum for amountMinor

const priceFormSchema = z
  .object({
    amount: z.string().trim().min(1, "Enter a price"),
    currency: z.string().regex(/^[A-Z]{3}$/, "Choose a currency"),
  })
  .transform((value, ctx): Money => {
    const amountMinor = parseMoneyInput(value.amount, value.currency);
    if (amountMinor === null) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        path: ["amount"],
        message: "Use digits and an optional decimal part, e.g. 1299.90",
      });
      return z.NEVER;
    }
    if (amountMinor > MAX_PRICE_MINOR) {
      ctx.addIssue({ code: z.ZodIssueCode.custom, path: ["amount"], message: "The price is too large" });
      return z.NEVER;
    }
    return { amountMinor, currency: value.currency };
  });

type PriceFormInput = z.input<typeof priceFormSchema>;

export function PriceEditor({ sku }: { sku: string }) {
  const canEdit = useStaff().can("pricing-admin");
  const queryClient = useQueryClient();
  const queryKey = ["price", sku];
  const query = useQuery({ queryKey, queryFn: () => getPrice(sku) });
  const [saved, setSaved] = useState(false);

  const current = query.data ?? null;
  const values = useMemo<PriceFormInput | undefined>(
    () =>
      current
        ? { amount: minorToInput(current.price.price.amountMinor, current.price.price.currency), currency: current.price.price.currency }
        : undefined,
    [current],
  );
  const form = useForm<PriceFormInput, unknown, Money>({
    resolver: zodResolver(priceFormSchema),
    defaultValues: { amount: "", currency: "TRY" },
    values,
  });

  const save = useMutation({
    mutationFn: (money: Money) => setPrice(sku, money, current?.etag ?? null),
    onSuccess: (result: VersionedPrice) => {
      queryClient.setQueryData(queryKey, result);
      setSaved(true);
    },
  });

  const conflict = save.error instanceof ApiError && (save.error.status === 412 || save.error.status === 428);
  const errors = form.formState.errors;
  const idPrefix = `price-${sku}`;

  const reload = async () => {
    await query.refetch();
    save.reset();
  };

  return (
    <section aria-labelledby={`${idPrefix}-heading`}>
      <h4 id={`${idPrefix}-heading`}>Price</h4>
      {query.isPending && <p role="status">Loading price…</p>}
      {query.error && <ProblemAlert error={query.error} context="The price could not be loaded." />}
      {!query.isPending && !query.error && (
        <p className="big-value">
          {current ? (
            <>
              {formatMoney(current.price.price, appConfig.locale)}
              <small>version {current.price.version}</small>
            </>
          ) : (
            <span className="muted small">No price yet — saving creates it.</span>
          )}
        </p>
      )}
      {canEdit ? (
        <form
          onSubmit={form.handleSubmit((money) => {
            setSaved(false);
            save.mutate(money);
          })}
          noValidate
          aria-label={`Set price of ${sku}`}
        >
          <div className="inline-form">
            <div>
              <label htmlFor={`${idPrefix}-amount`}>Amount</label>
              <input
                id={`${idPrefix}-amount`}
                inputMode="decimal"
                placeholder="1299.90"
                aria-invalid={!!errors.amount}
                aria-describedby={errors.amount ? `${idPrefix}-amount-error` : undefined}
                {...form.register("amount", { onChange: () => setSaved(false) })}
              />
            </div>
            <div>
              <label htmlFor={`${idPrefix}-currency`}>Currency</label>
              <select id={`${idPrefix}-currency`} {...form.register("currency")}>
                {CURRENCIES.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </div>
            <button type="submit" disabled={save.isPending || query.isPending || conflict}>
              {save.isPending ? "Saving…" : "Save price"}
            </button>
          </div>
          {errors.amount && (
            <p id={`${idPrefix}-amount-error`} className="field-error">
              {errors.amount.message}
            </p>
          )}
        </form>
      ) : (
        <p className="hint">Changing the price needs the role pricing-admin.</p>
      )}
      {saved && !save.error && (
        <p role="status" className="alert alert-ok">
          Price saved.
        </p>
      )}
      {conflict && save.variables && (
        <ConflictNotice
          what="price"
          attempted={formatMoney(save.variables, appConfig.locale)}
          onReload={() => void reload()}
          reloading={query.isFetching}
        />
      )}
      {save.error && !conflict && <ProblemAlert error={save.error} context="The price was not saved." />}
    </section>
  );
}
