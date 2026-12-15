<#
.SYNOPSIS
  Downloads the New Relic Java agent and installs it into the NR storefront copy:
    apm-test-apps-nr\java-app\newrelic\newrelic.jar  (+ newrelic.yml)

  Source: https://download.newrelic.com/newrelic/java-agent/newrelic-agent/current/newrelic-java.zip
  Run this yourself; it downloads one zip into a fresh temp folder and does not run anything from it.
#>
$ErrorActionPreference = 'Stop'
$code = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$dest = Join-Path $code 'apm-test-apps-nr\java-app\newrelic'
$url  = 'https://download.newrelic.com/newrelic/java-agent/newrelic-agent/current/newrelic-java.zip'

$tmp = Join-Path $env:TEMP ("nr-java-agent-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $zip = Join-Path $tmp 'newrelic-java.zip'
    Write-Host "Downloading $url"
    Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
    Expand-Archive -Path $zip -DestinationPath $tmp -Force
    $src = Join-Path $tmp 'newrelic'
    if (-not (Test-Path (Join-Path $src 'newrelic.jar'))) { throw "newrelic.jar not found in the download" }
    New-Item -ItemType Directory -Force -Path $dest | Out-Null
    Copy-Item -Path (Join-Path $src '*') -Destination $dest -Recurse -Force
    Write-Host ("Installed: {0}" -f (Join-Path $dest 'newrelic.jar'))
    Write-Host "Next: cd apm-test-apps-nr\java-app; .\scripts\run-all-services.ps1"
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
