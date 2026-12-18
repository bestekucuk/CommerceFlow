import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { useForm } from "react-hook-form";
import { Link, useNavigate } from "react-router-dom";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { useCart } from "../../hooks/useCart";
import { formatMoney } from "../../lib/money";
import { ApiError } from "../../services/api/http";
import { createOrder } from "../../services/api/orderApi";
import { createQuote, type Quote } from "../../services/api/pricingApi";
import { appConfig } from "../../services/config";
import { checkoutSchema, type CheckoutForm, type CheckoutValues } from "./checkoutSchema";

function isExpired(quote: Quote, now: number = Date.now()): boolean {
  return quote.expired || Date.parse(quote.expiresAt) <= now;
}

function unpricedSkus(error: unknown): string[] {
  if (!(error instanceof ApiError) || error.status !== 422) return [];
  const skus = error.problem?.["skus"];
  return Array.isArray(skus) ? skus.filter((s): s is string => typeof s === "string") : [];
}

export function CheckoutPage() {
  const cart = useCart();
  const navigate = useNavigate();
  const [notice, setNotice] = useState<string | null>(null);

  const quote = useQuery({
    queryKey: ["quote", cart.lines],
    queryFn: () => createQuote({ lines: cart.lines }),
    enabled: cart.lines.length > 0,
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });

  // One key per checkout attempt (= per quote): a retry of the same attempt never creates a
  // second order, a new quote starts a new attempt.
  const quoteId = quote.data?.id;
  const idempotencyKey = useMemo(() => (quoteId ? crypto.randomUUID() : ""), [quoteId]);

  const form = useForm<CheckoutForm, unknown, CheckoutValues>({
    resolver: zodResolver(checkoutSchema),
    defaultValues: {
      email: "",
      fullName: "",
      line1: "",
      line2: "",
      city: "",
      postalCode: "",
      countryCode: "TR",
    },
  });
  const errors = form.formState.errors;

  // Signed-in customers get their e-mail and name filled in (still editable).
  const auth = useAuth();
  const signedInUser = auth.status === "authenticated" ? auth.user : null;
  useEffect(() => {
    if (!signedInUser) return;
    if (signedInUser.email && !form.getValues("email")) form.setValue("email", signedInUser.email);
    if (!form.getValues("fullName")) form.setValue("fullName", signedInUser.name);
  }, [signedInUser, form]);

  const placeOrder = useMutation({
    mutationFn: ({ quoteId: id, values }: { quoteId: string; values: CheckoutValues }) =>
      createOrder(
        {
          quoteId: id,
          email: values.email,
          shippingAddress: {
            name: values.fullName,
            line1: values.line1,
            line2: values.line2 === "" ? null : values.line2,
            city: values.city,
            postalCode: values.postalCode,
            country: values.countryCode,
          },
        },
        idempotencyKey,
      ),
    onSuccess: (order) => {
      cart.clear();
      navigate(`/orders/${encodeURIComponent(order.orderId)}`);
    },
  });

  const refreshQuote = async () => {
    placeOrder.reset();
    await quote.refetch();
  };

  const onSubmit = async (values: CheckoutValues) => {
    setNotice(null);
    const current = quote.data;
    if (!current) return;
    if (isExpired(current)) {
      setNotice("Your price quote expired, so we priced your cart again. Please check the total and place the order.");
      await refreshQuote();
      return;
    }
    placeOrder.mutate({ quoteId: current.id, values });
  };

  if (cart.lines.length === 0 && !placeOrder.isSuccess) {
    return (
      <section aria-labelledby="checkout-heading" className="panel empty-state">
        <h2 id="checkout-heading">Checkout</h2>
        <p>Your cart is empty.</p>
        <Link to="/" className="button">
          Browse products
        </Link>
      </section>
    );
  }

  const missing = unpricedSkus(quote.error);

  return (
    <section aria-labelledby="checkout-heading">
      <Link to="/cart" className="back-link">
        ← Back to cart
      </Link>
      <h2 id="checkout-heading">Checkout</h2>
      <p className="muted" style={{ marginTop: 0, marginBottom: "1.5rem" }}>
        Guest checkout — no account needed. Payment is simulated in this MVP.
      </p>

      <div className="two-col">
        <form onSubmit={form.handleSubmit(onSubmit)} noValidate aria-labelledby="shipping-heading" className="panel">
          <h3 id="shipping-heading">Contact and shipping</h3>
          {auth.sessionLost ? (
            <div role="alert" className="alert alert-warning">
              <p>You are not signed in any more, or we could not check it. An order placed as a guest does not appear in your account.</p>
              <button type="button" onClick={() => void auth.signIn("/checkout")}>
                Sign in again
              </button>{" "}
              <button type="button" className="secondary" onClick={auth.continueAsGuest}>
                Continue as guest
              </button>
            </div>
          ) : signedInUser ? (
            <p className="signin-hint">
              Signed in as <strong>{signedInUser.email ?? signedInUser.name}</strong>
            </p>
          ) : auth.status === "anonymous" ? (
            <p className="signin-hint">
              Have an account?{" "}
              <button type="button" className="link-inline" onClick={() => void auth.signIn("/checkout")}>
                Sign in
              </button>{" "}
              to fill in your details.
            </p>
          ) : null}
          {auth.error && (
            <p role="alert" className="alert alert-warning">
              {auth.error}
            </p>
          )}
          <div className="form-grid">
            <Field id="email" label="E-mail" error={errors.email?.message} span={6}>
              <input id="email" type="email" autoComplete="email" placeholder="you@example.com" aria-invalid={!!errors.email} {...describedBy("email", errors.email?.message)} {...form.register("email")} />
            </Field>
            <Field id="fullName" label="Full name" error={errors.fullName?.message} span={6}>
              <input id="fullName" autoComplete="name" aria-invalid={!!errors.fullName} {...describedBy("fullName", errors.fullName?.message)} {...form.register("fullName")} />
            </Field>
            <Field id="line1" label="Address" error={errors.line1?.message} span={6}>
              <input id="line1" autoComplete="address-line1" placeholder="Street and number" aria-invalid={!!errors.line1} {...describedBy("line1", errors.line1?.message)} {...form.register("line1")} />
            </Field>
            <Field id="line2" label="Address line 2 (optional)" error={errors.line2?.message} span={6}>
              <input id="line2" autoComplete="address-line2" placeholder="Apartment, floor, building" aria-invalid={!!errors.line2} {...describedBy("line2", errors.line2?.message)} {...form.register("line2")} />
            </Field>
            <Field id="postalCode" label="Postal code" error={errors.postalCode?.message} span={2}>
              <input id="postalCode" autoComplete="postal-code" aria-invalid={!!errors.postalCode} {...describedBy("postalCode", errors.postalCode?.message)} {...form.register("postalCode")} />
            </Field>
            <Field id="city" label="City" error={errors.city?.message} span={2}>
              <input id="city" autoComplete="address-level2" aria-invalid={!!errors.city} {...describedBy("city", errors.city?.message)} {...form.register("city")} />
            </Field>
            <Field id="countryCode" label="Country code" error={errors.countryCode?.message} span={2}>
              <input id="countryCode" autoComplete="country" aria-invalid={!!errors.countryCode} {...describedBy("countryCode", errors.countryCode?.message)} {...form.register("countryCode", { setValueAs: (v: string) => v.toUpperCase() })} />
            </Field>
          </div>

          {notice && (
            <p role="status" className="alert alert-warning">
              {notice}
            </p>
          )}
          {placeOrder.error && (
            <>
              <ProblemAlert error={placeOrder.error} context="Your order was not placed." />
              {placeOrder.error instanceof ApiError && placeOrder.error.status >= 400 && placeOrder.error.status < 500 && (
                <button type="button" className="secondary" onClick={() => void refreshQuote()}>
                  Get a new quote
                </button>
              )}
            </>
          )}

          <button
            type="submit"
            className="accent block"
            style={{ marginTop: "0.75rem" }}
            // until the session is restored the order would be placed as a guest order
            disabled={auth.status === "restoring" || auth.sessionLost || !quote.data || quote.isFetching || placeOrder.isPending}
          >
            {placeOrder.isPending ? "Placing order…" : "Place order"}
          </button>
        </form>

        <aside className="panel sticky" aria-labelledby="summary-heading">
          <h3 id="summary-heading">Order summary</h3>
          {quote.isFetching && <p role="status" className="muted">Calculating your total…</p>}
          {quote.error &&
            (missing.length > 0 ? (
              <div role="alert" className="alert alert-error">
                <p>These items cannot be bought right now because they have no price:</p>
                <ul>
                  {missing.map((sku) => (
                    <li key={sku}>
                      {sku}{" "}
                      <button type="button" className="link" onClick={() => cart.remove(sku)}>
                        Remove {sku}
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            ) : (
              <>
                <ProblemAlert error={quote.error} context="Your cart could not be priced." />
                <button type="button" className="secondary" onClick={() => void refreshQuote()}>
                  Try again
                </button>
              </>
            ))}
          {quote.data && !quote.isFetching && <QuoteSummary quote={quote.data} />}
        </aside>
      </div>
    </section>
  );
}

function describedBy(id: string, error: string | undefined) {
  return error ? { "aria-describedby": `${id}-error` } : {};
}

function Field({
  id,
  label,
  error,
  span,
  children,
}: {
  id: string;
  label: string;
  error: string | undefined;
  span: 2 | 3 | 6;
  children: React.ReactNode;
}) {
  return (
    <div className={`field span-${span}`}>
      <label htmlFor={id}>{label}</label>
      {children}
      {error && (
        <p id={`${id}-error`} className="field-error">
          {error}
        </p>
      )}
    </div>
  );
}

function QuoteSummary({ quote }: { quote: Quote }) {
  const locale = appConfig.locale;
  return (
    <>
      <ul className="summary-lines">
        {quote.lines.map((line) => (
          <li key={line.sku}>
            <span>
              <code>{line.sku}</code> <span className="qty">× {line.quantity}</span>
              <div className="muted small">{formatMoney(line.unitPrice, locale)} each</div>
            </span>
            <strong>{formatMoney(line.lineTotal, locale)}</strong>
          </li>
        ))}
      </ul>
      <div className="summary-total">
        <span>Total</span>
        <span className="amount" data-testid="quote-total">
          {formatMoney(quote.total, locale)}
        </span>
      </div>
      <p className="note">
        Prices are held until {new Date(quote.expiresAt).toLocaleTimeString(locale)}. Shipping is free in this MVP.
      </p>
    </>
  );
}
