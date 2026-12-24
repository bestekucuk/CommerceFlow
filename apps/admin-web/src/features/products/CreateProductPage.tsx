import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useFieldArray, useForm } from "react-hook-form";
import { Link, useNavigate } from "react-router-dom";
import { ApiError } from "../../services/api/http";
import { createProduct } from "../../services/api/productApi";
import { ProblemAlert } from "../../components/ProblemAlert";
import { createProductSchema, type CreateProductForm, type CreateProductValues } from "./productSchema";

const OPTIONAL_FIELDS = [
  { field: "brand", label: "Brand", placeholder: "e.g. Fendi" },
  { field: "seller", label: "Shop", placeholder: "e.g. Carrie's Closet" },
  { field: "imageUrl", label: "Photo", placeholder: "/catalog/trail-shoe.jpg" },
] as const;

export function CreateProductPage() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const form = useForm<CreateProductForm, unknown, CreateProductValues>({
    resolver: zodResolver(createProductSchema),
    defaultValues: { name: "", description: "", brand: "", seller: "", imageUrl: "", skus: [{ sku: "", name: "" }] },
  });
  const { fields, append, remove } = useFieldArray({ control: form.control, name: "skus" });
  const errors = form.formState.errors;

  const create = useMutation({
    mutationFn: (values: CreateProductValues) =>
      createProduct({
        name: values.name,
        description: values.description.trim() === "" ? null : values.description,
        brand: values.brand || null,
        seller: values.seller || null,
        imageUrl: values.imageUrl || null,
        skus: values.skus,
      }),
    onSuccess: (product) => {
      queryClient.setQueryData(["product", product.id], product);
      void queryClient.invalidateQueries({ queryKey: ["products"] });
      navigate(`/products/${product.id}`);
    },
  });

  const duplicateSku = create.error instanceof ApiError && create.error.status === 409;
  const duplicateDetail = create.error instanceof ApiError ? create.error.problem?.detail : undefined;


  return (
    <section aria-labelledby="create-heading">
      <Link to="/products" className="breadcrumb">
        ← Products
      </Link>
      <div className="page-header">
        <div>
          <h2 id="create-heading">New product</h2>
          <p>The product starts as DRAFT. Set prices and stock per SKU after creating it.</p>
        </div>
      </div>
      <form onSubmit={form.handleSubmit((values) => create.mutate(values))} noValidate className="card">
        <div className="field">
          <label htmlFor="product-name">Name</label>
          <input
            id="product-name"
            placeholder="e.g. Trail Shoe"
            aria-invalid={!!errors.name}
            aria-describedby={errors.name ? "product-name-error" : undefined}
            {...form.register("name")}
          />
          {errors.name && (
            <p id="product-name-error" className="field-error">
              {errors.name.message}
            </p>
          )}
        </div>

        <div className="field">
          <label htmlFor="product-description">Description (optional)</label>
          <textarea
            id="product-description"
            rows={3}
            placeholder="What makes this product worth buying?"
            aria-invalid={!!errors.description}
            {...form.register("description")}
          />
          {errors.description && <p className="field-error">{errors.description.message}</p>}
        </div>

        {OPTIONAL_FIELDS.map(({ field, label, placeholder }) => (
          <div className="field" key={field}>
            <label htmlFor={`product-${field}`}>{label} (optional)</label>
            <input
              id={`product-${field}`}
              placeholder={placeholder}
              aria-invalid={!!errors[field]}
              aria-describedby={errors[field] ? `product-${field}-error` : undefined}
              {...form.register(field)}
            />
            {errors[field] && (
              <p id={`product-${field}-error`} className="field-error">
                {errors[field]?.message}
              </p>
            )}
          </div>
        ))}

        <fieldset>
          <legend>SKUs</legend>
          <p className="hint" style={{ marginTop: 0, marginBottom: "0.9rem" }}>
            Each sellable variant (size, colour) is a SKU. Codes are unique across the catalog.
          </p>
          {fields.map((field, index) => {
            const skuError = errors.skus?.[index]?.sku;
            const nameError = errors.skus?.[index]?.name;
            return (
              <div key={field.id} className="sku-row">
                <div>
                  <label htmlFor={`sku-code-${index}`}>SKU code {index + 1}</label>
                  <input
                    id={`sku-code-${index}`}
                    placeholder="SHOE-42"
                    style={{ fontFamily: "var(--mono)" }}
                    aria-invalid={!!skuError}
                    aria-describedby={skuError ? `sku-code-${index}-error` : undefined}
                    {...form.register(`skus.${index}.sku`, {
                      setValueAs: (v: string) => v.toUpperCase(),
                    })}
                  />
                  {skuError && (
                    <p id={`sku-code-${index}-error`} className="field-error">
                      {skuError.message}
                    </p>
                  )}
                </div>
                <div>
                  <label htmlFor={`sku-name-${index}`}>SKU name {index + 1}</label>
                  <input
                    id={`sku-name-${index}`}
                    placeholder="Size 42"
                    aria-invalid={!!nameError}
                    aria-describedby={nameError ? `sku-name-${index}-error` : undefined}
                    {...form.register(`skus.${index}.name`)}
                  />
                  {nameError && (
                    <p id={`sku-name-${index}-error`} className="field-error">
                      {nameError.message}
                    </p>
                  )}
                </div>
                <button
                  type="button"
                  className="ghost"
                  onClick={() => remove(index)}
                  disabled={fields.length === 1}
                  aria-label={`Remove SKU ${index + 1}`}
                >
                  Remove
                </button>
              </div>
            );
          })}
          {errors.skus?.root?.message && <p className="field-error">{errors.skus.root.message}</p>}
          {errors.skus?.message && <p className="field-error">{errors.skus.message}</p>}
          <p>
            <button
              type="button"
              className="secondary"
              onClick={() => append({ sku: "", name: "" })}
              disabled={fields.length >= 100}
            >
              <span aria-hidden="true">+</span> Add SKU
            </button>
          </p>
        </fieldset>

        {create.error &&
          (duplicateSku ? (
            <div role="alert" className="alert alert-error">
              One of these SKU codes already exists on another product. SKU codes are unique across the catalog.
              {duplicateDetail && <div>{duplicateDetail}</div>}
            </div>
          ) : (
            <ProblemAlert error={create.error} context="The product was not created." />
          ))}

        <div className="row" style={{ justifyContent: "flex-end" }}>
          <Link to="/products" className="button secondary">
            Cancel
          </Link>
          <button type="submit" disabled={create.isPending}>
            {create.isPending ? "Creating…" : "Create product"}
          </button>
        </div>
      </form>
    </section>
  );
}
