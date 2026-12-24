#!/usr/bin/env bash
# Fills the running store with the demo catalog (products.json): four shops, prices and stock.
#   bash infrastructure/demo-catalog/seed.sh
# Works on the server and on a development machine. Repeatable: existing products, prices and
# counted stock are not changed. It signs in with a temporary Keycloak client, deleted at the end.
source "$(dirname "$0")/../production/lib.sh"

client="seed-$(openssl rand -hex 6)"
secret=$(openssl rand -hex 24)
# also what an interrupted earlier run left behind
remove_clients() {
    kc_admin <<'KC' || echo "WARNING: temporary Keycloak clients (seed-...) could not be deleted; run this script again" >&2
kc get clients -r commerceflow --fields id,clientId --format csv --noquotes | while IFS=, read -r id name; do
    case "$name" in seed-*) kc delete "clients/$id" -r commerceflow </dev/null ;; esac
done
KC
}
trap remove_clients EXIT
trap 'exit 130' INT TERM HUP

say "Temporary staff client"
mappers=$(for s in product pricing inventory; do
    printf '{"name":"audience %s","protocol":"openid-connect","protocolMapper":"oidc-audience-mapper","config":{"included.custom.audience":"%s-service","access.token.claim":"true"}},' "$s" "$s"
done)
kc_admin <<KC
F=\$(mktemp)
cat > "\$F" <<'JSON'
{"clientId":"$client","enabled":true,"publicClient":false,"standardFlowEnabled":false,"directAccessGrantsEnabled":false,"serviceAccountsEnabled":true,"fullScopeAllowed":true,"secret":"$secret","protocolMappers":[${mappers%,}]}
JSON
kc create clients -r commerceflow -f "\$F" >/dev/null 2>&1 || { rm -f "\$F"; echo 'client not created' >&2; exit 1; }
rm -f "\$F"
kc add-roles -r commerceflow --uusername service-account-$client --rolename catalog-admin --rolename pricing-admin --rolename inventory-admin
KC

say "Products, prices and stock"
TOKEN_URL=http://127.0.0.1:8180/realms/commerceflow/protocol/openid-connect/token CLIENT_ID=$client CLIENT_SECRET=$secret \
    python3 infrastructure/demo-catalog/seed.py
