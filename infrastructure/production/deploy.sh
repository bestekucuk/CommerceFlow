#!/usr/bin/env bash
# Installs or updates CommerceFlow on this server. Repeatable: run it again after `git pull`.
#   bash infrastructure/production/deploy.sh <domain>     first time
#   bash infrastructure/production/deploy.sh              later
# Guide: infrastructure/production/README.md
source "$(dirname "$0")/lib.sh"

SERVICES="product order inventory payment customer pricing shipping notification"
PUBLISHERS="product order inventory payment customer pricing shipping"
APPS="product-service inventory-service payment-service customer-service pricing-service order-service shipping-service notification-service storefront-web admin-web"

for tool in docker python3 openssl curl; do command -v "$tool" >/dev/null || die "$tool is not installed (README.md, step 3)"; done
docker info >/dev/null 2>&1 || die "Docker is not reachable: is it running, and is $(id -un) in the group docker?"
docker compose version >/dev/null 2>&1 || die "the Docker Compose plugin is missing"

say "Settings (.env)"
if [ ! -f .env ]; then
    [ $# -ge 1 ] || die "first run: give the domain, e.g. deploy.sh myshop.duckdns.org"
    umask 077
    # every password of .env.example gets its own random value
    while IFS= read -r line; do
        case "$line" in
            '#'* | '') ;;
            *_PASSWORD=* | *_SECRET=*) echo "${line%%=*}=$(openssl rand -hex 24)" ;;
            *) echo "$line" ;;
        esac
    done < .env.example > .env.part
    {
        echo "KEYCLOAK_DB_PASSWORD=$(openssl rand -hex 24)"
        echo "COMPOSE_FILE=docker-compose.yml:$PROD/compose.yaml"
        echo "COMPOSE_PROFILES=apps"
        echo "SITE_DOMAIN=$1"
    } >> .env.part
    mv .env.part .env
    umask 022
    echo "created with random passwords"
elif [ -z "$(env_value SITE_DOMAIN)" ]; then
    die ".env exists but is not a server's (no SITE_DOMAIN). This script is not for a development machine."
elif [ $# -ge 1 ] && [ "$1" != "$(env_value SITE_DOMAIN)" ]; then
    sed -i "s/^SITE_DOMAIN=.*/SITE_DOMAIN=$1/" .env
    echo "domain changed"
fi
SITE_DOMAIN=$(env_value SITE_DOMAIN)
[[ "$SITE_DOMAIN" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || die "not a domain name: $SITE_DOMAIN"
for host in "$SITE_DOMAIN" "admin.$SITE_DOMAIN" "auth.$SITE_DOMAIN"; do
    ip=$(getent ahostsv4 "$host" | awk 'NR==1{print $1}') || true
    echo "$host -> ${ip:-NOT FOUND: point it to this server, or HTTPS will not work}"
done
python3 $PROD/render_realm.py "$SITE_DOMAIN" $PROD/generated
docker compose config --quiet

say "Build the images (first time: up to an hour on a small server)"
# one after the other: parallel Gradle builds need too much memory
for app in $APPS; do echo "- $app"; docker compose build --quiet "$app"; done

say "Data stores, Kafka and Keycloak"
docker compose up -d --wait --wait-timeout 600 postgres redis kafka schema-registry connect keycloak
docker compose run --rm kafka-init

say "Database migrations"
NETWORK=$(docker inspect "$(docker compose ps -q postgres)" --format '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{end}}')
for svc in $SERVICES; do
    echo "- $svc"
    password=$(env_value "${svc^^}_DB_MIGRATOR_PASSWORD")
    if [ -d "services/$svc-service/migrations" ]; then
        docker run --rm --network "$NETWORK" -v "$PWD/services/$svc-service/migrations:/migrations:ro" migrate/migrate:v4.18.1 \
            -path /migrations -database "postgres://${svc}_migrator:$password@postgres:5432/${svc}_db?sslmode=disable" up
    else
        FLYWAY_PASSWORD=$password docker run --rm --network "$NETWORK" -e FLYWAY_PASSWORD \
            -v "$PWD/services/$svc-service/src/main/resources/db/migration:/flyway/sql:ro" flyway/flyway:10.17.3 \
            "-url=jdbc:postgresql://postgres:5432/${svc}_db" "-user=${svc}_migrator" -locations=filesystem:/flyway/sql -connectRetries=10 -outputType=json migrate \
            | python3 -c 'import json,sys; r=json.load(sys.stdin); print("  applied", r["migrationsExecuted"]) if r.get("success") else sys.exit(str(r.get("error", r)))'
    fi
    case " $PUBLISHERS " in *" $svc "*)
        PGPASSWORD=$password docker compose exec -T -e PGPASSWORD postgres psql -X -q -t -A -v ON_ERROR_STOP=1 -h localhost \
            -U "${svc}_migrator" -d "${svc}_db" -v "cdc=${svc}_cdc" -v "pub=cf_${svc}_outbox" < infrastructure/postgres/post-migrate.sql ;;
    esac
done

say "Event schemas and outbox connectors"
python3 $PROD/register_schemas.py http://localhost:8090
for svc in $PUBLISHERS; do
    curl -fsS -m 60 -o /dev/null -X PUT -H 'Content-Type: application/json' \
        --data-binary "@infrastructure/debezium/connectors/$svc-outbox.json" "http://localhost:8093/connectors/$svc-outbox/config"
    echo "- $svc-outbox"
done

say "Sign-in addresses"
{
    for client in storefront-web admin-web; do
        printf 'cat > /tmp/client.json <<'"'JSON'"'\n%s\nJSON\n' "$(cat $PROD/generated/client-$client.json)"
        printf 'ID=$(kc get clients -r commerceflow -q clientId=%s --fields id --format csv --noquotes)\n' "$client"
        printf 'kc update "clients/$ID" -r commerceflow -f /tmp/client.json; rm /tmp/client.json; echo "- %s"\n' "$client"
    done
} | kc_admin

say "Services, web apps and HTTPS"
# shellcheck disable=SC2086
docker compose up -d --wait --wait-timeout 900 $APPS mailpit backup connect-watch caddy
# the proxy reads its file only at start
docker compose exec -T caddy caddy reload --config /etc/caddy/Caddyfile >/dev/null 2>&1 || docker compose restart caddy

bash $PROD/smoke.sh
