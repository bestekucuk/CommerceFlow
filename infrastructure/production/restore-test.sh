#!/usr/bin/env bash
# Proves that a backup can be restored: writes one, loads it into an empty throwaway PostgreSQL
# and compares the row counts of the service databases. The running site is not changed.
source "$(dirname "$0")/lib.sh"
name=commerceflow-restore-test
trap 'docker rm -f -v "$name" >/dev/null 2>&1 || true' EXIT

docker compose exec -T backup sh /etc/commerceflow/backup.sh once
file=$(docker compose exec -T backup sh -c 'ls -1t /backups/commerceflow-*.sql.gz | head -n 1')
docker run -d --name "$name" -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" postgres:16.4-alpine -c wal_level=logical >/dev/null
# the image restarts PostgreSQL once during its first start: wait for the TCP listener
for _ in $(seq 1 60); do docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres && break; sleep 1; done
# "role postgres already exists / cannot be dropped" is expected, anything else is not
docker compose exec -T backup gunzip -c "$file" | docker exec -i "$name" psql -X -q -U postgres -d postgres > /dev/null 2> /tmp/restore.log || true
errors=$(grep '^ERROR\|^psql.*ERROR' /tmp/restore.log | grep -v 'role "postgres" already exists\|current user cannot be dropped' || true)
rm -f /tmp/restore.log
[ -z "$errors" ] || die "restore reported: $errors"

count="SELECT coalesce(sum((xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM %I.%I', schemaname, tablename), false, true, '')))[1]::text::bigint), 0) || ' rows in ' || count(*) || ' tables' FROM pg_tables WHERE schemaname = 'public'"
for db in product order inventory payment customer pricing shipping notification keycloak; do
    restored=$(docker exec "$name" psql -X -q -t -A -U postgres -d "${db}_db" -c "$count")
    live=$(docker compose exec -T postgres psql -X -q -t -A -U postgres -d "${db}_db" -c "$count")
    echo "${db}_db: restored $restored (live now: $live)"
    [ "${restored#* rows in }" = "${live#* rows in }" ] || die "${db}_db: a table is missing in the backup"
done
echo "The backup can be restored: $file"
