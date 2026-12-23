# Shared by the scripts of this folder. Source it; it changes to the repository root.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
PROD=infrastructure/production

say() { printf '\n== %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
# value of one name in .env, without running the file as code
env_value() { sed -n "s/^$1=//p" .env | tail -n 1; }

# Runs a bash script (stdin) in the keycloak container, signed in as the bootstrap admin.
kc_admin() {
    { cat <<'KC'
set -euo pipefail
CFG=$(mktemp); trap 'rm -f "$CFG"' EXIT
kc() { /opt/keycloak/bin/kcadm.sh "$@" --config "$CFG"; }
KC_CLI_PASSWORD="$KC_BOOTSTRAP_ADMIN_PASSWORD" kc config credentials --server http://localhost:8080 --realm master --user "$KC_BOOTSTRAP_ADMIN_USERNAME" >/dev/null 2>&1 || { echo 'Keycloak admin sign-in failed' >&2; exit 1; }
KC
      cat; } | docker compose exec -T keycloak bash -c 'f=$(mktemp); cat > "$f"; rc=0; bash "$f" </dev/null || rc=$?; rm -f "$f"; exit $rc'
}
