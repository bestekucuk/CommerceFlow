import type { CSSProperties } from "react";

/** Stable hue from a string, so a product always gets the same colours. */
export function hueOf(seed: string): number {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) hash = (hash * 31 + seed.charCodeAt(i)) % 360;
  return hash;
}

function initials(name: string): string {
  const words = name.trim().split(/[\s-]+/).filter(Boolean);
  return words
    .slice(0, 2)
    .map((w) => w[0]?.toUpperCase() ?? "")
    .join("");
}

/**
 * Decorative placeholder until products have images (product-service has no media yet).
 * Hidden from assistive technology; the product name is always shown as text next to it.
 */
export function ProductVisual({ name, large = false }: { name: string; large?: boolean }) {
  const h = hueOf(name);
  const style = { "--h": h, "--h2": (h + 40) % 360 } as CSSProperties;
  return (
    <div className={large ? "visual large" : "visual"} style={style} aria-hidden="true">
      {initials(name)}
    </div>
  );
}
