# Status against PLAN.md (updated 2026-12-10)

Legend: done / partial / not started / yours (needs your accounts or machine)

## Phases
| Phase | State | Notes |
|---|---|---|
| 0 Accounts and keys | done | All 5 keys saved; NR User key tested via NerdGraph. Datadog service account, app key and API key exist. |
| 1 Test bed on Windows | done | Both copies run; NR shows 5 services, browser app, host CRUSADER, logs. See `PHASE1.md`. |
| 2 NR setup as code | done | 29 resources applied; 12 conditions enabled; dashboards return data. Test notifications not verified (placeholder example.com). See `PHASE2.md`. |
| 3 The tool | done | discover, report, plan, generate, validate run live; exit code 3; permalinks and Datadog URL output. `compare` is Phase 4. See `PHASE3.md`. |
| 4 UI-to-UI comparison | not started | Needs Phase 1, an apply, and `compare`. |

## Phase 3 detail
| Item | State |
|---|---|
| `discover`, plan, generate, report, validate | done; run live 2026-12-10 |
| Exit code 3 (partial), dashboard permalinks, Datadog dashboard URL output | done |
| `generate --dashboard <sel>` (selected dashboards only, no monitors unless `--monitors`) | done |
| `apply --dir <terraform dir> [--yes] [--destroy]` (init + plan; create/destroy only with `--yes`; prints dashboard ids and URLs, writes `published.json`) | done; replaces the old ad-hoc publishing scripts (removed 2026-12-15) |
| `validate --dashboard --from --to` (per-series comparison of every converted widget; tolerances 5% counts/rates, 10% averages/percentiles, 1 pt percentages; `explained` verdict from widget warnings) | done; replaces the manual value checks |
| Generated Terraform | `terraform validate` and `fmt` pass; applied to Datadog for step 3 (2026-12-15, dashboard `fy8-89n-isi`) |
| `compare` command and `internal/compare` (chromedp, side-by-side page) | Phase 4, not built |
| `testbed/ui-review/verdicts.yaml`, scoreboard additions | Phase 4, not built |
| Golden pairs | 12 alert pairs + 14 dashboard pairs |

## Not verified anywhere yet
- Remaining NerdGraph fields marked UNSURE in `internal/source/newrelic/queries.go` (the ones discover and NRQL use are verified live).
- APM metric names (assumes operation `servlet.request`; set per service under `apm.services`).
- DDSQL function names for spans and RUM; the browser and log widgets now run in `validate` (scopes fixed), but their numbers have not been reviewed.

## Infra catalog and validate join (2026-12-16)
Added SystemSample (cpu user/system/iowait/steal, load 5/15, memory used/total bytes), NetworkSample (interfaceName, packets, errors) and StorageSample (diskTotalBytes, diskUsedBytes, device) to the catalog; metric filters lowercase non-host tag values (host keeps case); `validate` `normKey` now joins names the way Datadog normalises tag values (lowercase, non-alphanumeric runs to `_`).

- Fixed (2026-12-16): max/min on a decreasing transform (cpuPercent = 100 - idle, memoryUsedPercent) were inverted; the catalog flag `decreasing: true` swaps max and min on the metric query, rollup and dashboard scalar aggregator (NR max(cpuPercent) is now `min:system.cpu.idle` with formula `100 - query1`), and `validate` folds alert/old-style series by max/min instead of mean.
- Added (2026-12-16): catalog attribute `warn:` is surfaced whenever the attribute filters or groups; StorageSample.mountPoint warns that Datadog's device tag is the block device on Linux (the mount point only on Windows or with `use_mount: true`), and `validate` marks widgets with unmatched groups as explained.
- Fixed (2026-12-16): SystemSample.memoryUsedBytes is `system.mem.total - system.mem.usable` (New Relic excludes page cache, Linux `system.mem.used` includes it: NR 4.37 GB vs 8.02 GB, total - usable 4.36 GB). Catalog attributes can now be an arithmetic of several metrics (`metrics: {total: ..., usable: ...}`, `expr: "{total} - {usable}"`): dashboards get one query per metric and a composed formula, monitors get `avg:total{..} - avg:usable{..}` with the rollup on each operand; max/min of such an attribute are manual (the extreme of a difference is not the difference of the extremes).
- Added (2026-12-16): max()/min() of an infrastructure gauge (dashboards and alerts) carries a warning that peaks depend on the agent's sample interval (New Relic samples every 5-10 s, the Datadog Agent averages 15 s, so a short spike reads lower; seen live: NR max 40.4 vs DD 26.9); `validate` marks a differing max/min column of such a widget as explained, averages stay different.
- Added (2026-12-16): NetworkSample.interfaceName warns that New Relic's Linux agent skips lo/veth/tun/tap interfaces and the Datadog Agent reports them; `validate` explains the Datadog-only interface groups (an interface missing in Datadog stays no_data).
- Added (2026-12-16): `K8sContainerSample` in the catalog for the New Relic Containers dashboard (cpuUsedCores nanocores to cores via `multiply: 1000000000`, cpuCoresUtilization / memoryWorkingSetUtilization as `usage / limit * 100`, memory, requests/limits, restartCount, isReady; containerImage warns that `image_name` has no tag; status, reason, restartCountDelta, fs*, lastTerminated* stay manual). New event field `unique_metric` generalises the host-only `uniqueCount(hostname)` to `count_not_null` of a presence metric by the counted tag (`uniqueCount(podName)` = `count_not_null` of `container.cpu.usage` by `pod_name`; with FACET it is manual). `validate` compares that widget by counting the Datadog groups, and `Result.ValueScale` makes alert validation divide the Datadog value by the unit scale (nanocores, 0-1 disk fraction). Golden: `k8s_containers` dashboard and `k8s_container_cpu` alert.
- Added (2026-12-16): catalog event field `scope_tags` (terms added to every metric scope of the event); K8sContainerSample uses `pod_name:*`, since the Agent's container check also reports non-Kubernetes containers. `validate` counts a group whose difference is below 0.1% of the widget's largest value in that column as a match ("negligible"), so idle containers next to busy ones are not reported as different.
- Added (2026-12-16): `K8sNodeSample`, `K8sPodSample`, `K8sDeploymentSample`, `K8sDaemonsetSample` and `K8sNamespaceSample` in the catalog, so every widget of `testbed/newrelic/dashboard_infra_kubernetes.tf` translates (auto or auto_warn; node memory used / working set stay manual, no matching Datadog node metric). New catalog fields: attribute `space: sum|avg|min|max` (forces the Datadog space aggregator, the NRQL function still drives the time aggregation: `average(runningPods)` is `sum:kubernetes.pods.running` read with avg, since the metric is one series per namespace/deployment), event `entity_attribute` + `entity_count_metric` (`uniqueCount(podName)` = `sum:kubernetes_state.pod.status_phase{..} by {FACET tags}`, exact and works with FACET, wins over `unique_metric`; dashboards only), parenthesised multi-metric exprs (node CPU `(100 - {idle}) / 100 * {cores}` from `system.cpu.*`), and metric filters now use the attribute `values` map (New Relic `status = 'Running'` is `pod_phase:running`). `validate` needed no change for the counts: facet groups already join case-insensitively (Running / running) and the entity count is an ordinary faceted query. Golden: `k8s_cluster` dashboard.
- Infra test 3 (Kubernetes) done: 13 widgets, 13 match; report in `testing/infrastructure/kubernetes/`.
- Infra test 2 (Containers) done: 12 widgets, 11 match, 1 close; report in `testing/infrastructure/containers/`.
- Infra test 1 (Hosts) done: 11 widgets, 7 match, 3 explained, 1 valid; report in `testing/infrastructure/hosts/`, lab in `testbed/k8s/`.

## Phase 3.5 gap fixes
See `PLAN.md` (Phase 3.5) and `MIGRATION-GAPS.md`. Done: F21 (dashboard tags), F22 (widget time), F3/F4 (alert buckets, ratio rollups), F1/F2 (routing filters, priority-gated handles, no-route warning), part of F5/F6/F8 (fill option, violation limit, runbook). Next: scatter and list_stream substitutions, remaining F5 fields, F6 to F11, F31 warnings pass.

## Stage 1 assessment (2026-12-17)
- Added (2026-12-17): `migrate assess --snapshot <dir> [--mapping <file>] [--out <dir>]` (offline, exit 0 even with manual items) writes `assessment.xlsx` (stdlib-only SpreadsheetML: Summary, Entities, Dashboards, Widgets, Alert conditions, Policies & workflows, Destinations, Blockers; text as inline strings, coloured status cells, filters, frozen headers, a "Consultant notes" column) and a self-contained `assessment.html` (prints to A4 landscape) from a `discover` snapshot. It runs the same `loadTranslated` as `plan` and `generate`, so statuses cannot differ. It reports counts, readiness (auto / review = auto_warn + auto_ddsql / manual) per dashboards, widgets and conditions, blockers ranked by items blocked (translator results now carry a structured `Blocker{Kind, Name}` next to the reason text for event type, attribute, function, metric, NRQL clause, condition type, visualization and variable causes; other manual reasons are grouped by normalised text), a review-time effort estimate with weights from the new catalog field `defaults.assessment.minutes` (default auto 2, auto_warn 10, auto_ddsql 20, manual 45; override with `--mapping`), and a fixed not-assessed list (SLOs, synthetics, ingest volume and custom event types, mobile, cloud integrations, Kubernetes clusters as entities, log parsing/drop rules, users and teams). Real run on `snapshots/live/20261216T120614Z`: 165 widgets (98 auto, 51 review, 16 manual), 12 conditions (11 review, 1 manual), 28.7 hours.
