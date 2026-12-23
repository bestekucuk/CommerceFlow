#!/usr/bin/env bash
# Creates a back-office account with a one-time password, shown once.
#   bash infrastructure/production/create-staff.sh me@example.com [First] [Last]
# Same rule as create-staff-user.ps1: an address that is already registered is refused,
# because anybody can register any address in the store.
source "$(dirname "$0")/lib.sh"
email=${1:-}; first=${2:-Store}; last=${3:-Staff}
[[ "$email" =~ ^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+$ ]] || die "usage: create-staff.sh <e-mail> [first name] [last name]"
[[ "$first$last" =~ ^[A-Za-z0-9.-]{1,60}$ ]] || die "use plain letters in the names"
email=${email,,}
password=$(openssl rand -hex 10)

kc_admin <<KC
if [ -n "\$(kc get users -r commerceflow -q username='$email' -q exact=true --fields id --format csv --noquotes)" ]; then
    echo 'This address already has an account. Use another one for staff.' >&2; exit 1
fi
ID=\$(kc create users -r commerceflow -i -s username='$email' -s email='$email' -s emailVerified=true -s enabled=true -s firstName='$first' -s lastName='$last')
{ kc set-password -r commerceflow --username '$email' --new-password '$password' --temporary &&
  kc add-roles -r commerceflow --uusername '$email' --rolename catalog-admin --rolename pricing-admin --rolename inventory-admin --rolename order-admin; } ||
  { kc delete "users/\$ID" -r commerceflow; exit 1; } # no half-created account
KC
echo "Created $email"
echo "One-time password (shown only now): $password"
echo "Sign in at https://admin.$(env_value SITE_DOMAIN)"
