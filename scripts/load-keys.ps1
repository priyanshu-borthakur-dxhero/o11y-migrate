<#
.SYNOPSIS
  Loads the keys file into THIS terminal's environment (process scope only).
  Dot-source it:   . .\scripts\load-keys.ps1
  Prints only names, never values.
#>
param(
    [string]$File = ''
)
if (-not $File) { $File = Join-Path (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path))) '.o11y-migrate-keys.env' }

if (-not (Test-Path -LiteralPath $File)) {
    Write-Warning "No keys file at $File. Run .\scripts\phase0-keys.ps1 first."
    return
}
$loaded = @()
foreach ($line in Get-Content -LiteralPath $File) {
    if ($line -match '^\s*([A-Z0-9_]+)\s*=\s*(.+?)\s*$') {
        Set-Item -Path ("Env:" + $Matches[1]) -Value $Matches[2]
        $loaded += $Matches[1]
    }
}
Write-Host ("Loaded into this terminal: " + ($loaded -join ', '))
