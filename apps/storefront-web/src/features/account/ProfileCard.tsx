import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { ProblemAlert } from "../../components/ProblemAlert";
import { useAuth } from "../../hooks/useAuth";
import { customerKey, updateProfile, type Customer } from "../../services/api/customerApi";

// Limits match ProfileRequest in contracts/openapi/customer-service.v1.yaml.
const profileSchema = z.object({
  fullName: z.string().trim().max(200, "At most 200 characters"),
  phone: z
    .string()
    .trim()
    .refine((v) => v === "" || /^[0-9 ()+-]{5,20}$/.test(v), "Use 5 to 20 digits, spaces, + - ( )"),
});
type ProfileForm = z.infer<typeof profileSchema>;

export function ProfileCard({ customer, sub }: { customer: Customer; sub: string }) {
  const queryClient = useQueryClient();
  const { user } = useAuth();
  // Suggest the name given at registration until one is saved here. Without a given name, `name` is a stand-in.
  const signInName = user?.givenName ? user.name : "";
  const [saved, setSaved] = useState(false);
  const form = useForm<ProfileForm>({
    resolver: zodResolver(profileSchema),
    defaultValues: { fullName: customer.fullName ?? signInName, phone: customer.phone ?? "" },
  });
  const errors = form.formState.errors;
  const statusRef = useRef<HTMLParagraphElement>(null);

  const save = useMutation({
    mutationFn: (values: ProfileForm) =>
      updateProfile({ fullName: values.fullName === "" ? null : values.fullName, phone: values.phone === "" ? null : values.phone }),
    onSuccess: (updated) => {
      queryClient.setQueryData(customerKey(sub), updated);
      form.reset({ fullName: updated.fullName ?? "", phone: updated.phone ?? "" });
      setSaved(true);
    },
  });

  useEffect(() => {
    if (saved) statusRef.current?.focus();
  }, [saved]);

  return (
    <form
      className="panel"
      aria-labelledby="profile-heading"
      noValidate
      onSubmit={form.handleSubmit((values) => {
        setSaved(false);
        save.mutate(values);
      })}
    >
      <h3 id="profile-heading">Your details</h3>
      <p className="muted small" style={{ marginTop: 0 }}>
        E-mail: <strong>{customer.email}</strong> (managed by your sign-in, cannot be changed here)
      </p>
      <div className="field">
        <label htmlFor="profile-fullName">Full name</label>
        <input
          id="profile-fullName"
          autoComplete="name"
          aria-invalid={!!errors.fullName}
          aria-describedby={errors.fullName ? "profile-fullName-error" : undefined}
          {...form.register("fullName")}
        />
        {errors.fullName && (
          <p id="profile-fullName-error" className="field-error">
            {errors.fullName.message}
          </p>
        )}
      </div>
      <div className="field">
        <label htmlFor="profile-phone">Phone</label>
        <input
          id="profile-phone"
          type="tel"
          autoComplete="tel"
          aria-invalid={!!errors.phone}
          aria-describedby={errors.phone ? "profile-phone-error" : undefined}
          {...form.register("phone")}
        />
        {errors.phone && (
          <p id="profile-phone-error" className="field-error">
            {errors.phone.message}
          </p>
        )}
      </div>
      {save.error && <ProblemAlert error={save.error} context="Your details were not saved." />}
      {saved && !save.isPending && (
        <p ref={statusRef} tabIndex={-1} role="status" className="alert alert-ok">
          Your details were saved.
        </p>
      )}
      <button type="submit" disabled={save.isPending}>
        {save.isPending ? "Saving…" : "Save details"}
      </button>
    </form>
  );
}
