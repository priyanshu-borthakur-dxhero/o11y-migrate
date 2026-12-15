<#
.SYNOPSIS
  Watches the clipboard and saves New Relic keys into the locked keys file
  (<Code>\.o11y-migrate-keys.env) as soon as they are copied from the portal.
  Never prints key values. Clears the clipboard when done.

  Copy the USER key row, then the INGEST - LICENSE key row, on
  https://one.newrelic.com/api-keys  while this is running.
#>
[CmdletBinding()]
param(
    [int]$TimeoutSeconds = 240,
    [string]$File = ''
)
if (-not $File) { $File = Join-Path (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path))) '.o11y-migrate-keys.env' }
$ErrorActionPreference = 'Stop'

function Read-Env {
    $h = [ordered]@{}
    if (Test-Path -LiteralPath $File) {
        foreach ($line in Get-Content -LiteralPath $File) {
            if ($line -match '^\s*([A-Z0-9_]+)\s*=\s*(.*)\s*$') { $h[$Matches[1]] = $Matches[2] }
        }
    }
    $h
}
function Save-Env($h) {
    if (-not (Test-Path -LiteralPath $File)) { New-Item -ItemType File -Path $File -Force | Out-Null }
    & icacls.exe $File /inheritance:r /grant:r "$($env:USERNAME):(R,W)" | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "icacls failed; refusing to write keys to an unlocked file" }
    Set-Content -LiteralPath $File -Value ($h.GetEnumerator() | ForEach-Object { '{0}={1}' -f $_.Key, $_.Value }) -Encoding ascii
}

$h = Read-Env
$deadline = (Get-Date).AddSeconds($TimeoutSeconds)
Write-Host "Watching the clipboard for up to $TimeoutSeconds s (values are never printed)..."

while ((Get-Date) -lt $deadline) {
    $clip = Get-Clipboard -Raw -ErrorAction SilentlyContinue
    if ($clip) {
        $v = $clip.Trim()
        if ($v -match '^NRAK-[A-Z0-9]{27}$') {
            $h['NEW_RELIC_USER_KEY'] = $v
            $h['NEW_RELIC_API_KEY']  = $v
            Save-Env $h
            Write-Host "saved NEW_RELIC_USER_KEY and NEW_RELIC_API_KEY ($($v.Length) chars)"
            Set-Clipboard -Value ' '
        }
        elseif ($v -match '^[A-Za-z0-9]{40}$') {
            $h['NEW_RELIC_LICENSE_KEY'] = $v
            Save-Env $h
            Write-Host "saved NEW_RELIC_LICENSE_KEY ($($v.Length) chars)"
            Set-Clipboard -Value ' '
        }
        $v = $null
    }
    if ($h.Contains('NEW_RELIC_USER_KEY') -and $h.Contains('NEW_RELIC_LICENSE_KEY')) {
        Write-Host "done: both New Relic keys are in $File"
        return
    }
    Start-Sleep -Milliseconds 400
}
Write-Host ("timed out. Have: " + (($h.Keys | Where-Object { $_ -like 'NEW_RELIC*' }) -join ', '))
