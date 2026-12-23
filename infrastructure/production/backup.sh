#!/bin/sh
# backup.sh once   writes one dump of all databases and roles to /backups
# backup.sh loop   the same, once a day
# The dumps hold customer data and password hashes: readable by root only. They are on the
# server's own disk, so copy them elsewhere regularly (README.md, "Backups").
set -eu
KEEP=7
umask 077

backup() {
    file="/backups/commerceflow-$(date -u +%Y%m%dT%H%M%SZ).sql"
    # no pipe: a failed dump must not look like a good, short one
    if pg_dumpall --clean --if-exists > "$file.part" && gzip "$file.part"; then
        mv "$file.part.gz" "$file.gz"
        echo "backup written: $file.gz ($(du -h "$file.gz" | cut -f1))"
        # the newest $KEEP stay; only files with this script's own name pattern are removed
        ls -1t /backups/commerceflow-*.sql.gz | tail -n +$((KEEP + 1)) | while read -r old; do rm "$old"; done
    else
        rm -f "$file.part" "$file.part.gz"
        echo "backup FAILED" >&2
        return 1
    fi
}

case "${1:-once}" in
    once) backup ;;
    loop) while true; do backup || true; sleep 86400; done ;;
    *) echo "usage: backup.sh once|loop" >&2; exit 2 ;;
esac
