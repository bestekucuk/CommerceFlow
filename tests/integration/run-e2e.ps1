<#
.SYNOPSIS
  Runs the cross-service E2E tests (build tag e2e) inside the Compose network, so they
  reach services by their container names. For the staff operations it creates temporary
  Keycloak clients (one staff, two customers) with a random secret and deletes them afterwards. Needs the stack and the apps profile running:
    infrastructure/scripts/up.ps1
    infrastructure/scripts/migrate.ps1 -Service product; -Service inventory; -Service payment; -Service order; -Service shipping; -Service customer
    infrastructure/scripts/register-schemas.ps1
    docker compose --profile apps up -d --build product-service inventory-service payment-service pricing-service order-service shipping-service customer-service
    infrastructure/scripts/register-connectors.ps1 -Service product; -Service inventory; -Service payment; -Service order; -Service shipping; -Service customer
  The order saga test also needs shipping-service with CARRIER=fake and FAKE_CARRIER_STEP=10s
  (the Compose default): a confirmed order must reach shipment DELIVERED within 90 s.
  TestOrderCancellation (CF-062) also needs order-service with the cancellation API and the CF-062
  versions of shipping, payment and inventory. The staff client created here carries order-admin, which
  cancelling other customers' orders needs. Run it alone with -Run TestOrderCancellation.
  TestNotificationMails (CF-063) also needs Mailpit and notification-service (E2E_MAILPIT_URL, default
  http://mailpit:8025). The e-mail of client -a is unique per run, so no change to the clients was needed.
  For a stack without tracing (infrastructure/production) set E2E_TRACING=off: only the trace checks are left out.
.EXAMPLE
  powershell -File tests/integration/run-e2e.ps1
#>
param([string]$Run = '')
. (Join-Path $PSScriptRoot '../../infrastructure/scripts/lib/infra.ps1')

$mount = $script:Root -replace '\\', '/'
$client = 'e2e-' + [guid]::NewGuid().ToString('N').Substring(0, 12)
$secret = New-RandomSecret
$mappers = (('product', 'pricing', 'inventory', 'order', 'customer') | ForEach-Object {
    '{"name":"audience ' + $_ + '","protocol":"openid-connect","protocolMapper":"oidc-audience-mapper","config":{"included.custom.audience":"' + $_ + '-service","access.token.claim":"true"}}'
}) -join ','
$json = '{"clientId":"CLIENT_ID","enabled":true,"publicClient":false,"standardFlowEnabled":false,"directAccessGrantsEnabled":false,"serviceAccountsEnabled":true,"fullScopeAllowed":true,"secret":"' + $secret + '","protocolMappers":[' + $mappers + ']}'

$code = 1
try {
    Invoke-KcAdmin @"
cat > "`$TMP/client.json" <<'CLIENT_JSON'
$json
CLIENT_JSON
for ID in $client $client-a $client-b; do
  sed "s/CLIENT_ID/`$ID/" "`$TMP/client.json" > "`$TMP/one.json"
  kc create clients -r commerceflow -f "`$TMP/one.json" >/dev/null 2>&1
done
for ID in $client-a $client-b; do kc add-roles -r commerceflow --uusername "service-account-`$ID" --rolename customer; done
# customer-service takes the e-mail from the token
SA=`$(kc get users -r commerceflow -q username=service-account-$client-a -q exact=true --fields id --format csv --noquotes 2>/dev/null)
kc update "users/`$SA" -r commerceflow -s email=$client@example.com
kc add-roles -r commerceflow --uusername service-account-$client --rolename catalog-admin --rolename pricing-admin --rolename inventory-admin --rolename order-admin
# Even for a staff member the store's tokens carry no staff role (client scope), the back office's do.
SA=`$(kc get users -r commerceflow -q username=service-account-$client -q exact=true --fields id --format csv --noquotes 2>/dev/null)
for APP in storefront-web admin-web; do
  CID=`$(kc get clients -r commerceflow -q clientId=`$APP --fields id --format csv --noquotes 2>/dev/null)
  kc get "clients/`$CID/evaluate-scopes/generate-example-access-token?userId=`$SA&scope=openid" -r commerceflow > "`$TMP/`$APP.json" 2>/dev/null
done
grep -q '"customer"' "`$TMP/storefront-web.json" && ! grep -q -- '-admin"' "`$TMP/storefront-web.json" || { echo 'FAIL: roles in a storefront token' >&2; exit 1; }
grep -q '"catalog-admin"' "`$TMP/admin-web.json" || { echo 'FAIL: roles in an admin-web token' >&2; exit 1; }
echo 'PASS: storefront tokens carry no staff roles'
"@
    if ($LASTEXITCODE -ne 0) { throw 'Keycloak test clients could not be created or checked (run infrastructure/scripts/keycloak-apply.ps1 first)' }

    $env:MSYS_NO_PATHCONV = '1'
    $env:E2E_CLIENT_ID = $client
    $env:E2E_CLIENT_SECRET = $secret
    $filter = if ($Run) { "-run $Run" } else { '' }
    & docker run --rm --network commerceflow_default -e E2E_CLIENT_ID -e E2E_CLIENT_SECRET -e E2E_TRACING `
        -v "${mount}:/repo" -w /repo/tests/integration `
        -v commerceflow-go-mod:/go/pkg/mod -v commerceflow-go-build:/root/.cache/go-build `
        golang:1.26.12 sh -c "go mod tidy && go vet -tags=e2e ./... && go test -tags=e2e -count=1 -v $filter ./..."
    $code = $LASTEXITCODE
} finally {
    $env:E2E_CLIENT_SECRET = $null
    Invoke-KcAdmin @"
for ID in $client $client-a $client-b; do
  CID=`$(kc get clients -r commerceflow -q clientId=`$ID --fields id --format csv --noquotes 2>/dev/null)
  [ -z "`$CID" ] || kc delete "clients/`$CID" -r commerceflow
done
"@
}
exit $code
