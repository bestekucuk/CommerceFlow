<#
.SYNOPSIS
  Creates a back-office account in the local Keycloak and gives it staff roles. It gets a
  random one-time password, shown once; Keycloak asks for a new one at the first sign-in.
  Roles can be added later only to an account that is staff already: anybody can register any
  address in the store, so a self-registered account is refused.
.EXAMPLE
  powershell -File infrastructure/scripts/create-staff-user.ps1 -Email staff@example.com
  powershell -File infrastructure/scripts/create-staff-user.ps1 -Email price@example.com -Roles pricing-admin,catalog-admin
#>
param(
    [Parameter(Mandatory = $true)][ValidatePattern('^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+$')][string]$Email,
    [ValidatePattern('^[A-Za-z0-9 .-]{1,60}$')][string]$FirstName = 'Store',
    [ValidatePattern('^[A-Za-z0-9 .-]{1,60}$')][string]$LastName = 'Staff',
    [string[]]$Roles = @('catalog-admin', 'pricing-admin', 'inventory-admin', 'order-admin')
)
. "$PSScriptRoot/lib/infra.ps1"

$Roles = @($Roles -split ',' | ForEach-Object { $_.Trim() }) # "a,b" arrives as one string with -File
$known = 'catalog-admin', 'pricing-admin', 'inventory-admin', 'order-admin'
if ($Roles | Where-Object { $known -cnotcontains $_ }) { throw "Use roles from: $($known -join ', ')" }

$user = $Email.ToLowerInvariant()
$password = New-RandomSecret 15
$roleArgs = ($Roles | ForEach-Object { "--rolename $_" }) -join ' '
$out = Invoke-KcAdmin @"
R=commerceflow
FOUND=`$(kc get users -r `$R -q username='$user' -q exact=true --fields id --format csv --noquotes 2>/dev/null)
EXISTING=" `$(kc get roles -r `$R --fields name --format csv --noquotes 2>/dev/null | tr '\n' ' ')"
for ROLE in $($Roles -join ' '); do case "`$EXISTING" in *" `$ROLE "*) ;; *) exit 1;; esac; done
if [ -n "`$FOUND" ] && ! kc get-roles -r `$R --uusername '$user' 2>/dev/null | grep -qE '"(catalog|pricing|inventory|order)-admin"'; then
  echo NOT_STAFF; exit 1
fi
if [ -z "`$FOUND" ]; then
  NEW=`$(kc create users -r `$R -i -s username='$user' -s email='$user' -s emailVerified=true -s enabled=true -s firstName='$FirstName' -s lastName='$LastName' 2>/dev/null)
  { kc set-password -r `$R --username '$user' --new-password '$password' --temporary && kc add-roles -r `$R --uusername '$user' $roleArgs; } || { kc delete "users/`$NEW" -r `$R; exit 1; } # no half-created account
  echo CREATED
else
  kc add-roles -r `$R --uusername '$user' $roleArgs
fi
"@
$failed = $LASTEXITCODE -ne 0
if ($out -contains 'NOT_STAFF') { Write-Host "$user is a customer account, which anybody could have registered. Use another address for staff." -ForegroundColor Red; exit 1 }
if ($failed) { Write-Host 'The account was not set up. Run infrastructure/scripts/keycloak-apply.ps1 first if roles are missing.' -ForegroundColor Red; exit 1 }
if ($out -contains 'CREATED') {
    Write-Host "Created $user with: $($Roles -join ', ')" -ForegroundColor Green
    Write-Host "One-time password (shown only now): $password"
} else {
    Write-Host "$user already exists; added: $($Roles -join ', ')" -ForegroundColor Green
}
Write-Host 'Sign in at http://localhost:7173'
