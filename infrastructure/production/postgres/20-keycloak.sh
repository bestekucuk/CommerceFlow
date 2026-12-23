#!/usr/bin/env bash
# Runs once, on first start of an empty PostgreSQL volume, after 10-service-databases.sh:
# Keycloak's own database and role.
set -eo pipefail

: "${KEYCLOAK_DB_PASSWORD:?commerceflow init: KEYCLOAK_DB_PASSWORD is not set}"
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres -v pw="$KEYCLOAK_DB_PASSWORD" <<'SQL'
CREATE ROLE keycloak LOGIN PASSWORD :'pw';
CREATE DATABASE keycloak_db OWNER keycloak;
REVOKE ALL ON DATABASE keycloak_db FROM PUBLIC;
SQL
echo "commerceflow init: keycloak_db done"
