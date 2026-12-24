import { useQuery } from "@tanstack/react-query";
import { ProblemAlert } from "../../components/ProblemAlert";
import { request } from "../../services/api/http";

type PhotoCredit = { image: string; product: string; title: string; author: string; license: string; licenseUrl: string; source: string };

/** Authors and licences of the product photos (public/catalog/credits.json). */
export function PhotoCreditsPage() {
  const credits = useQuery({
    queryKey: ["photo-credits"],
    queryFn: async () => (await request<PhotoCredit[]>("/catalog/credits.json")).data,
  });
  return (
    <section aria-labelledby="credits-heading">
      <h2 id="credits-heading">Photo credits</h2>
      <p>
        The photos come from Wikimedia Commons, scaled down. They show the brand or a similar piece, not always the exact
        item. This demo store is not connected to the brands or the photographers.
      </p>
      {credits.isPending && <p role="status">Loading credits…</p>}
      {credits.error && <ProblemAlert error={credits.error} context="The credits could not be loaded." />}
      <ul className="credits">
        {credits.data?.map((c) => (
          <li key={c.image}>
            {c.product}: <a href={c.source}>{c.title}</a> by {c.author},{" "}
            {c.licenseUrl ? <a href={c.licenseUrl}>{c.license}</a> : c.license}
          </li>
        ))}
      </ul>
    </section>
  );
}
