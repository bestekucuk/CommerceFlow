<#
.SYNOPSIS
  Brings a realm that already exists up to date with infrastructure/keycloak/realm-commerceflow.json:
  missing realm roles, the clients and their role scopes. Keycloak imports that file only when
  the realm does not exist yet, so run this after pulling a change to it. Repeatable; users,
  passwords and role assignments are not touched.
.EXAMPLE
  powershell -File infrastructure/scripts/keycloak-apply.ps1
#>
. "$PSScriptRoot/lib/infra.ps1"

$realm = Get-Content -Raw -Encoding UTF8 (Join-Path $script:Root 'infrastructure/keycloak/realm-commerceflow.json') | ConvertFrom-Json
$name = '^[a-z0-9-]+$'
$sh = "R=$($realm.realm)`n"
foreach ($role in $realm.roles.realm | Where-Object { -not $_.composite }) {
    if ($role.name -notmatch $name) { throw "Unexpected role name: $($role.name)" }
    $sh += "kc get roles/$($role.name) -r `$R >/dev/null 2>&1 || { kc create roles -r `$R -s name=$($role.name) >/dev/null 2>&1; echo 'created role $($role.name)'; }`n"
}
foreach ($client in $realm.clients) {
    $id = $client.clientId
    if ($id -notmatch $name) { throw "Unexpected client id: $id" }
    $json = $client | ConvertTo-Json -Depth 20
    $roles = @(($realm.scopeMappings | Where-Object { $_.client -eq $id }).roles) -join ' '
    $sh += @"
cat > "`$TMP/client.json" <<'CLIENT_JSON'
$json
CLIENT_JSON
CID=`$(kc get clients -r `$R -q clientId=$id --fields id --format csv --noquotes 2>/dev/null)
if [ -z "`$CID" ]; then
  CID=`$(kc create clients -r `$R -f "`$TMP/client.json" -i 2>/dev/null); echo 'created client $id'
else
  kc update "clients/`$CID" -r `$R -f "`$TMP/client.json"; echo 'updated client $id'
fi
for ROLE in `$(kc get "clients/`$CID/scope-mappings/realm" -r `$R --fields name --format csv --noquotes 2>/dev/null); do
  case " $roles " in *" `$ROLE "*) continue;; esac
  { echo '['; kc get "roles/`$ROLE" -r `$R 2>/dev/null; echo ']'; } > "`$TMP/roles.json"
  kc delete "clients/`$CID/scope-mappings/realm" -r `$R -f "`$TMP/roles.json" >/dev/null 2>&1; echo "removed role scope `$ROLE from $id"
done
for ROLE in $roles; do
  { echo '['; kc get "roles/`$ROLE" -r `$R 2>/dev/null; echo ']'; } > "`$TMP/roles.json"
  kc create "clients/`$CID/scope-mappings/realm" -r `$R -f "`$TMP/roles.json" >/dev/null 2>&1
done

"@
}
# the last line proves that the script arrived in the container and ran to its end
$out = @(Invoke-KcAdmin ($sh + "echo REALM_APPLIED`n"))
$out | Where-Object { $_ -ne 'REALM_APPLIED' }
if ($LASTEXITCODE -ne 0 -or $out -notcontains 'REALM_APPLIED') { Write-Host 'Keycloak was not updated completely. Is it running and healthy?' -ForegroundColor Red; exit 1 }
Write-Host 'Keycloak realm is up to date.' -ForegroundColor Green
