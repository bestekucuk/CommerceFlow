import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { useStaff } from "../../hooks/useStaff";
import { ApiError } from "../../services/api/http";
import { getStock, setOnHand, type VersionedStock } from "../../services/api/inventoryApi";
import { ConflictNotice } from "../../components/ConflictNotice";
import { ProblemAlert } from "../../components/ProblemAlert";

const stockFormSchema = z.object({
  onHand: z
    .string()
    .trim()
    .regex(/^\d+$/, "Enter a whole number, 0 or more")
    .transform(Number)
    .refine(Number.isSafeInteger, "The number is too large"),
});

type StockFormInput = z.input<typeof stockFormSchema>;
type StockFormOutput = z.output<typeof stockFormSchema>;

export function StockEditor({ sku }: { sku: string }) {
  const canEdit = useStaff().can("inventory-admin");
  const queryClient = useQueryClient();
  const queryKey = ["stock", sku];
  const query = useQuery({ queryKey, queryFn: () => getStock(sku) });
  const [saved, setSaved] = useState(false);

  const current = query.data ?? null;
  const values = useMemo<StockFormInput | undefined>(
    () => (current ? { onHand: String(current.stock.onHand) } : undefined),
    [current],
  );
  const form = useForm<StockFormInput, unknown, StockFormOutput>({
    resolver: zodResolver(stockFormSchema),
    defaultValues: { onHand: "" },
    values,
  });

  const save = useMutation({
    mutationFn: ({ onHand }: StockFormOutput) => setOnHand(sku, onHand, current?.etag ?? null),
    onSuccess: (result: VersionedStock) => {
      queryClient.setQueryData(queryKey, result);
      setSaved(true);
    },
    onError: (error) => {
      // The reserved count changed under us: re-read it so the hint is current.
      if (error instanceof ApiError && error.status === 409) void query.refetch();
    },
  });

  const status = save.error instanceof ApiError ? save.error.status : undefined;
  const conflict = status === 412 || status === 428;
  const belowReserved = status === 409;
  const errors = form.formState.errors;
  const idPrefix = `stock-${sku}`;

  const reload = async () => {
    await query.refetch();
    save.reset();
  };

  if (query.isPending) {
    return (
      <section aria-labelledby={`${idPrefix}-heading`}>
        <h4 id={`${idPrefix}-heading`}>Stock</h4>
        <p role="status">Loading stock…</p>
      </section>
    );
  }

  return (
    <section aria-labelledby={`${idPrefix}-heading`}>
      <h4 id={`${idPrefix}-heading`}>Stock</h4>
      {query.error && <ProblemAlert error={query.error} context="The stock could not be loaded." />}
      {!query.error && !current && (
        <div className="alert alert-warning">
          <p>
            No stock item yet. inventory-service creates it when it receives the ProductCreated event; this usually
            takes a few seconds.
          </p>
          <button type="button" className="secondary" onClick={() => void query.refetch()} disabled={query.isFetching}>
            {query.isFetching ? "Checking…" : "Check again"}
          </button>
        </div>
      )}
      {current && (
        <>
          <dl className="stats">
            <div className="stat">
              <dt>On hand</dt>
              <dd>{current.stock.onHand}</dd>
            </div>
            <div className="stat">
              <dt>Reserved</dt>
              <dd>{current.stock.reserved}</dd>
            </div>
            <div className={`stat ${current.stock.available > 0 ? "ok" : "zero"}`} data-testid={`${idPrefix}-available`}>
              <dt>Available</dt>
              <dd>{current.stock.available}</dd>
            </div>
          </dl>
          {canEdit ? (
            <form
              onSubmit={form.handleSubmit((value) => {
                setSaved(false);
                save.mutate(value);
              })}
              noValidate
              aria-label={`Set on-hand stock of ${sku}`}
            >
              <div className="inline-form two">
                <div>
                  <label htmlFor={`${idPrefix}-onhand`}>Counted on hand</label>
                  <input
                    id={`${idPrefix}-onhand`}
                    inputMode="numeric"
                    aria-invalid={!!errors.onHand}
                    aria-describedby={`${idPrefix}-onhand-hint${errors.onHand ? ` ${idPrefix}-onhand-error` : ""}`}
                    {...form.register("onHand", { onChange: () => setSaved(false) })}
                  />
                </div>
                <button type="submit" disabled={save.isPending || conflict}>
                  {save.isPending ? "Saving…" : "Save count"}
                </button>
              </div>
              <p id={`${idPrefix}-onhand-hint`} className="hint">
                Must be at least {current.stock.reserved} (reserved for open orders).
              </p>
              {errors.onHand && (
                <p id={`${idPrefix}-onhand-error`} className="field-error">
                  {errors.onHand.message}
                </p>
              )}
            </form>
          ) : (
            <p className="hint">Changing the stock needs the role inventory-admin.</p>
          )}
        </>
      )}
      {saved && !save.error && (
        <p role="status" className="alert alert-ok">
          Stock count saved.
        </p>
      )}
      {belowReserved && save.variables && (
        <div role="alert" className="alert alert-error">
          <p>
            <strong>Count below reserved stock.</strong> {save.variables.onHand} is less than the{" "}
            {current?.stock.reserved ?? "currently"} units reserved for open orders. Enter at least the reserved
            amount, or wait until those orders are confirmed or released.
          </p>
        </div>
      )}
      {conflict && save.variables && (
        <ConflictNotice
          what="stock"
          attempted={`on hand ${save.variables.onHand}`}
          onReload={() => void reload()}
          reloading={query.isFetching}
        />
      )}
      {save.error && !conflict && !belowReserved && (
        <ProblemAlert error={save.error} context="The stock count was not saved." />
      )}
    </section>
  );
}
