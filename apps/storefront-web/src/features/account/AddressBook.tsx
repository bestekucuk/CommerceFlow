import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { ProblemAlert } from "../../components/ProblemAlert";
import {
  addAddress,
  customerKey,
  removeAddress,
  replaceAddress,
  type AddressRequest,
  type Customer,
  type SavedAddress,
} from "../../services/api/customerApi";

// Limits match AddressRequest in contracts/openapi/customer-service.v1.yaml.
const required = (label: string, max: number) =>
  z.string().trim().min(1, `Enter the ${label}`).max(max, `At most ${max} characters`);

const addressSchema = z.object({
  name: required("recipient name", 200),
  line1: required("address", 200),
  line2: z.string().trim().max(200, "At most 200 characters"),
  city: required("city", 100),
  postalCode: required("postal code", 20),
  country: z
    .string()
    .trim()
    .regex(/^[A-Z]{2}$/, "Use the two-letter country code, e.g. TR"),
  isDefault: z.boolean(),
});
type AddressForm = z.infer<typeof addressSchema>;

function toRequest(values: AddressForm): AddressRequest {
  return {
    name: values.name,
    line1: values.line1,
    line2: values.line2 === "" ? null : values.line2,
    city: values.city,
    postalCode: values.postalCode,
    country: values.country,
    isDefault: values.isDefault,
  };
}

function fromAddress(address: SavedAddress): AddressRequest {
  const { name, line1, line2, city, postalCode, country, isDefault } = address;
  return { name, line1, line2, city, postalCode, country, isDefault };
}

/** Distinguishes addresses with the same recipient for screen readers. */
function describe(address: SavedAddress): string {
  return `${address.name}, ${address.line1}, ${address.city}`;
}

type Mode = { kind: "idle" } | { kind: "add" } | { kind: "edit"; id: string };

export function AddressBook({ customer, sub }: { customer: Customer; sub: string }) {
  const queryClient = useQueryClient();
  const [mode, setMode] = useState<Mode>({ kind: "idle" });
  const [confirmingId, setConfirmingId] = useState<string | null>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const addButtonRef = useRef<HTMLButtonElement>(null);
  const addresses = customer.addresses;

  const refresh = () => queryClient.invalidateQueries({ queryKey: customerKey(sub) });

  const remove = useMutation({
    mutationFn: removeAddress,
    onSuccess: async () => {
      setConfirmingId(null);
      await refresh();
      headingRef.current?.focus();
    },
  });
  const makeDefault = useMutation({
    mutationFn: (address: SavedAddress) => replaceAddress(address.id, { ...fromAddress(address), isDefault: true }),
    onSuccess: refresh,
  });

  // Let the form unmount, then return focus to where the customer started.
  const closeForm = (editedId?: string) => {
    setMode({ kind: "idle" });
    setTimeout(() => (editedId ? document.getElementById(`edit-${editedId}`) : addButtonRef.current)?.focus(), 0);
  };

  return (
    <section className="panel" aria-labelledby="addresses-heading">
      <div className="section-head">
        <h3 id="addresses-heading" ref={headingRef} tabIndex={-1}>
          Saved addresses
        </h3>
        {mode.kind === "idle" && (
          <button type="button" ref={addButtonRef} className="secondary" onClick={() => setMode({ kind: "add" })}>
            Add address
          </button>
        )}
      </div>

      {addresses.length === 0 && mode.kind !== "add" && (
        <p className="muted">You have no saved addresses yet. Add one to fill in checkout faster.</p>
      )}
      {remove.error && <ProblemAlert error={remove.error} context="The address was not deleted." />}
      {makeDefault.error && <ProblemAlert error={makeDefault.error} context="The default address was not changed." />}

      {addresses.length > 0 && (
        <ul className="address-list">
          {addresses.map((address) =>
            mode.kind === "edit" && mode.id === address.id ? (
              <li key={address.id}>
                <AddressFormView
                  title={`Edit address for ${address.name}`}
                  initial={fromAddress(address)}
                  alreadyDefault={address.isDefault}
                  submit={(values) => replaceAddress(address.id, toRequest(values))}
                  onSaved={async () => {
                    await refresh();
                    closeForm(address.id);
                  }}
                  onCancel={() => closeForm(address.id)}
                />
              </li>
            ) : (
              <li key={address.id} className="address-item">
                <address aria-label={`Address of ${address.name}`}>
                  <strong>{address.name}</strong>
                  {address.isDefault && <span className="badge"> Default</span>}
                  <br />
                  {address.line1}
                  {address.line2 ? <>, {address.line2}</> : null}
                  <br />
                  {address.postalCode} {address.city}, {address.country}
                </address>
                {confirmingId === address.id ? (
                  <div role="group" aria-label={`Confirm deleting the address: ${describe(address)}`} className="confirm">
                    <p>Delete this address?</p>
                    <ConfirmButtons
                      onConfirm={() => remove.mutate(address.id)}
                      onCancel={() => {
                        setConfirmingId(null);
                        // back to the button that opened the question
                        setTimeout(() => document.getElementById(`delete-${address.id}`)?.focus(), 0);
                      }}
                      pending={remove.isPending}
                      label={address.name}
                    />
                  </div>
                ) : (
                  <div className="address-actions">
                    {!address.isDefault && (
                      <button
                        type="button"
                        className="secondary"
                        disabled={makeDefault.isPending}
                        aria-label={`Make default: ${describe(address)}`}
                        onClick={() => makeDefault.mutate(address)}
                      >
                        Make default
                      </button>
                    )}
                    <button
                      type="button"
                      className="secondary"
                      id={`edit-${address.id}`}
                      aria-label={`Edit address: ${describe(address)}`}
                      onClick={() => {
                        setConfirmingId(null);
                        setMode({ kind: "edit", id: address.id });
                      }}
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      className="secondary danger"
                      id={`delete-${address.id}`}
                      aria-label={`Delete address: ${describe(address)}`}
                      onClick={() => setConfirmingId(address.id)}
                    >
                      Delete
                    </button>
                  </div>
                )}
              </li>
            ),
          )}
        </ul>
      )}

      {mode.kind === "add" && (
        <AddressFormView
          title="New address"
          initial={{ name: customer.fullName ?? "", line1: "", line2: null, city: "", postalCode: "", country: "TR", isDefault: addresses.length === 0 }}
          alreadyDefault={false}
          submit={(values) => addAddress(toRequest(values))}
          onSaved={async () => {
            await refresh();
            closeForm();
          }}
          onCancel={() => closeForm()}
        />
      )}
    </section>
  );
}

function ConfirmButtons({
  onConfirm,
  onCancel,
  pending,
  label,
}: {
  onConfirm: () => void;
  onCancel: () => void;
  pending: boolean;
  label: string;
}) {
  const cancelRef = useRef<HTMLButtonElement>(null);
  // safest choice first: a keyboard user who just presses Enter keeps the address
  useEffect(() => cancelRef.current?.focus(), []);
  return (
    <div className="address-actions">
      <button type="button" className="secondary" ref={cancelRef} onClick={onCancel}>
        Keep
      </button>
      <button type="button" className="danger-solid" disabled={pending} onClick={onConfirm}>
        {pending ? "Deleting…" : `Yes, delete ${label}`}
      </button>
    </div>
  );
}

function AddressFormView({
  title,
  initial,
  alreadyDefault,
  submit,
  onSaved,
  onCancel,
}: {
  title: string;
  initial: AddressRequest;
  alreadyDefault: boolean;
  submit: (values: AddressForm) => Promise<unknown>;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const form = useForm<AddressForm>({
    resolver: zodResolver(addressSchema),
    defaultValues: {
      name: initial.name,
      line1: initial.line1,
      line2: initial.line2 ?? "",
      city: initial.city,
      postalCode: initial.postalCode,
      country: initial.country,
      isDefault: alreadyDefault || (initial.isDefault ?? false),
    },
  });
  const errors = form.formState.errors;
  const firstField = useRef<HTMLInputElement | null>(null);
  const save = useMutation({ mutationFn: submit, onSuccess: onSaved });
  const nameField = form.register("name");

  useEffect(() => firstField.current?.focus(), []);

  const text = (id: keyof AddressForm, label: string, autoComplete: string, extra?: { upper?: boolean }) => {
    const message = errors[id]?.message;
    return (
      <div className="field">
        <label htmlFor={`addr-${id}`}>{label}</label>
        <input
          id={`addr-${id}`}
          autoComplete={autoComplete}
          aria-invalid={!!errors[id]}
          aria-describedby={message ? `addr-${id}-error` : undefined}
          {...form.register(id as "line1", extra?.upper ? { setValueAs: (v: string) => v.toUpperCase() } : undefined)}
        />
        {message && (
          <p id={`addr-${id}-error`} className="field-error">
            {message}
          </p>
        )}
      </div>
    );
  };

  return (
    <form
      className="address-form"
      aria-label={title}
      noValidate
      onSubmit={form.handleSubmit((values) => save.mutate(values))}
    >
      <h4>{title}</h4>
      <div className="field">
        <label htmlFor="addr-name">Recipient</label>
        <input
          id="addr-name"
          autoComplete="name"
          aria-invalid={!!errors.name}
          aria-describedby={errors.name ? "addr-name-error" : undefined}
          {...nameField}
          ref={(el) => {
            nameField.ref(el);
            firstField.current = el;
          }}
        />
        {errors.name && (
          <p id="addr-name-error" className="field-error">
            {errors.name.message}
          </p>
        )}
      </div>
      {text("line1", "Address", "address-line1")}
      {text("line2", "Address line 2 (optional)", "address-line2")}
      {text("postalCode", "Postal code", "postal-code")}
      {text("city", "City", "address-level2")}
      {text("country", "Country code", "country", { upper: true })}
      {alreadyDefault ? (
        <p className="muted small">This is your default address. Make another address the default to change it.</p>
      ) : (
        <div className="field check">
          <input id="addr-isDefault" type="checkbox" {...form.register("isDefault")} />
          <label htmlFor="addr-isDefault">Use as my default address</label>
        </div>
      )}
      {save.error && <ProblemAlert error={save.error} context="The address was not saved." />}
      <div className="address-actions">
        <button type="submit" disabled={save.isPending}>
          {save.isPending ? "Saving…" : "Save address"}
        </button>
        <button type="button" className="secondary" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
