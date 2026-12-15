<#
.SYNOPSIS
  Installs the New Relic infrastructure agent (Windows MSI) and forwards the NR storefront copy's
  logs\*.log. MUST be run from an ELEVATED PowerShell (Run as administrator).

  Reads NEW_RELIC_LICENSE_KEY from the environment or Code\.o11y-migrate-keys.env (never printed).
  Account id defaults to 8835323 (your NR account).
  Source: https://download.newrelic.com/infrastructure_agent/windows/newrelic-infra.msi
#>
[CmdletBinding()]
param([string]$AccountId = '8835323')
$ErrorActionPreference = 'Stop'

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { throw "Run this from an elevated PowerShell (Run as administrator)." }

$code = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$key = $env:NEW_RELIC_LICENSE_KEY
if (-not $key) {
    $f = Join-Path $code '.o11y-migrate-keys.env'
    if (Test-Path -LiteralPath $f) {
        foreach ($l in Get-Content -LiteralPath $f) { if ($l -match '^\s*NEW_RELIC_LICENSE_KEY\s*=\s*(.+?)\s*$') { $key = $Matches[1] } }
    }
}
if (-not $key) { throw "NEW_RELIC_LICENSE_KEY not found." }

$localMsi = Join-Path $env:TEMP 'nr-infra-dl\newrelic-infra.msi'
if (Test-Path -LiteralPath $localMsi) {
    $msi = $localMsi   # already downloaded (e.g. with curl.exe)
} else {
    $ProgressPreference = 'SilentlyContinue'   # the progress bar makes Invoke-WebRequest ~100x slower in PS 5.1
    $msi = Join-Path $env:TEMP ("newrelic-infra-" + [guid]::NewGuid().ToString('N') + ".msi")
    Invoke-WebRequest -Uri 'https://download.newrelic.com/infrastructure_agent/windows/newrelic-infra.msi' -OutFile $msi -UseBasicParsing
}
# GENERATE_CONFIG writes the agent config with the key; the key is passed to msiexec only.
$p = Start-Process msiexec.exe -Wait -PassThru -ArgumentList @('/qn', '/i', "`"$msi`"", 'GENERATE_CONFIG=true', "LICENSE_KEY=$key", "NR_ACCOUNT_ID=$AccountId")
$key = $null
if ($p.ExitCode -ne 0) { throw "msiexec failed with exit code $($p.ExitCode)" }
Remove-Item $msi -Force -ErrorAction SilentlyContinue

# Log forwarding for the NR copy only.
$logs = Join-Path $code 'apm-test-apps-nr\java-app\logs\*.log'
$dir = 'C:\Program Files\New Relic\newrelic-infra\logging.d'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
@"
logs:
  - name: storefront-nr
    file: $logs
    attributes:
      logtype: storefront-nr
"@ | Set-Content -Path (Join-Path $dir 'storefront-nr.yml') -Encoding ascii
Restart-Service newrelic-infra
Write-Host "Installed and restarted newrelic-infra. Forwarding: $logs"
