import { z } from "zod";

// Mirrors CreateProductRequest in contracts/openapi/product-service.v1.yaml.
export const SKU_PATTERN = /^[A-Z0-9][A-Z0-9-]{2,39}$/;

export const skuSchema = z.object({
  sku: z
    .string()
    .trim()
    .regex(SKU_PATTERN, "3-40 characters: A-Z, 0-9 and hyphen, starting with a letter or digit"),
  name: z.string().trim().min(1, "Enter a SKU name").max(200, "At most 200 characters"),
});

const label = z.string().trim().max(100, "At most 100 characters");

export const createProductSchema = z
  .object({
    name: z.string().trim().min(1, "Enter a product name").max(200, "At most 200 characters"),
    description: z.string().max(4000, "At most 4000 characters"),
    brand: label,
    seller: label,
    imageUrl: z
      .string()
      .trim()
      .max(200, "At most 200 characters")
      .regex(/^(\/catalog\/[a-z0-9][a-z0-9-]*\.(jpg|png|webp))?$/, "A photo of the store, e.g. /catalog/trail-shoe.jpg"),
    skus: z.array(skuSchema).min(1, "Add at least one SKU").max(100, "At most 100 SKUs"),
  })
  .superRefine((value, ctx) => {
    const seen = new Set<string>();
    value.skus.forEach((s, index) => {
      if (seen.has(s.sku)) {
        ctx.addIssue({
          code: "custom",
          path: ["skus", index, "sku"],
          message: "SKU codes must be unique",
        });
      }
      seen.add(s.sku);
    });
  });

export type CreateProductForm = z.input<typeof createProductSchema>;
export type CreateProductValues = z.output<typeof createProductSchema>;
