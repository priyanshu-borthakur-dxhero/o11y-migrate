<#
.SYNOPSIS
  Installs the o11y-lab test setup on the local Docker Desktop cluster:
  Datadog Agent, New Relic nri-bundle and the steady test workload.
  Keys are read from the keys file into Kubernetes Secrets; none are printed or written to disk.
  Always targets the docker-desktop context (other contexts are never touched).
#>
param([string]$KeysFile = '')
$ErrorActionPreference = 'Stop'
$ctx = 'docker-desktop'
$here = $PSScriptRoot
if (-not $KeysFile) { $KeysFile = Join-Path (Split-Path (Split-Path (Split-Path $here))) '.o11y-migrate-keys.env' }

$keys = @{}
foreach ($line in Get-Content -LiteralPath $KeysFile) {
    if ($line -match '^\s*([A-Z0-9_]+)\s*=\s*(.+?)\s*$') { $keys[$Matches[1]] = $Matches[2] }
}
foreach ($k in 'DD_API_KEY', 'NEW_RELIC_LICENSE_KEY') { if (-not $keys[$k]) { throw "$k missing from $KeysFile" } }

function Set-Secret($ns, $name, $key, $value) {
    kubectl --context $ctx create namespace $ns --dry-run=client -o yaml | kubectl --context $ctx apply -f - | Out-Null
    kubectl --context $ctx -n $ns create secret generic $name "--from-literal=$key=$value" --dry-run=client -o yaml |
        kubectl --context $ctx apply -f - | Out-Null
    Write-Host "secret $ns/$name set"
}
Set-Secret 'datadog'  'datadog-secret'   'api-key' $keys['DD_API_KEY']
Set-Secret 'newrelic' 'newrelic-license' 'license' $keys['NEW_RELIC_LICENSE_KEY']

# Native tools write warnings to stderr; judge them by exit code, not by stderr.
$ErrorActionPreference = 'Continue'
function Invoke-Step($label, [scriptblock]$cmd) {
    & $cmd 2>&1 | ForEach-Object { "$_" } | Where-Object { $_ -notmatch 'non-bool value|^\s*$' }
    if ($LASTEXITCODE -ne 0) { throw "$label failed (exit $LASTEXITCODE)" }
    Write-Host "$label ok"
}
# Docker Desktop: the NR infrastructure agent mounts the node's / with HostToContainer
# propagation, which needs dockerd's root mount to be shared. Not persistent: rerun after
# every Docker Desktop restart.
$rshared = Join-Path $env:TEMP 'o11y-rshared.sh'
"P=`$(pidof dockerd | cut -d' ' -f1)`nnsenter -t `"`$P`" -m -- mount --make-rshared /`n" | Set-Content -NoNewline -Encoding ascii $rshared
Invoke-Step 'shared root mount' { docker run --rm --privileged --pid=host -v "${rshared}:/rshared.sh:ro" busybox:1.36 sh /rshared.sh }

Invoke-Step 'datadog chart' { helm --kube-context $ctx upgrade --install datadog-agent datadog/datadog -n datadog -f (Join-Path $here 'datadog-values.yaml') --wait --timeout 10m }
# helm's own download of nri-bundle timed out on a slow link; fetch the chart with curl first.
$chart = Join-Path $env:TEMP 'nri-bundle-9.0.5.tgz'
if (-not (Test-Path $chart)) { curl.exe -sSL --max-time 900 --retry 3 -o $chart 'https://github.com/newrelic/helm-charts/releases/download/nri-bundle-9.0.5/nri-bundle-9.0.5.tgz' }
Invoke-Step 'newrelic chart' { helm --kube-context $ctx upgrade --install newrelic-bundle $chart -n newrelic -f (Join-Path $here 'newrelic-values.yaml') --wait --timeout 10m }
Invoke-Step 'workload' { kubectl --context $ctx apply -f (Join-Path $here 'workload.yaml') }
