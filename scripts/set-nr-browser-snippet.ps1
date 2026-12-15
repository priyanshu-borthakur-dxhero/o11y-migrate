<#
.SYNOPSIS
  Writes the New Relic browser agent snippet (from your clipboard) into the NR copy:
    apm-test-apps-nr\rum-web-app\public\js\newrelic-browser.js
  The pages already load that file first. Nothing is printed except sizes.

  Get the snippet: New Relic > Integrations & Agents > Browser monitoring >
  "Place a JavaScript snippet in frontend code" > pick storefront-web > copy the snippet
  (the whole <script> block), then run this script.
#>
$ErrorActionPreference = 'Stop'
$code = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$out  = Join-Path $code 'apm-test-apps-nr\rum-web-app\public\js\newrelic-browser.js'

$clip = Get-Clipboard -Raw
if (-not $clip -or $clip.Length -lt 500) { throw "Clipboard does not hold the snippet (it is normally several KB)." }
if ($clip -notmatch 'NREUM') { throw "Clipboard text does not look like the New Relic browser snippet (no NREUM)." }

# The portal gives <script type="text/javascript">...</script>; the page needs only the code.
$js = [regex]::Replace($clip, '^\s*<script[^>]*>', '', 'IgnoreCase')
$js = [regex]::Replace($js, '</script>\s*$', '', 'IgnoreCase')
Set-Content -LiteralPath $out -Value $js.Trim() -Encoding utf8
Write-Host ("Wrote {0} ({1} chars)" -f $out, $js.Trim().Length)
Set-Clipboard -Value ' '
