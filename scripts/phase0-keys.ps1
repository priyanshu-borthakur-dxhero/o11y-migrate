<#
.SYNOPSIS
  Phase 0 helper: stores the New Relic and Datadog keys, from a masked prompt
  (never echoed, never printed, never sent anywhere).

  Default      : keys go to a file in the Code folder, locked to your Windows
                 user with icacls (owner only):  <Code>\.o11y-migrate-keys.env
  -UseEnvVars  : keys go to USER environment variables instead.

.EXAMPLE
  .\scripts\phase0-keys.ps1               # prompt for every missing key
  .\scripts\phase0-keys.ps1 -Check        # report what is set (length only)
  .\scripts\phase0-keys.ps1 -Reset        # re-enter all keys
  . .\scripts\load-keys.ps1               # load the file into THIS terminal
#>
[CmdletBinding()]
param(
    [switch]$Check,
    [switch]$Reset,
    [switch]$UseEnvVars,
    [string]$File = ''
)
if (-not $File) { $File = Join-Path (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path))) '.o11y-migrate-keys.env' }

$ErrorActionPreference = 'Stop'

$keys = @(
    @{ Name = 'NEW_RELIC_USER_KEY';    Desc = 'NR User key (read-only NerdGraph for the tool)'; Test = { param($v) $v -match '^NRAK-[A-Z0-9]{27}$' } },
    @{ Name = 'NEW_RELIC_API_KEY';     Desc = 'NR User key again (the Terraform provider reads this name)'; Test = { param($v) $v -match '^NRAK-[A-Z0-9]{27}$' } },
    @{ Name = 'NEW_RELIC_LICENSE_KEY'; Desc = 'NR License key (for the agents)'; Test = { param($v) $v.Length -eq 40 } },
    @{ Name = 'DD_API_KEY';            Desc = 'Datadog API key (DxHero Technology org)'; Test = { param($v) $v -match '^[0-9a-f]{32}$' } },
    @{ Name = 'DD_APP_KEY';            Desc = 'Datadog application key of service account o11y-migrate-test'; Test = { param($v) $v.Length -eq 40 } }
)

function Get-Plain([securestring]$s) {
    $b = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($s)
    try { [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b) }
    finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b) }
}

# ---- storage backends -------------------------------------------------------
function Read-Store {
    $h = [ordered]@{}
    if ($UseEnvVars) {
        foreach ($k in $keys) {
            $v = [Environment]::GetEnvironmentVariable($k.Name, 'User')
            if ($v) { $h[$k.Name] = $v }
        }
    } elseif (Test-Path -LiteralPath $File) {
        foreach ($line in Get-Content -LiteralPath $File) {
            if ($line -match '^\s*([A-Z0-9_]+)\s*=\s*(.*)\s*$') { $h[$Matches[1]] = $Matches[2] }
        }
    }
    return $h
}

function Write-Store($h) {
    if ($UseEnvVars) {
        foreach ($k in $keys) {
            if ($h.Contains($k.Name)) { [Environment]::SetEnvironmentVariable($k.Name, $h[$k.Name], 'User') }
        }
        return
    }
    # Create the file empty and lock it BEFORE any secret is written to it.
    if (-not (Test-Path -LiteralPath $File)) { New-Item -ItemType File -Path $File -Force | Out-Null }
    & icacls.exe $File /inheritance:r /grant:r "$($env:USERNAME):(R,W)" | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "icacls failed; refusing to write keys to an unlocked file" }
    $lines = foreach ($k in $keys) { if ($h.Contains($k.Name)) { '{0}={1}' -f $k.Name, $h[$k.Name] } }
    Set-Content -LiteralPath $File -Value $lines -Encoding ascii
}

$store = Read-Store
$where = if ($UseEnvVars) { 'user environment variables' } else { $File }

if ($Check) {
    Write-Host "Storage: $where"
    foreach ($k in $keys) {
        if ($store.Contains($k.Name)) { '{0,-22} set ({1} chars)' -f $k.Name, $store[$k.Name].Length }
        else                          { '{0,-22} MISSING' -f $k.Name }
    }
    return
}

foreach ($k in $keys) {
    if ($store.Contains($k.Name) -and -not $Reset) { Write-Host ("{0}: already set, skipping" -f $k.Name); continue }

    # NEW_RELIC_API_KEY is the same value as the user key: reuse it, no second prompt.
    if ($k.Name -eq 'NEW_RELIC_API_KEY' -and $store.Contains('NEW_RELIC_USER_KEY')) {
        $store[$k.Name] = $store['NEW_RELIC_USER_KEY']
        Write-Host "NEW_RELIC_API_KEY: copied from NEW_RELIC_USER_KEY"
        continue
    }

    $sec = Read-Host -AsSecureString ("Paste {0} (input hidden, Enter to skip)" -f $k.Desc)
    $val = (Get-Plain $sec).Trim()
    if (-not $val) { Write-Host ("{0}: skipped" -f $k.Name); continue }
    if (-not (& $k.Test $val)) {
        Write-Warning ("{0} does not look like the expected format. Saved anyway; double-check it." -f $k.Name)
    }
    $store[$k.Name] = $val
    $val = $null
    Write-Host ("{0}: saved" -f $k.Name)
}

Write-Store $store
Write-Host ""
Write-Host "Keys stored in: $where"
if (-not $UseEnvVars) { Write-Host "Load them into a terminal with:  . .\scripts\load-keys.ps1" }
