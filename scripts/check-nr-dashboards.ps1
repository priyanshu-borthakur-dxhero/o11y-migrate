<#
.SYNOPSIS
  Phase 2 UI check, done through NerdGraph (read-only): for every [migrate-test] dashboard, runs each
  widget's NRQL over the last 30 minutes and reports widgets with data, without data, or with an error.
  The User key is read from Code\.o11y-migrate-keys.env and never printed.
#>
[CmdletBinding()]
param([int]$AccountId = 8835323, [string]$Since = '30 minutes ago')
$ErrorActionPreference = 'Stop'
$keys = Join-Path (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSCommandPath))) '.o11y-migrate-keys.env'
$k = $null
foreach ($l in Get-Content -LiteralPath $keys) { if ($l -match '^\s*NEW_RELIC_USER_KEY\s*=\s*(.+?)\s*$') { $k = $Matches[1] } }
if (-not $k) { throw 'NEW_RELIC_USER_KEY not found' }
$h = @{ 'API-Key' = $k; 'Content-Type' = 'application/json' }
function Invoke-NG([string]$q) {
    $b = @{ query = $q } | ConvertTo-Json -Compress
    Invoke-RestMethod -Uri 'https://api.newrelic.com/graphql' -Method Post -Headers $h -Body $b -TimeoutSec 60
}

$s = Invoke-NG "{ actor { entitySearch(query: `"domain = 'VIZ' AND type = 'DASHBOARD' AND name LIKE '[migrate-test]%'`") { results { entities { guid name } } } } }"
$dash = $s.data.actor.entitySearch.results.entities
"found {0} dashboards" -f @($dash).Count
$tot = @{ data = 0; empty = 0; err = 0; none = 0 }
foreach ($d in $dash) {
    $r = Invoke-NG "{ actor { entity(guid: `"$($d.guid)`") { ... on DashboardEntity { pages { name widgets { title visualization { id } rawConfiguration } } } } } }"
    "`n== $($d.name)"
    foreach ($p in $r.data.actor.entity.pages) {
        foreach ($w in $p.widgets) {
            $nrql = @($w.rawConfiguration.nrqlQueries)
            if ($nrql.Count -eq 0 -or -not $nrql[0].query) { $tot.none++; continue }
            $q = [string]$nrql[0].query
            if ($q -notmatch '(?i)\bSINCE\b') { $q = "$q SINCE $Since" }
            $esc = $q.Replace('\', '\\').Replace('"', '\"')
            try {
                $x = Invoke-NG "{ actor { account(id: $AccountId) { nrql(query: `"$esc`", timeout: 60) { results } } } }"
                if ($x.errors) { $tot.err++; "  ERROR  [{0}] {1} : {2}" -f $p.name, $w.title, ($x.errors[0].message -replace '\s+', ' ').Substring(0, [Math]::Min(110, $x.errors[0].message.Length)) }
                else {
                    $res = @($x.data.actor.account.nrql.results)
                    $has = $false
                    foreach ($row in $res) { foreach ($pr in $row.PSObject.Properties) { if ($null -ne $pr.Value -and $pr.Value -ne 0 -and "$($pr.Value)" -ne '' -and $pr.Name -ne 'beginTimeSeconds' -and $pr.Name -ne 'endTimeSeconds') { $has = $true } } }
                    if ($has) { $tot.data++ } else { $tot.empty++; "  EMPTY  [{0}] {1}" -f $p.name, $w.title }
                }
            } catch { $tot.err++; "  ERROR  [{0}] {1} : {2}" -f $p.name, $w.title, $_.Exception.Message.Substring(0, [Math]::Min(90, $_.Exception.Message.Length)) }
        }
    }
}
"`nTOTAL: with data={0}  empty={1}  error={2}  (no NRQL, e.g. markdown={3})" -f $tot.data, $tot.empty, $tot.err, $tot.none
$k = $null
