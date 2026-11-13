import { z } from "zod";

// TODO(order-service contract): align limits with the real order-service request schema.
const required = (label: string, max: number) =>
  z.string().trim().min(1, `Enter your ${label}`).max(max, `At most ${max} characters`);

export const checkoutSchema = z.object({
  email: z.string().trim().min(1, "Enter your e-mail").email("Enter a valid e-mail address").max(254),
  fullName: required("full name", 200),
  line1: required("address", 200),
  line2: z.string().trim().max(200, "At most 200 characters"),
  city: required("city", 100),
  postalCode: required("postal code", 20),
  countryCode: z
    .string()
    .trim()
    .regex(/^[A-Z]{2}$/, "Use the two-letter country code, e.g. TR"),
});

export type CheckoutForm = z.input<typeof checkoutSchema>;
export type CheckoutValues = z.output<typeof checkoutSchema>;
