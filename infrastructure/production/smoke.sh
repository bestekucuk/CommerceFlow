#!/usr/bin/env bash
# Checks the running site from the outside addresses. CURL_OPTS=-k accepts a test certificate.
source "$(dirname "$0")/lib.sh"
SITE_DOMAIN=$(env_value SITE_DOMAIN)
failed=0

# check <name> <expected status> <url> [text the answer must contain]
check() {
    local code body
    body=$(mktemp)
    for _ in $(seq 1 12); do
        # shellcheck disable=SC2086
        code=$(curl ${CURL_OPTS:-} -s -m 15 -o "$body" -w '%{http_code}' "$3") || true
        if [ "$code" = "$2" ] && { [ -z "${4:-}" ] || grep -qF -- "$4" "$body"; }; then
            echo "ok    $1"; rm -f "$body"; return
        fi
        sleep 5 # the first certificate takes a moment
    done
    echo "FAIL  $1: got ${code:-nothing}, expected $2 ${4:+with \"$4\"} ($3)"
    rm -f "$body"
    failed=1
}

say "Check https://$SITE_DOMAIN"
check "store opens" 200 "https://$SITE_DOMAIN/" "<div id=\"root\">"
check "product list" 200 "https://$SITE_DOMAIN/api/product/v1/products"
check "back office opens" 200 "https://admin.$SITE_DOMAIN/" "<div id=\"root\">"
check "sign-in answers with this address" 200 "https://auth.$SITE_DOMAIN/realms/commerceflow/.well-known/openid-configuration" "\"issuer\":\"https://auth.$SITE_DOMAIN/realms/commerceflow\""
check "order list needs a sign-in" 401 "https://$SITE_DOMAIN/api/order/v1/orders"
check "Keycloak admin is closed" 404 "https://auth.$SITE_DOMAIN/admin/"
check "Keycloak master realm is closed" 404 "https://auth.$SITE_DOMAIN/realms/master"
check "service internals are closed" 404 "https://$SITE_DOMAIN/api/order/actuator/health"

bad=$(curl -fsS -m 20 'http://localhost:8093/connectors?expand=status' | python3 -c '
import json, sys
c = json.load(sys.stdin)
print(*sorted(n for n, v in c.items() if not v["status"]["tasks"] or any(t["state"] != "RUNNING" for t in v["status"]["tasks"])))
print(len(c), file=sys.stderr)' 2>/dev/null) || bad="Kafka Connect does not answer"
if [ -z "$bad" ]; then echo "ok    outbox connectors run"; else echo "FAIL  outbox connectors: $bad"; failed=1; fi

[ "$failed" = 0 ] && echo "The site is up: https://$SITE_DOMAIN" || die "some checks failed; look at: docker compose ps, docker compose logs <service>"
