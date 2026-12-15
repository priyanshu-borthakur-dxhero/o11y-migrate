<#
.SYNOPSIS
  Saves the current clipboard text as one named key in the locked keys file
  (<Code>\.o11y-migrate-keys.env), only if it matches -Regex. Never prints the
  value. Clears the clipboard after a successful save.

.EXAMPLE
  .\scripts\save-clipboard.ps1 -Name DD_APP_KEY -Regex '^ddapp_[A-Za-z0-9]{34}$'
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^[A-Z0-9_]+$')][string]$Name,
    [Parameter(Mandatory)][string]$Regex,
    [string[]]$AlsoSetAs = @(),
    [string]$File = ''
)
$ErrorActionPreference = 'Stop'
if (-not $File) { $File = Join-Path (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path))) '.o11y-migrate-keys.env' }

$clip = Get-Clipboard -Raw
if (-not $clip) { Write-Output "NOT saved: clipboard is empty"; exit 1 }
$v = $clip.Trim()
if ($v -notmatch $Regex) { Write-Output ("NOT saved: clipboard ({0} chars) does not match the expected format for {1}" -f $v.Length, $Name); exit 1 }

$h = [ordered]@{}
if (Test-Path -LiteralPath $File) {
    foreach ($line in Get-Content -LiteralPath $File) {
        if ($line -match '^\s*([A-Z0-9_]+)\s*=\s*(.*)\s*$') { $h[$Matches[1]] = $Matches[2] }
    }
} else {
    New-Item -ItemType File -Path $File -Force | Out-Null
}
& icacls.exe $File /inheritance:r /grant:r "$($env:USERNAME):(R,W)" | Out-Null
if ($LASTEXITCODE -ne 0) { throw "icacls failed; refusing to write keys to an unlocked file" }

$h[$Name] = $v
foreach ($n in $AlsoSetAs) { $h[$n] = $v }
Set-Content -LiteralPath $File -Value ($h.GetEnumerator() | ForEach-Object { '{0}={1}' -f $_.Key, $_.Value }) -Encoding ascii
Write-Output ("saved {0} ({1} chars)" -f $Name, $v.Length)
$v = $null
Set-Clipboard -Value ' '
