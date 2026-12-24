# Demo catalog

Four fictional shops in the style of the four friends of *Sex and the City*, with products of real
fashion brands (CF-096). For the demo store only: nothing is sold, and there is no connection to the
brands, the series or its makers.

| File | What |
|---|---|
| `products.json` | products, brand, shop, photo, price (TRY) and stock per SKU |
| `seed.sh` | loads them into the running system through the APIs, on the server or locally |
| `../../apps/storefront-web/public/catalog/` | the photos and `credits.json` (author, licence, source) |

```bash
bash infrastructure/demo-catalog/seed.sh
```

It can be repeated: what exists stays as it is, so prices and stock changed in the back office are
kept. It signs in with a temporary Keycloak client that is deleted at the end.

## Photos

All photos come from Wikimedia Commons under a free licence that allows reuse (CC0, public domain,
CC BY, CC BY-SA). The store lists them under **Photo credits**; a new photo needs an entry in
`credits.json`. Do not copy photos from brand or shop websites, and no pictures of the actors.
