import { useState, type CSSProperties } from "react";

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

type ProductVisualProps = { name: string; imageUrl?: string | null; large?: boolean };

/**
 * The product photo, or a coloured placeholder with initials when there is none or it does not load.
 * Decorative: the product name is always shown as text next to it.
 */
export function ProductVisual({ name, imageUrl, large = false }: ProductVisualProps) {
  const [failedUrl, setFailedUrl] = useState<string | null>(null);
  if (imageUrl && imageUrl !== failedUrl) {
    return (
      <div className={large ? "visual photo large" : "visual photo"}>
        <img src={imageUrl} alt="" loading={large ? "eager" : "lazy"} onError={() => setFailedUrl(imageUrl)} />
      </div>
    );
  }
  const h = hueOf(name);
  const style = { "--h": h, "--h2": (h + 40) % 360 } as CSSProperties;
  return (
    <div className={large ? "visual large" : "visual"} style={style} aria-hidden="true">
      {initials(name)}
    </div>
  );
}
