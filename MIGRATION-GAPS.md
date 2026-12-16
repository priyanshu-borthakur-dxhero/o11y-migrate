# NR -> Datadog migration: gap analysis for alerts and dashboards

Date: 2026-12-10. Scope: alerts and dashboards only.

**How this was made**
- I read the code under `internal/` and the live snapshot `snapshots/live/20261210T112518Z` (plan, monitors.tf, plan-dashboards.json, validate.json, inventory.json).
- I read the vendor docs on the web. I made no calls to New Relic or Datadog accounts and changed no code.
- Sources are listed at the end and cited by key, for example [NR-STREAM].
- **UNCONFIRMED** marks a claim I could not verify in a doc. **CONFLICT** marks a place where two docs disagree.

Legend for "Tool": **yes** handled, **partly**, **no**. File references are relative to `internal/` unless noted.

---

## A. Executive summary: top 10 gaps, by risk of a wrong or silently missing migration

| # | Gap | Why it is high risk | Where |
|---|---|---|---|
| 1 | **Notification routing is lost or too broad.** Workflows are read only through `labels.policyIds`; the predicate operator is not decoded. | Each case below can page nobody, or page the wrong people, while the status stays `auto`:<br>- Priority, tag and condition-name filters are dropped, so warnings reach critical-only recipients.<br>- `DOES_NOT_EXACTLY_MATCH` is treated as a match.<br>- A workflow with no policy predicate routes nothing.<br>- "No @handle" is only a `note`.<br>- Slack and PagerDuty targets produce no handle. | `source/newrelic/discover.go` 513-519 (`notifications`); `translate/datadog/translate.go` 170-172 (`wireHandles`); `common.go` `Handle` |
| 2 | **Threshold duration and occurrence semantics are not translated.** New Relic checks every aggregation window: "for at least" means ALL windows breach, "at least once in" means AT_LEAST_ONCE [NR-TF-COND][NR-NRQLCOND]. The tool reuses the NRQL aggregator as the Datadog time aggregator over the whole duration and adds only a note. | Datadog's `min` means every point breached and `max` means any point breached [DD-METRICMON]. Two concrete cases:<br>- `max(last_10m)` for an ALL condition (host disk) fires on a single point.<br>- A count threshold per 1-minute window becomes a sum over 5 minutes, so it fires about 5x too early. The `additive` flag is computed but never read. | `translate.go` `occurrenceNote`, `applyStatic`; `metric.go` 415 and `search.go` 288/331 set `additive`, nothing reads it |
| 3 | **Whole classes of objects are never discovered:**<br>- non-NRQL conditions (APM metric, infra, external service, browser)<br>- infra conditions (`newrelic_infra_alert_condition`)<br>- muting rules | They disappear without a reason. The report says "No conditions in this policy". Legacy condition REST endpoints stay live after the 2027 REST v2 end of life [NR-EOL-REST][NR-COND]. | `source/newrelic/queries.go` (only `nrqlConditionsSearch`) |
| 4 | **Dashboard tags are invalid in Datadog.** Datadog dashboards accept only `team:<name>` tags [DD-TF-DASH]. The tool writes `migrated-by:`, `source:` and `nr-guid:`. | `terraform apply` will likely be rejected (not yet applied, so not seen). It also breaks the "find and remove by tag" guardrail for dashboards. | `translate/datadog/dashboard_json.go` 28; `dashboard_types.go` `dashboardTags` |
| 5 | **Condition fields that change when or whether a monitor fires are not read:**<br>- `fillOption`/`fillValue`<br>- `violationTimeLimitSeconds`<br>- `evaluationDelay`<br>- `ignoreOnExpectedTermination`<br>- deprecated `nrql.evaluationOffset`<br>- `signalSeasonality`<br>- `runbookUrl`, `titleTemplate`<br>- condition tags<br><br>`close_violations_on_expiration` is not mapped either. | - Gap filling decides whether gaps reset the timer or count as 0 [NR-NRQLCOND].<br>- An old offset-based condition loses its delay.<br>- New Relic closes on signal loss, but Datadog keeps the last state for non-count queries [DD-MONCFG], so monitors stay in alert. | `queries.go` `qConditions`; `model/model.go` `AlertRule`; `translate.go` `commonOptions` |
| 6 | **Case and value normalisation.**<br>- NRQL `LIKE` is case-insensitive [NR-NRQL].<br>- Datadog lowercases tag values at ingest [DD-TAGS], except the host tag, which keeps the reported case (`Crusader`) and is matched case-sensitively.<br>- Datadog log/RUM attribute search is case-sensitive [DD-LOGSEARCH].<br><br>Metric filters: the tool lowercases non-host tag values (`device:C:` becomes `device:c:`) and keeps host values verbatim; log/RUM values are copied verbatim. | Filters match nothing. Seen live (`host:*CRUSADER*`): the real cause was the NR testbed variable `host_name="CRUSADER"` not matching the actual host name `Crusader`, not the translator. `validate` scores "no data on both sides" as **match**. | `metric.go` `whereTerms`; `search.go` `searchExpr`; `validate/validate.go` 327-330 |
| 7 | **The definitions of error, Apdex and sample differ between vendors.**<br>- New Relic counts 4xx as errors. Whether 404 is ignored depends on the agent; the test bed saw New Relic Java count 404.<br>- Datadog server spans count only 5xx by default [NR-ERR][DD-JAVA].<br>- The Apdex T in Datadog is a service setting [DD-APDEX].<br>- New Relic Transaction events are sampled, while Datadog trace metrics are 100% [NR-SAMPLING][DD-TRACEMET]. | Error-rate monitors fire less often in Datadog (seen live: New Relic about 1%, Datadog 0). Only Apdex gets a `warn`; error-rate monitors are `auto`. | `metric.go` `metricPercentage`, `apmAgg` |
| 8 | **Dashboard time semantics are inverted.**<br>- The New Relic time picker overrides a widget's SINCE unless the widget ignores the picker [NR-TIME].<br>- The tool writes SINCE as a fixed widget `time` and says it "ignores the dashboard time picker like the New Relic widget does".<br>- `platformOptions.ignoreTimeRange` is never read, and UNTIL is dropped. | Migrated widgets stop following the dashboard time picker. | `dashboard_widgets.go` `applyTime` 326-350, `handledRawKeys` 72 |
| 9 | **Incident grouping, renotify, priority and the enabled flag are not mapped.**<br>- `PER_CONDITION` on a FACET condition gives one issue per condition in New Relic, but a Datadog multi-alert notifies per group.<br>- `PER_POLICY` gets only a note.<br>- New Relic reopens and renotifies at the violation time limit [NR-CLOSE], but `renotify_interval` is 0.<br>- No `priority` is set.<br>- A disabled condition becomes a live monitor; Datadog has `draft_status` [DD-TF-MON]. | Notification volume changes (page storms or silence) with no `warn`. | `translate.go` `ignoredFields`, `TranslateRule`; `mapping/default.yaml` `renotify_interval: 0` |
| 10 | **Identity and structure drift:**<br>- Terraform resource names contain the New Relic name slug, so a rename destroys and recreates the Datadog object (new ID, history and links lost).<br>- One Datadog dashboard is made per New Relic page, although Datadog now has tabs [DD-TF-DASH].<br>- Cross-account `accountIds` in widgets are ignored. | Re-runs are not idempotent across renames, dashboards are split, and cross-account numbers silently differ. | `target/datadog/terraform.go` `ResourceName`; `dashboard.go` `page`; `model.Query.AccountIDs` (never read by the translator) |

**Runners-up:**
- **The monitor message is not translated.** New Relic `{{tags.x}}` description templates are copied verbatim and render empty in Datadog [NR-DESC][DD-VARS]. The runbook URL is dropped.
- **The anomaly `interval` breaks Datadog's rule.** The rule is interval ≤ alert_window/5; generated: 300 s for a 10-minute window [DD-ANOM]. Creating anomaly monitors through the API needs an enterprise plan [DD-ANOM].
- **`validate` cannot catch gap 2.** It compares totals over the window, not per-window breach timelines.
- **About 20 rawConfiguration keys are dropped with a note only.** Examples: units, colors, right axis, null values, line thresholds.

---

## B. Alerts

### B1. Concept map

| New Relic concept | Datadog equivalent | Tool (checked where) | What to do |
|---|---|---|---|
| Alert policy | No object. Use monitor tags (`nr-policy:`), `team:`, and optionally a notification rule per policy [DD-NRULES] | **partly**: `nr-policy:<slug>` tag; team is a fixed catalog default (`common.go` `tags`) | Add a policy→team map to the catalog. Carry policy tags. |
| Incident preference `PER_POLICY` / `PER_CONDITION` / `PER_CONDITION_AND_TARGET` [NR-PREF] | Simple vs multi alert; `notify_by` (`["*"]` sends one notification per monitor) [DD-AGG][DD-API-MON]. No cross-monitor grouping (closest: notification-rule bundling, Preview) [DD-TF-NRULE] | **partly**: note for PER_POLICY only (`translate.go` `ignoredFields`) | - PER_CONDITION_AND_TARGET → multi alert (default).<br>- PER_CONDITION on FACET → `notify_by=["*"]`.<br>- PER_POLICY → `warn` plus a human decision (G2). |
| Correlation / decisions [NR-DEC via NR-SET] | Event Management correlation (out of scope here) | **no** | Report-only `note` when the policy has correlation on. **UNCONFIRMED:** whether NerdGraph exposes the flag. |
| NRQL condition, `static` | `query alert` (metric), `log alert`, `rum alert`, `trace-analytics alert` [DD-TF-MON] | **yes** for the catalog event types (`metric.go` `standard`) | See B2 for type selection. |
| `baseline` (direction, std-dev threshold, `signal_seasonality`) [NR-TF-COND][NR-ANOM] | `anomalies()` (basic/agile/robust; needs 3 seasons of history; creation through the API needs an enterprise plan) [DD-ANOM] | **partly**: `translate.go` `baseline`. Algorithm is fixed to `basic`; seasonality is not discovered; `interval` = aggregation window can exceed alert_window/5 | - Discover `signalSeasonality`.<br>- Map it to agile/robust plus seasonality.<br>- Clamp interval ≤ alert_window/5.<br>- Add a plan-requirement note. |
| `outlier` (DBSCAN, Terraform says beta) [NR-TF-COND] | Outlier monitor (DBSCAN/MAD, ≥3 groups) [DD-OUT] | **manual** (`translate.go` `translate`) | Keep manual. Optionally draft an outlier query from the FACET. |
| Legacy APM / infra / browser / external-service conditions; `newrelic_infra_alert_condition` (host-not-reporting, process-running) [NR-COND][NR-TF-INFRA] | Trace-metric monitors, the `datadog.agent.up` service check or no-data monitors, process monitors | **no**: not discovered (`queries.go`) | Discover them through REST v2 `/alerts_conditions`, `/alerts_external_service_conditions` and `/alerts_entity_conditions`, which stay live after the 2027 EOL [NR-EOL-REST], plus the infra conditions API. At minimum list them as `manual`. |
| Critical / warning terms (≤1 of each) [NR-LIM] | `critical` / `warning` thresholds on one comparator | **yes**; a warning term with a different operator or duration is dropped with a `warn` (`translate.go` `warningTerm`) | OK. |
| Operators (default `equals`!) [NR-TF-COND] | `> >= < <= == !=` | **yes** (`common.go` `comparator`) | OK. Datadog has no warning threshold for `==` (already a warn). |
| `threshold_duration` + `threshold_occurrences` ALL / AT_LEAST_ONCE | Time aggregator over the window: ALL+above → `min`, AT_LEAST_ONCE+above → `max`, flipped for below [DD-METRICMON] | **no**: note only (`occurrenceNote`). The SELECT aggregator doubles as the time aggregator. | Implement F3. Status `auto_warn` until backtested. |
| Aggregation window (30 s–6 h; CONFLICT: another page says 2 h) [NR-TF-COND][NR-NRQLCOND] | `.rollup(<agg>, <secs>)` inside the monitor query. Rollups align to UNIX time; use `evaluation_delay` ≥ rollup [DD-ROLLUP] | **no**: the window is lost when duration > window | Emit an inner rollup at the New Relic aggregation window (F3). |
| Count thresholds per window | `.rollup(sum, window)` + min/max, or rescale | **no**: `additive` is never used | F3 or F4. |
| `aggregation_method` EVENT_FLOW (default) / EVENT_TIMER / CADENCE [NR-STREAM][NR-AGG] | No equivalent. Datadog evaluates every minute (10 or 30 min for long windows) [DD-MONCFG] | **partly**: notes (`ignoredFields`) | - EVENT_TIMER is New Relic's choice for sparse or polled cloud data [NR-AGG]. Default `evaluation_delay` to 900 s for polled cloud metrics, which Datadog recommends [DD-MONCFG].<br>- Keep `require_full_window=false`. |
| `aggregation_delay` (default 120 s) | `evaluation_delay` (0–86400 s; Terraform says metric alerts only) [DD-MONCFG][DD-TF-MON] | **yes** (`commonOptions`). It is also set on log alerts. **UNCONFIRMED:** whether log monitors accept it. | Verify on a log monitor. Drop it for non-metric types if rejected. |
| `aggregation_timer` | none | note | OK. |
| Deprecated `nrql.evaluation_offset` (1–20 min) [NR-TF-COND] | `evaluation_delay` = offset×60 | **no**: not queried | Discover it (F5). **UNCONFIRMED:** the NerdGraph field name. |
| `slide_by` [NR-TF-COND] | A rolling window (Datadog's default behaviour) | note (`ignoredFields`) | OK once F3 exists. Window = aggregation window, evaluated every minute. |
| `evaluation_delay` (new signals only, ≤7200 s) [NR-TF-COND][NR-NRQLCOND] | `new_group_delay` (multi alert) [DD-MONCFG] | **no**: not discovered | Map it to `new_group_delay`. |
| Gap filling `none` / `last_value` / `static` [NR-TF-COND] | `fill(zero/last, limit≤600s)`, `default_zero()` on metrics [DD-INTERP]. Count queries treat missing data as 0 [DD-MONCFG] | **no**: not discovered | F6. With `none`, an empty window resets New Relic's duration timer [NR-NRQLCOND], which Datadog cannot replicate; `warn`. |
| NULL vs 0: `count()` with no rows returns NULL [NR-NRQLCOND] | Datadog count missing = 0 | **no** | `note` on `count < x` conditions that have no gap fill. Datadog may fire where New Relic stays quiet. |
| Loss of signal: `expiration_duration`, open violation | `notify_no_data` + `no_data_timeframe`. Event-platform types prefer `on_missing_data` [DD-TF-MON] | **yes** for metric (`commonOptions`) | Use `on_missing_data=show_and_notify_no_data` for log/RUM. |
| `close_violations_on_expiration` | `on_missing_data=resolve` (which types support it: CONFLICT across docs [DD-API-MON][DD-MONCFG][DD-TF-MON]), or `timeout_h` | **no**: a note says the "default" is used, but the Datadog default keeps the last state (alert) for non-count queries [DD-MONCFG] | F7. `warn` if it cannot be expressed. |
| `ignore_on_expected_termination` [NR-LOS] | No direct equivalent (**UNCONFIRMED**: whether Datadog auto-mute for terminated cloud hosts covers it) | **no** | `warn` + checklist. |
| `violation_time_limit_seconds` (default 3 days; force-close, then **reopen and renotify** if still breaching) [NR-CLOSE] | `renotify_interval` (+ `renotify_statuses`); `timeout_h` only resolves when data stops [DD-API-MON][DD-MONCFG] | **no**: not discovered; catalog default `renotify_interval: 0` | Decide (G4). Default: renotify_interval = time limit in minutes. |
| Issue priority (critical → CRITICAL, warning → HIGH) [NR-ISS] | Monitor `priority` 1–5; per state `{{override_priority 'Px'}}` [DD-NOTIFY] | **no** | F9. |
| `enabled=false` | `draft_status="draft"`: drafts do not notify [DD-TF-MON] | **partly**: a live monitor + `warn` + `nr-enabled:false` tag (`translate.go` 211-213) | F10. |
| FACET → one signal per value (≤20k per condition) [NR-LIM] | Multi-alert `by {tags}`. Log/RUM/event monitors evaluate ≤1000 groups, default top 10 per dimension [DD-LOGMON][DD-RUMMON] | **yes** for metric/log/RUM group-by; **no** check on group limits | `warn` when a log/RUM monitor has FACET. **UNCONFIRMED:** the default group limit when the query string has no explicit limit. |
| `runbook_url` | Message line (no field) | **no** | Append `Runbook: <url>`. |
| `description` template (`{{tags.X}}`, 4000 chars) [NR-DESC] | Message variables `{{X.name}}`, which exist only when grouped by X [DD-VARS] | **partly**: copied verbatim (`translate.go` `message`) | Rewrite `{{tags.X}}` to `{{X.name}}` when X is a group-by key. Otherwise `warn` and strip. |
| `title_template` [NR-TITLE] | Monitor name (may hold template variables) | **no** | Translate like the description. |
| Condition entity tags (`newrelic_entity_tags`) | Monitor tags | **no** | Discover the tags through the condition entity GUID and carry `team`, `env` and `service`. |
| Muting rules (conditions on policy, condition, entity, tags; one-time or recurring; timezone; action at window end) [NR-MUTE][NR-TF-MUTE] | `datadog_downtime_schedule` (scope, `monitor_identifier.monitor_tags`, RRULE, timezone, `notify_end_states/types`) [DD-TF-DT][DD-DT] | **no**: not discovered | F13. Both keep evaluating while muted. Map `CLOSE_ISSUES_ON_INACTIVE` / `DO_NOTHING` to the end notifications. |
| Workflow `issuesFilter` (AND of predicates on `labels.policyIds`, `priority`, `accumulations.tag.*`, `conditionName`, …; operators EXACTLY_MATCHES, CONTAINS, …) [NR-TF-WF] | Per-monitor handles with conditionals, or `datadog_monitor_notification_rule` (tag scope, conditional recipients; 1000 rules per org; applies only to monitors created or updated after the rule) [DD-NRULES][DD-TF-NRULE] | **partly**: only `labels.policyIds`, operator ignored (`discover.go` 513-519) | F1, F2. Anything not expressible → `manual`, never `note`. |
| Workflow triggers (ACTIVATED, ACKNOWLEDGED, CLOSED, PRIORITY_CHANGED, OTHER_UPDATES) [NR-TF-WF][NR-WF] | Datadog notifies on every transition. Suppress per state with `{{^is_recovery}}…{{/is_recovery}}` etc. [DD-VARS]. Acknowledgement is not a monitor event | **no** | Map CLOSED-off to wrapping the handles in `{{^is_recovery}}`. ACK and OTHER_UPDATES → `note`. |
| `muting_rules_handling` (NOTIFY_ALL_ISSUES, …) [NR-TF-WF] | A downtime always suppresses (no per-recipient override) | **no** | `warn` when NOTIFY_ALL_ISSUES is used with muting rules. |
| Workflow enrichments (≤2 NRQL queries attached to the notification) [NR-WF] | No equivalent. Nearest: link variables (`{{log.link}}`), or Workflow Automation | **no** | `manual` note listing the enrichment NRQL. |
| Destination EMAIL | `@user@domain` [DD-NOTIFY] | **yes** (`common.go` `Handle`) | OK. |
| WEBHOOK (URL, headers, Handlebars payload) [NR-DEST] | `datadog_webhook` resource (payload uses Datadog `$VARIABLES`; [DD-WEBHOOK] not re-read in this audit) + `@webhook-<name>` | **partly**: handle only; the integration is not created and the payload is dropped (note) | F14: generate `datadog_webhook`. Translate the payload as a draft with a `warn`. Header secrets stay manual. |
| SLACK (OAuth; not creatable in New Relic Terraform) [NR-TF-DEST via research] | `@slack-<account>-<channel>`; `datadog_integration_slack_channel` | **partly**: `warn`, no handle | Read the channel name from the channel properties. Emit the handle + the slack_channel resource. The workspace must already be installed in Datadog. |
| PAGERDUTY (service/account integration) | `@pagerduty-<service>`; `datadog_integration_pagerduty_service_object` | **partly**: `warn`, no handle | Emit the handle from the service name. The service key is manual (secret). |
| MS Teams, Jira, ServiceNow, Opsgenie, EventBridge, mobile push | `@teams-…` (`datadog_integration_ms_teams_tenant_based_handle`), `@jira-…`, `@servicenow-…`, `@opsgenie-…` (`datadog_integration_opsgenie_service_object`). EventBridge and mobile: **UNCONFIRMED** | **partly**: generic `warn` | Add a kind per destination. Opsgenie and on-call handles are not on the official handle list [DD-NOTIFY]; verify. |
| Handle must exist in Datadog | Not documented whether create/validate rejects an unknown handle (Monitor Quality flags misconfigured channels [DD-MQ]) | **no** check | Pre-flight: list integrations through the API (read-only) and `warn` on unknown handles. |

### B2. Which NRQL event types map to which Datadog monitor type

| NRQL source | Datadog monitor | Notes / caveats | Tool |
|---|---|---|---|
| `Transaction`, `TransactionError` (catalog-mapped attributes) | `query alert` on `trace.<op>.*` | - 100% of traffic [DD-TRACEMET].<br>- 5xx-only errors [DD-JAVA].<br>- Apdex T is set in the UI [DD-APDEX].<br>- The operation name is per service. | yes |
| Same, filtered on custom attributes | `trace-analytics alert` (indexed spans; only custom retention filters count, intelligent retention is excluded) [DD-APMMON][DD-RETENTION], or a generated `datadog_spans_metric` | Indexed spans undercount. A span metric has 100% fidelity but no history. | no → DDSQL/manual |
| `Span` | Same as above. The catalog treats it as Transaction entry spans. | NR `Span` includes child spans. | partly (risky) |
| `SystemSample`, `StorageSample`, `NetworkSample` | `query alert` on `system.*` | - `cpuPercent` = user+system+iowait+steal vs `100 - idle` [research N12, attribute dictionary].<br>- Disk is 0–1 in Datadog. | yes |
| `K8sContainerSample` | `query alert` / widgets on `container.*`, `kubernetes.*`, `kubernetes_state.container.*` | - `container.cpu.usage` is nanocores, `cpuUsedCores` cores (scaled by 1e9).<br>- `cpuCoresUtilization` / `memoryWorkingSetUtilization` are usage / limit x 100 over two metrics (max/min manual).<br>- `containerImage` includes the tag, `image_name` does not (warn).<br>- `uniqueCount(podName)` is `count_not_null` of a per-container metric by `pod_name` (dashboards only; manual with FACET or in a monitor).<br>- `status`, `reason`, `restartCountDelta`, `fs*`, `lastTerminated*`, `count(*)` stay manual. | partly |
| `K8sNodeSample`, `K8sPodSample`, `K8sDeploymentSample`, `K8sDaemonsetSample`, `K8sNamespaceSample` | Widgets on `kubernetes_state.*`, `kubernetes.*` and `system.cpu.*`; `query alert` for the measures | - Node CPU used (cores) is `(100 - system.cpu.idle) / 100 * system.cpu.num_cores` and percent of allocatable `(100 - idle) * cores / cpu_allocatable` (system check; max/min manual).<br>- `runningPods` is one Datadog series per namespace/deployment, so it is summed (`space: sum`), not averaged.<br>- `uniqueCount(podName)` / `uniqueCount(namespaceName)` is `sum:` of a metric that reports 1 per entity, read with the window maximum (works with FACET; dashboards only, manual in a monitor); `uniqueCount(nodeName)` is `count_not_null` by `kube_node`.<br>- `status` (Running) maps to the lowercase `pod_phase` / `phase`; `namespaceName` of `K8sNamespaceSample` has no Datadog tag (filter and facet manual).<br>- `fsCapacityUtilization` is a 0-1 fraction (divided by 100).<br>- Node `memoryUsedBytes`, `memoryWorkingSetBytes`, `allocatableMemoryUtilization`, `count(*)` and other attributes stay manual (no matching Datadog node metric). | partly |
| `ProcessSample`, `ContainerSample`, other `K8s*Sample` (volume, replicaset, ...) | Process monitors / `kubernetes.*`, `container.*` metrics | Not in the catalog. | no |
| Polled cloud integration samples (`Aws*`, `Azure*`, `Gcp*`) | `query alert` on `aws.*` etc. with `evaluation_delay` ~900 s [DD-MONCFG] | Not in the catalog. New Relic recommends event timer for these [NR-AGG]. | no |
| `Metric` (dimensional metrics: OTel, Prometheus, `apm.service.*`, cloud streams) | `query alert` on the mapped metric | The type matters: a New Relic count needs `sum`/`rate`, a summary `average` = sum/count [NR-METRIC]. | no (biggest coverage hole for modern accounts) |
| `Log` | `log alert` | - Indexed logs only; Flex logs are not alertable [DD-LOGMON].<br>- Max window 2 days [DD-LOGMON].<br>- Search is case-sensitive [DD-LOGSEARCH]. | yes |
| `PageView`, `JavaScriptError`, `AjaxRequest`, `BrowserInteraction` | `rum alert` (window 5 min–48 h) [DD-RUMMON] | Durations are in ns [DD-RUMDATA]. | yes |
| `PageViewTiming` (Core Web Vitals) | `rum alert` on `@view.largest_contentful_paint` etc. | Not in the catalog. | no |
| Baseline on log/RUM | Log-based or RUM-based metric (`datadog_logs_metric` / `datadog_rum_metric`) + `anomalies()` | A generated metric starts empty. Anomaly detection needs 3 seasons [DD-ANOM]. | manual (with advice) |
| Subqueries, JOIN | DDSQL alert. No public API or Terraform confirmed (per the tool's own note in `types.go`). | | auto_ddsql draft |

---

## C. Dashboards

| New Relic concept | Datadog equivalent | Tool (checked where) | What to do |
|---|---|---|---|
| Dashboard tags / idempotency (`nr-guid:`) | Dashboard `tags` accept only `team:<name>` [DD-TF-DASH] | **no**: writes non-team tags (`dashboard_json.go` 28) | F21: keep only `team:`. The guid is already in the description. Add a `datadog_dashboard_list` "Migrated from New Relic". |
| Pages (≤25) [NR-NG-DASH] | Tabs (≤100, names ≤100 chars; Terraform `tab` block with `widget_ids` `@N`) [DD-TF-DASH][DD-DASH-CONF], or separate dashboards | **partly**: one dashboard per page (`dashboard.go`) | F23: use tabs. Truncate page names >100 chars with a note. |
| 12-column grid; row/col start at 1; height 1–32 (CONFLICT: Terraform says 1–12) [NR-NG-DASH][NR-TF-DASH] | `ordered` + `reflow_type=fixed`, 12 columns, x/y from 0 [DD-TF-DASH] | **yes** (`dashboard.go` `layoutOf`) | Pixel height per unit is undocumented on both sides; check in Phase 4. |
| viz.line / viz.area / viz.stacked-bar | timeseries line / area / bars | **yes** | OK. |
| viz.bar (categorical) | toplist (or the Bar Chart widget [DD-WTYPES]) | **yes**: toplist for FACET; query_value for a single value | OK. |
| viz.billboard (+ thresholds) | query_value + `conditional_formats`; a FACET billboard → toplist | **yes** (`conditionalFormats`) | The direction inference ("higher is worse") is a guess; `warn` instead of `note`. |
| viz.table | query_table (columns joined by group; N/A where groups do not overlap) [DD-WTYPES] | **yes** | OK. |
| viz.pie (requires FACET) [NR-CHARTS] | pie (`sunburst`) | **yes** | OK. |
| viz.histogram | distribution (one query only; extra queries ignored) [DD-DIST] | **yes**; FACET dropped with a `warn` | `warn` when there are >1 queries. |
| viz.heatmap (`histogram()` per facet) | heatmap is a metric distribution over time; there is no value-bucket × facet form [DD-HEATMAP] | **partly** (`warn`) | OK. |
| viz.funnel | Funnel widget: RUM / Product Analytics only [DD-FUNNEL] | **manual** | OK. |
| viz.json, viz.bullet, gauge, event-feed, custom viz | none; list_stream for event feeds | **manual** | event-feed → `list_stream` could be automated. |
| viz.markdown (variables allowed in text, Mermaid) [research NRWN26] | note widget | **yes** (`markdown`) | `warn` on `{{var}}` or Mermaid inside the markdown. **UNCONFIRMED:** template variables in Datadog note text. |
| Log table | list_stream (logs) | **yes** (`logTable`) | OK. |
| Multiple NRQL queries per widget (≤20) | Several queries + formulas in one request | **yes** | OK. |
| Cross-account `accountIds` | One `cross_org_uuids` per query; metrics, logs, CI and audit only [DD-CROSSORG] | **no**: account ids ignored | F26: account→env/org map; `warn` when there are >1 accounts. |
| SINCE in a widget | The New Relic picker overrides SINCE unless the widget ignores the time picker [NR-TIME]. Datadog `time` is a fixed local timeframe [DD-WCFG] | **wrong**: always sets `time` (`applyTime`) | F22: set `time` only when `platformOptions.ignoreTimeRange` is true. |
| UNTIL | Datadog `time.fixed` | **partly**: dropped with a `warn` | OK, or map to fixed. |
| COMPARE WITH | `timeshift()` / `calendar_shift()` (day/week/month_before deprecated) [DD-TIMESHIFT]; query_value `comparison` | **yes** (`dashboard_query.go` ~585) | OK. |
| TIMESERIES n / AUTO / MAX | `.rollup(agg, n)`; automatic intervals; ≤1500 points [DD-ROLLUP] | **yes** | NR AUTO buckets ≠ DD auto rollups. Shapes differ but the numbers are fine. |
| FACET default 10 / LIMIT n / LIMIT MAX [NR-NRQL] | `top(q, n, 'mean','desc')`; sort `count` | **partly**: scalar widgets get limit 10; timeseries without LIMIT get every group (note only) | Apply `top(…,10)` by default on timeseries too. |
| Facet "Other" series (`facet_show_other_series`) [NR-TF-DASH] | none | **no**: unhandled raw key, note | `warn` when true. |
| Linked facets / "filter the current dashboard" / linked dashboards [NR-FACETLINK] | Custom links with `{{$var}}` + `&tpl_var_X=` URL [DD-TV] (nearest) | **no** (raw key `facet`: note) | F25: `manual` when set; draft a custom link. |
| `ignoreTimeRange` (platformOptions) | Widget `time` | **no** | F22. |
| `refreshRate` per widget | None per widget (**UNCONFIRMED**) | **no** (note) | `note` is fine. |
| Units / `dataFormatters` / `units` overrides [NR-TF-DASH] | `number_format` / `custom_unit` / unit overrides [DD-WCFG] | **no** (note) | F24. Units are also a scale risk: s vs ns, bytes vs MB. |
| Colors / per-series overrides | style palette per request (per-series is not the same) [research DD widgets] | **no** | F24. |
| yAxisLeft min/max/zero | `yaxis` | **yes** | OK. |
| yAxisRight (series list) | `on_right_yaxis` per request | **no** | F24. |
| `nullValues` (default/remove/preserve/zero) | `fill()` (metrics only, ≤600 s) [DD-INTERP] | **no** | F24. |
| Line/area thresholds (from/to/severity) | timeseries `markers` | **no**: `warn` "not in alertSeverity/value form" (15 widgets in the live run) | F24. |
| Table thresholds per column | `conditional_formats` per column | **partly** | F24. |
| `initialSorting` | query_table `sort` | **no** | F24. |
| Legend enabled | `show_legend` | **yes** | OK. |
| Variables, NRQL type (`uniques()`/`keyset()`) [NR-DASHVAR] | Tag-prefix template variable; values come from tags (48 h for metrics) [DD-TV] | **yes**; the variable's WHERE filter is dropped with a note (`dashboard_vars.go`) | OK. Consider `available_values` from a one-off NRQL run. |
| ENUM (with titles) | `available_values` (no display titles) | **yes**; titles lost silently | Lowercase values; note lost titles. |
| STRING (free text) | none | **manual** | OK. |
| Replacement strategy IDENTIFIER / NUMBER | none (Datadog variables only filter or group) | `warn` | IDENTIFIER (event type or FACET swap) should be `manual`. |
| "Include variable" off (`options.excluded`), `ignoreTimeRange`, `hiddenOnVariablesBar` [NR-DASHVAR][NR-NG-DASH] | `*` default | **no**: not discovered | Discover the variable options. |
| Variables in widget titles [NR-DASHVAR] | **UNCONFIRMED** in Datadog | **no** | `note`. |
| Permissions PRIVATE / PUBLIC_READ_ONLY / PUBLIC_READ_WRITE [NR-TF-DASH] | `restricted_roles` or `datadog_restriction_policy` (do not combine) [DD-TF-DASH][research DD/configure] | **no**: not discovered | F27. PRIVATE and READ_ONLY → `manual` decision on roles. |
| Public live URLs (expire after 30 days) [NR-SHARE] | Shared dashboards: public, invite, embed. Unsupported widgets show no data. Not manageable in Terraform (no resource found) [DD-SHARE] | **no** | `manual` checklist item. |
| `datadog_dashboard_json` drift | StateFunc strips ids/author/url; no normalisation of server-added defaults (likely perpetual diffs, inferred) [DD-TF-DASHJSON] | Widget ids are stable (`stableWidgetID`), JSON sorted | After the first apply, run `terraform plan` and record any diffs. Consider `datadog_dashboard` (has `validate`). |
| Resource naming | — | Name slug + hash (`dashboard.go` `page`) | F30: hash only. |

---

## D. NRQL → Datadog translation pitfalls

| NRQL | Datadog | Semantic difference | Tool |
|---|---|---|---|
| `count(*)` on events | `sum:trace.<op>.hits{}.as_count()`; log/RUM `count` | - New Relic Transaction events are sampled (default 2000 per minute per agent), while Datadog trace metrics are 100% [NR-SAMPLING][DD-TRACEMET]. New Relic will read lower under load.<br>- `as_count()` switches the monitor to "aggregate the window, then compute"; use `sum` only [DD-ASCOUNT]. | yes; parity tolerance absorbs sampling |
| `count(attr)` (non-null) | none on metrics | — | cannot → DDSQL |
| `average(duration)` | `avg:trace.<op>{}` (distribution) | - `avg(last_Xm)` over intervals is an average of averages [DD-METRICS] (inference).<br>- New Relic is a true event average. | yes |
| `average(x)` on a gauge (infra) | `avg:system.*` | A Datadog gauge keeps the last value per flush and is interpolated up to 300 s [DD-INTERP]. | yes |
| `percentile(x, n)` | `pN:` on a distribution (p50/75/90/95/99, computed globally) [DD-DISTR]; logs/RUM `pcN` | - New Relic percentiles are approximate [NR-NRQL].<br>- A Datadog dashboard query_value over a window = average of per-interval percentiles (the tool already warns).<br>- Percentiles not in the list → cannot. | yes |
| `percentile` on spans vs metrics | Span measures are indexed (sampled by retention) [DD-RETENTION] | Different populations. | n/a |
| `median(x)` | p50 | p50 is not in `search_percentiles` for RUM/logs (live: manual). | partly |
| `apdex(d, t:)` | `trace.<op>.apdex`, T set per service [DD-APDEX] | NRQL default T = 0.4 s and ignores errors; the New Relic UI T = 0.5 s and counts errors as frustrated [NR-APDEX][research]. Datadog counts errors as frustrated. **The tool assumes default T=0.5** (`metric.go` `apmAgg`). | auto_warn. Fix the default to 0.4 for NRQL. |
| `rate(count(*), 1 minute)` | `.as_rate()` (per second), threshold ÷60 | Without TIMESERIES New Relic returns one averaged value [NR-NRQL]. | yes (rescaled) |
| `percentage(count(*), WHERE …)` | `errors.as_count()/hits.as_count()*100` | The errors metric uses Datadog's error definition (5xx on server spans), while New Relic counts 4xx, with 404 handling depending on the agent and expected errors excluded [DD-JAVA][NR-ERR]. | yes, but should `warn` |
| `filter(agg, WHERE …)` | extra tag scope / search terms | Only tag-mapped attributes. | yes |
| `uniqueCount(x)` | `cardinality` (logs/RUM); `count_not_null` counts **series** [DD-COUNTFN] | - New Relic is exact ≤256 values, then HyperLogLog [NR-NRQL].<br>- Summing Datadog per-bucket unique counts overcounts [research D21].<br>- APM → DDSQL. <br>- Infra tag attributes (`hostname`, `podName`): `count_not_null` of a presence metric by that tag, dashboards only. | partly |
| `uniques(x)` | — (returns a list) | The catalog maps it to `cardinality`, which is wrong (a list, not a count). | **bug-ish**: make it a table/manual |
| `latest(x)` | time aggregator `last` | Ties are random in New Relic [NR-NRQL]. Alerts: unsupported. | dashboards yes |
| `min/max/sum` | same | `max` as the time aggregator collides with occurrence semantics (gap 2). | yes |
| `stddev`, `derivative`, `histogram`, `cdfPercentage`, `funnel`, `keyset`, `bytecountestimate`, `if()`, `capture()`, `aparse()` | none / visual only | — | unsupported → DDSQL/manual (correct) |
| `WHERE a = 'X'` | `tag:x` | Datadog lowercases tag values; the host was seen case-preserved [DD-TAGS]. Log/RUM attribute values are case-sensitive [DD-LOGSEARCH]. | **no normalisation** |
| `LIKE '%x%'` | `tag:*x*` / `@f:*x*` | New Relic is case-insensitive; Datadog is case-sensitive. No wildcards inside quotes [DD-LOGSEARCH]. | **no normalisation** |
| `RLIKE` | DDSQL `REGEXP_LIKE` | New Relic RE2 anchors the full string; DDSQL anchoring is undocumented [research N1, D25]. | DDSQL |
| `OR` / `NOT` in WHERE (metrics) | `IN` / `NOT IN`, `!tag:` [DD-ADVFILTER] | The tool refuses OR on metrics. Datadog boolean filters exist [DD-ADVFILTER]. | partly. Could map OR on one tag to IN. |
| `IS NULL` | logs `-@f:*` | Metrics: no clean equivalent. | partly |
| FACET (default 10, max 5000; ordered by the first SELECT) [NR-NRQL] | `by {}` + `top()` (5/10/25/50/100) [DD-RANK] | "Other" bucket: none. Datadog default group cap for metrics: **UNCONFIRMED**. | partly |
| FACET CASES / buckets() | none | — | manual |
| TIMESERIES AUTO / n | Datadog auto rollup / `.rollup(agg, n)`; rollup aligns to UNIX time [DD-ROLLUP] | Bucket alignment differs: New Relic aligns to the end of the range [research N2]. | yes |
| SINCE / UNTIL | widget `time` / dashboard range | No SINCE = 1 h in New Relic [NR-TIME]. See C for picker semantics. | partly (wrong default) |
| WITH TIMEZONE | `calendar_shift(…, tz)` | New Relic runs queries in UTC, and the user zone affects display only [NR-TIME]. The tool hardcodes `"UTC"` in calendar_shift. | partly |
| COMPARE WITH | `timeshift` / `calendar_shift` | Facets are chosen from the primary range only in New Relic [NR-NRQL]. | yes |
| SLIDE BY | `moving_rollup` (dashboards); rolling window (monitors) | — | note |
| EXTRAPOLATE | not needed (trace metrics are unsampled) | Applies only to sampled event types [NR-NRQL]. | note |
| Subquery / JOIN | DDSQL CTE/JOIN | No public DDSQL API or Terraform. | auto_ddsql |
| Units | — | - Transaction.duration is in s; Datadog trace metrics in s (catalog assumption) vs span `@duration` in ns.<br>- RUM is in ns [DD-RUMDATA].<br>- Disk: % vs fraction. | catalog handles the known ones |
| Errors | — | - Datadog server spans flag only 5xx by default [DD-JAVA].<br>- New Relic counts 4xx as errors. Its Python, Node and Go agents ignore 404 by default (research N8/N14); the Java default is not stated in the docs.<br>- STATUS.md observed New Relic Java counting 404, while Datadog showed 0.<br>- Expected errors are excluded from New Relic error rate and Apdex [NR-ERR].<br>- **UNCONFIRMED:** the New Relic Java defaults. | not flagged |

---

## E. Best practices to bake in

**Datadog**
- Monitor names should say what and where, prefer multi-alert to one monitor per host, and every monitor should carry priority, team/service/env tags and template variables [DD-BP]. The tool does not set priority.
- Run Monitor Quality after apply. It flags: muted for over 60 days, missing recipients, cloud metrics with no evaluation delay, misconfigured channels, monitors stuck in alert [DD-MQ]. Make it part of the post-apply checklist.
- Use about 900 s `evaluation_delay` on cloud metrics and 60 s for division formulas [DD-MONCFG].
- Set `no_data_timeframe` to at least 2× the evaluation window [DD-API-MON]. The tool notes this but allows shorter values.
- Always set `require_full_window` explicitly: the Terraform default is `true` [DD-TF-MON]. The tool already sets `false`.
- Use notification rules for central routing; they are the only way to get Slack/Teams threading [DD-NRULES][DD-NOTIFY].
- Escape `${` and `%{` in HCL heredocs [HCL]. The tool already does.
- Migrate only dashboards that are in use, and design them around the questions they answer [DD-MIGBLOG].
- Dashboard layout: an overview group first, groups instead of notes, universal template variables [DD-INTDASH].
- No first-party New Relic → Datadog alert-migration guide exists. Datadog's New Relic integration only ingests New Relic alerts as events [DD-NRINT]. Crest Data offers a paid dashboard-conversion service [DD-CREST].

**New Relic (what the source intended)**
- One policy per audience or team, an owner and a runbook on every condition, decisions to cut noise, and tune or remove flapping or unrouted conditions [NR-BP].
  - Carry the runbook into the monitor.
  - Flag conditions with no route, and conditions that never fired, as "consider retiring".
- Delay: query data at least 3 minutes old for multi-host apps, and use event timer for cloud integrations [NR-NRQLCOND]. Translate these into `evaluation_delay` defaults per source kind.
- Naming convention: `P2 | High Avg Latency | WebPortal App` [NR-COND]. Parse the priority prefix into Datadog `priority`.

**Migration process (project practice; not a vendor doc)**
- **Run both platforms in parallel.**
  - Datadog monitors start as `draft_status=draft`, or route to a test channel.
  - Promote per policy after the parity check and a fire drill (PLAN Phase 4.2).
- **Backtest before cut-over.** Compare New Relic incident history with Datadog breach timelines over the same 7–30 days (F20).
- **Baseline conditions need history in Datadog.** Anomaly detection needs 3 seasons [DD-ANOM]. Plan a ≥3-week parallel run, or start with `basic`.
- **Make cut-over reversible.** Keep New Relic conditions enabled but with routing removed, until Datadog is confirmed.
- **Fix data parity before alert parity.** Errors 4xx/5xx, Apdex T, host/service name case and operation names (STATUS.md).

---

## F. Recommended work items

Status column: what the item should report when it cannot do the job fully. **auto** means the behaviour is exact; **auto_warn** means an approximation; **manual** means a human must finish it.

| ID | What | Why | Package / file | Size | Status when not exact |
|---|---|---|---|---|---|
| F1 | Decode the full `issuesFilter`: attribute, **operator** and values. Model predicates; route on policy, priority and conditionName; anything else → manual. A rule with no route → `warn`, not `note`. | Gap 1. Silent loss or over-notification. | `source/newrelic/discover.go`, `queries.go`; `model.Workflow`; `translate/datadog/translate.go` `TranslateAll`, `wireHandles` | M | manual for tag/accumulation filters; warn when no route |
| F2 | Conditional handles: a priority filter → `{{#is_alert}}`/`{{#is_warning}}` blocks; CLOSED trigger off → `{{^is_recovery}}`; ACK/OTHER_UPDATES → note. | Recipients get the same states as in New Relic. | `translate.go` `message` | S | auto |
| F3 | Occurrence-aware query builder:<br>- Inner `.rollup(<nr agg>, aggregation_window)`.<br>- Outer time aggregator chosen by operator and occurrences (min/max).<br>- Window = threshold_duration.<br>- For log/RUM, only when duration == window; otherwise `warn`. | Gap 2. The largest behaviour change. | `translate.go` `applyStatic`, `signal.lhs`; `metric.go`; `search.go` | M | auto_warn until a backtest proves it, then auto |
| F4 | Interim guard: `additive && window > aggregation_window` → `warn` (or scale the threshold by n). | Count thresholds are off by n×. | `translate.go` | S | auto_warn |
| F5 | Discover the missing condition fields:<br>- `fillOption`, `fillValue`<br>- `violationTimeLimitSeconds`<br>- `runbookUrl`, `titleTemplate`<br>- `signalSeasonality`<br>- signal `evaluationDelay`<br>- `ignoreOnExpectedTermination`<br>- `nrql.evaluationOffset`, `dataAccountId`<br>- the condition entity guid + tags<br><br>Verify the field names live (the queries are marked UNSURE). | Gap 5. | `queries.go`, `discover.go`, `model/model.go` | S–M | n/a |
| F6 | Gap fill: `static 0` → `default_zero()`/`fill(zero)`; `last_value` → `fill(last, 600)`; `none` on counts → note; log/RUM → warn. | Firing on gaps differs. | `metric.go`, `translate.go` | S | auto_warn |
| F7 | `close_violations_on_expiration` → `on_missing_data=resolve` where accepted, else warn. Log/RUM loss of signal → `on_missing_data=show_and_notify_no_data`. Add `on_missing_data` and `timeout_h` to `Options`. | Monitors stay in alert in Datadog. | `translate/datadog/types.go` `Options`; `target/datadog/terraform.go` `writeMonitor` | S | warn if not expressible |
| F8 | Message and name:<br>- runbook line<br>- `{{tags.X}}` → `{{X.name}}` (only for group-by tags)<br>- `title_template` → name<br>- `violation_time_limit` → `renotify_interval` (per G4) | Runbooks and context are lost; variables render empty. | `translate.go` `message`, `TranslateRule` | M | auto; warn for untranslatable variables |
| F9 | Priority: catalog map CRITICAL→P?, plus `{{override_priority}}` in the warning block; parse a `Px \|` name prefix. | No priority → routing and Monitor Quality noise. | `types.go`, `translate.go`, `mapping/default.yaml` | S | auto |
| F10 | Disabled conditions → `draft_status="draft"` (check that the provider version in `versions.tf` supports it). | Avoids live pages from conditions that are off. | `types.go`, `terraform.go` | S | auto |
| F11 | Incident preference: PER_CONDITION + FACET → `notify_by=["*"]`; `new_group_delay` from evaluation_delay; PER_POLICY → warn plus a decision. | Notification volume. | `translate.go`, `types.go`, `terraform.go` | S | auto_warn (PER_POLICY) |
| F12 | Discover non-NRQL and infra conditions (REST v2 + infra API, read-only guard). List them as manual with their settings; later translate APM metric conditions. | Gap 3. Currently silently missing. | `source/newrelic` (new REST client), `report` | M | manual |
| F13 | Muting rules → `datadog_downtime_schedule`:<br>- scope / `monitor_tags`<br>- RRULE from DAILY/WEEKLY/MONTHLY + `end_repeat`/`repeat_count`<br>- timezone<br>- end-notification mapping<br><br>Unsupported operators → manual. | Planned maintenance would page in Datadog. | `source/newrelic`; new `translate/datadog/downtime.go`; `target/datadog` | M | auto / manual per rule |
| F14 | Notification integrations as code:<br>- `datadog_webhook` (URL; payload draft translated from Handlebars, warn)<br>- `datadog_integration_slack_channel` + handle<br>- `datadog_integration_pagerduty_service_object` (service key manual)<br>- Teams and Opsgenie<br><br>Pre-flight check that the handles exist. | Today every non-email route needs hand work. | `target/datadog` (new `notifications.tf`), `translate.go` `Handle`, `internal/datadog` (read-only list) | M | auto_warn (payload), manual (secrets) |
| F15 | Case normalisation: lowercase tag values (per-attribute `case` in the catalog; host = preserve or mapped); warn on mixed-case LIKE/= on log/RUM fields. **Metric filters done**: non-host tag values are lowercased, host values keep case (`scopeValue` in `metric.go`); log/RUM warning not done. | Gap 6. Filters match nothing. | `metric.go`, `search.go`, `mapping/mapping.go` + `default.yaml` | S | auto / warn |
| F16 | Error-definition warning on every error/percentage monitor and widget; a catalog option to add 4xx (`http.status_code` tags) to the numerator; Apdex default T=0.4 when NRQL omits `t:`. | Gap 7. | `metric.go`, `mapping/default.yaml` | S | auto_warn |
| F17 | Anomaly: clamp `interval` ≤ alert_window/5; seasonality → agile/robust; note the enterprise-plan requirement; AT_LEAST_ONCE → threshold < 1. | Invalid or degraded anomaly monitors. | `translate.go` `baseline` | S | auto_warn |
| F18 | Catalog coverage: `Metric` (dimensional), `PageViewTiming`, `ProcessSample`, K8s/container samples, the main cloud samples (with a default `evaluation_delay` of 900 s). | Modern accounts are mostly these. | `mapping/default.yaml`, `metric.go` (Metric needs metric-name mapping) | L | manual when unmapped |
| F19 | For custom-attribute filters and log/RUM baselines, generate `datadog_spans_metric` / `datadog_logs_metric` / `datadog_rum_metric` + a monitor on the metric. Warn that history starts at apply. | Avoids indexed-span undercounting and enables anomalies. | `translate/datadog`, `target/datadog` | L | auto_warn |
| F20 | Validation upgrades:<br>- An alert backtest: per-window breach timeline on both sides (NRQL `TIMESERIES <window>` vs the Datadog query with the same rollup), occurrences applied, compared with New Relic incident history (`NrAiIncident` events; not re-verified in this audit).<br>- "Empty on both sides" becomes its own verdict, not `match`.<br>- Per-group comparison for FACET. | Today validate cannot see gaps 2 and 6. | `validate/validate.go`, `validate/nrql.go` | M–L | n/a |
| F21 | Dashboard tags: `team:` only; keep the guid in the description; optional `datadog_dashboard_list`. | Gap 4. **Must fix before the first apply.** | `dashboard_json.go`, `dashboard_types.go`, `target/datadog/dashboards.go` | S | auto |
| F22 | Widget time: only write `time` when `platformOptions.ignoreTimeRange=true`; otherwise drop SINCE with a note (the New Relic picker wins by default). | Gap 8. | `dashboard_widgets.go` `applyTime`, `parseRaw` | S | auto |
| F23 | Pages → tabs (option `--pages=tabs\|dashboards`). Verify the JSON shape of `tabs` in `datadog_dashboard_json`. | Keeps one dashboard per New Relic dashboard. | `dashboard.go`, `dashboard_json.go`, `target/datadog/dashboards.go` | M | auto |
| F24 | rawConfiguration coverage: units/dataFormatters → number_format/custom_unit; colors → palette; yAxisRight → `on_right_yaxis`; nullValues → fill; line thresholds → markers; table thresholds per column; initialSorting → sort. Lost keys → `warn`. | Visual and unit fidelity; 15 live widgets warn today. | `dashboard_widgets.go` | M | auto / auto_warn |
| F25 | Facet linking and linked dashboards → manual, with a drafted custom link (`tpl_var_` URL). | Lost interactivity. | `dashboard_widgets.go` | M | manual |
| F26 | Cross-account: an account→filter map (env tag or `cross_org_uuids`); warn when there are >1 accounts or the account differs from the discovered one; multi-account discover. | Silent mixing of accounts. | `mapping`, `dashboard_query.go`, `source/newrelic` | S–M | auto_warn |
| F27 | Discover dashboard `permissions` → `restricted_roles` decision; shared/public links → manual checklist. | Access changes silently. | `queries.go`, `dashboard.go` | S | manual |
| F28 | Default `top(10)` on faceted timeseries; `LIMIT MAX` → no top; "Other" series → warn. | Visual parity. | `dashboard_widgets.go` `timeseries` | S | auto |
| F29 | Variables: lowercase enum values; note lost enum titles; IDENTIFIER → manual; discover the `options` (excluded, ignoreTimeRange). | Variable filters that match nothing. | `dashboard_vars.go`, `queries.go` | S | auto / manual |
| F30 | Stable Terraform addresses: id-only names (hash of the New Relic id) + `moved {}` blocks for existing addresses. | Gap 10. A rename destroys the monitor or dashboard. | `target/datadog/terraform.go` `ResourceName`; `dashboard.go` `page` | S | n/a |
| F31 | Status policy: promote behaviour-changing notes to `warn`. Affected notes: no route, incident preference, occurrence semantics, close-on-expiration, lost rawConfiguration keys, SINCE handling. | Today these items report `auto`. | `translate/datadog/*` | S | auto_warn |

**Test-bed coverage to add** (so these paths are exercised; none of these are in `testbed/newrelic` today):
- a priority-filtered workflow, and a tag-filtered one
- Slack and PagerDuty destinations
- a muting rule
- a legacy APM condition and an infra host-not-reporting condition
- `fill_option` static and last_value
- a count condition with window 60 s and duration 300 s
- `close_violations_on_expiration`
- a runbook URL, a title template, and a description using `{{tags.x}}`
- a disabled condition
- linked facets and ignore-time-picker
- units, colors and right-axis widgets
- a cross-account query
- `FROM Metric`

---

## G. Open questions that need a human decision

1. **Routing model.** Per-monitor `@handles` (current), or Datadog Monitor Notification Rules keyed on `nr-policy`/`team` tags, which are closer to New Relic workflows? Rules apply only to monitors created or updated after the rule exists [DD-NRULES].
2. **PER_POLICY grouping.** Accept one notification per monitor, or try notification-rule bundling (Preview) or event correlation?
3. **Priority scale.** How do New Relic CRITICAL/HIGH (and `Px |` name prefixes) map to Datadog P1–P5?
4. **Renotify.** Replicate New Relic's reopen-and-renotify at `violation_time_limit` (default 3 days; 24 h in the test bed), or adopt a Datadog renotify policy?
5. **Error definition.** Change the Datadog tracer (`DD_TRACE_HTTP_SERVER_ERROR_STATUSES`) to match New Relic, or keep Datadog's 5xx and re-tune the thresholds? Who sets the Apdex T per service in Datadog?
6. **Disabled conditions.** Migrate them as `draft`, or skip them?
7. **Parallel run.** How long, and where do Datadog notifications go during it (test channel vs draft)? Baseline conditions need about 3 weeks of Datadog history.
8. **Pages.** Tabs, or dashboards per page?
9. **Accounts.** Do multiple New Relic accounts map to one Datadog org with `env` tags, or to several orgs (cross-org limits [DD-CROSSORG])?
10. **Naming.** Host and service name case mapping (seen: `CRUSADER` vs `Crusader`: a testbed variable typo; Datadog keeps host case); per-service APM operation names.
11. **Webhook payload.** Keep the New Relic JSON shape for downstream systems (ITSM), or adopt Datadog's payload? That affects whether consumers must change.
12. **Legacy conditions.** Report-only, or translate APM metric conditions too?
13. **DDSQL drafts.** Who adds them by hand until Datadog publishes an API or Terraform support?
14. **Anomaly monitors.** Is the Datadog org on a plan that allows anomaly creation through the API [DD-ANOM]? If not, those become manual.
15. **Parity tolerance.** Is 25% (counts) and 50% (others) acceptable given New Relic sampling, or should alerts be judged by the backtest (F20) instead?
16. **Pruning.** Migrate only conditions that fired or dashboards that were viewed recently [DD-MIGBLOG]? This needs a usage signal from New Relic (**UNCONFIRMED** which one is exposed for dashboards).

---

## Sources

**New Relic**
- [NR-NRQLCOND] https://docs.newrelic.com/docs/alerts/create-alert/create-alert-condition/create-nrql-alert-conditions/
- [NR-STREAM] https://docs.newrelic.com/docs/alerts/create-alert/fine-tune/streaming-alerts-key-terms-concepts/
- [NR-AGG] https://docs.newrelic.com/docs/alerts/create-alert/fine-tune/choose-your-aggregation-method/
- [NR-ANOM] https://docs.newrelic.com/docs/alerts/create-alert/set-thresholds/anomaly-detection/
- [NR-COND] https://docs.newrelic.com/docs/alerts/create-alert/create-alert-condition/alert-conditions/
- [NR-CLOSE] https://docs.newrelic.com/docs/alerts/incident-management/how-alert-condition-incidents-are-closed/
- [NR-LIM] https://docs.newrelic.com/docs/alerts/admin/rules-limits-alerts/
- [NR-PREF] https://docs.newrelic.com/docs/alerts/organize-alerts/specify-when-alerts-create-incidents/
- [NR-DEC] https://docs.newrelic.com/docs/alerts/organize-alerts/change-applied-intelligence-correlation-logic-decisions/
- [NR-SET] https://docs.newrelic.com/docs/alerts/admin/user-settings/
- [NR-ISS] https://docs.newrelic.com/docs/alerts/incident-management/Issues-and-Incident-management-and-response/
- [NR-TITLE] https://docs.newrelic.com/docs/alerts/create-alert/condition-details/title-template/
- [NR-DESC] https://docs.newrelic.com/docs/alerts/create-alert/condition-details/alert-custom-incident-descriptions/
- [NR-LOS] https://docs.newrelic.com/docs/apis/nerdgraph/examples/nerdgraph-api-loss-signal-gap-filling/
- [NR-MUTE] https://docs.newrelic.com/docs/alerts/get-notified/muting-rules-suppress-notifications/
- [NR-WF] https://docs.newrelic.com/docs/alerts/get-notified/incident-workflows/
- [NR-DEST] https://docs.newrelic.com/docs/alerts/get-notified/notification-integrations/
- [NR-BP] https://docs.newrelic.com/docs/new-relic-solutions/best-practices-guides/alerts-applied-intelligence/alerts-best-practices/
- [NR-EOL-REST] https://docs.newrelic.com/eol/2026/07/eol-07-31-26-rest-api-v2/
- [NR-TF-COND] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/nrql_alert_condition.html.markdown
- [NR-TF-WF] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/workflow.html.markdown
- [NR-TF-DEST] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/notification_destination.html.markdown
- [NR-TF-MUTE] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/alert_muting_rule.html.markdown
- [NR-TF-INFRA] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/infra_alert_condition.html.markdown
- [NR-TF-DASH] https://github.com/newrelic/terraform-provider-newrelic/blob/main/website/docs/r/one_dashboard.html.markdown
- [NR-NRQL] https://docs.newrelic.com/docs/nrql/nrql-syntax-clauses-functions/
- [NR-TIME] https://docs.newrelic.com/docs/nrql/using-nrql/query-time-range/
- [NR-METRIC] https://docs.newrelic.com/docs/data-apis/understand-data/metric-data/metric-data-type/
- [NR-SAMPLING] https://docs.newrelic.com/docs/data-apis/understand-data/event-data/new-relic-event-limits-sampling/
- [NR-ERR] https://docs.newrelic.com/docs/apm/agents/manage-apm-agents/agent-data/manage-errors-apm-collect-ignore-or-mark-expected/
- [NR-APDEX] https://docs.newrelic.com/docs/apm/new-relic-apm/apdex/apdex-measure-user-satisfaction/
- [NR-DASHVAR] https://docs.newrelic.com/docs/query-your-data/explore-query-data/dashboards/dashboard-template-variables/
- [NR-FACETLINK] https://docs.newrelic.com/docs/query-your-data/explore-query-data/dashboards/filter-new-relic-one-dashboards-facets/
- [NR-NG-DASH] https://docs.newrelic.com/docs/apis/nerdgraph/examples/nerdgraph-dashboards/
- [NR-CHARTS] https://docs.newrelic.com/docs/query-your-data/explore-query-data/use-charts/chart-types/
- [NR-SHARE] https://docs.newrelic.com/docs/query-your-data/explore-query-data/dashboards/share-charts-dashboards-externally/
- [research NRWN26] https://docs.newrelic.com/whats-new/2026/03/whats-new-3-28-in-dashboards/
- [research N12] attribute dictionary: https://docs.newrelic.com/attribute-dictionary/

**Datadog**
- [DD-TF-MON] https://github.com/DataDog/terraform-provider-datadog/blob/master/docs/resources/monitor.md
- [DD-API-MON] https://docs.datadoghq.com/api/latest/monitors/create-a-monitor/
- [DD-MONCFG] https://docs.datadoghq.com/monitors/configuration/
- [DD-METRICMON] https://docs.datadoghq.com/monitors/types/metric/
- [DD-ASCOUNT] https://docs.datadoghq.com/monitors/guide/as-count-in-monitor-evaluations/
- [DD-ROLLUP] https://docs.datadoghq.com/dashboards/functions/rollup/
- [DD-LOGMON] https://docs.datadoghq.com/monitors/types/log/
- [DD-APMMON] https://docs.datadoghq.com/monitors/types/apm/
- [DD-RUMMON] https://docs.datadoghq.com/monitors/types/real_user_monitoring/
- [DD-ANOM] https://docs.datadoghq.com/monitors/types/anomaly/
- [DD-OUT] https://docs.datadoghq.com/monitors/types/outlier/
- [DD-VARS] https://docs.datadoghq.com/monitors/notify/variables/
- [DD-NOTIFY] https://docs.datadoghq.com/monitors/notify/
- [DD-AGG] https://docs.datadoghq.com/monitors/guide/alert_aggregation/
- [DD-NRULES] https://docs.datadoghq.com/monitors/notify/notification_rules/
- [DD-TF-NRULE] https://github.com/DataDog/terraform-provider-datadog/blob/master/docs/resources/monitor_notification_rule.md
- [DD-DT] https://docs.datadoghq.com/monitors/downtimes/
- [DD-TF-DT] https://github.com/DataDog/terraform-provider-datadog/blob/master/docs/resources/downtime_schedule.md
- [DD-MQ] https://docs.datadoghq.com/monitors/quality/
- [DD-BP] https://docs.datadoghq.com/monitors/guide/monitor_best_practices/
- [DD-WEBHOOK] https://docs.datadoghq.com/integrations/webhooks/ (not re-read in this audit)
- [DD-TF-DASH] https://github.com/DataDog/terraform-provider-datadog/blob/master/docs/resources/dashboard.md (the tags restriction is quoted from here)
- [DD-TF-DASHJSON] https://github.com/DataDog/terraform-provider-datadog/blob/master/docs/resources/dashboard_json.md and `datadog/resource_datadog_dashboard_json.go`
- [DD-DASH-CONF] https://docs.datadoghq.com/dashboards/configure/
- [DD-TV] https://docs.datadoghq.com/dashboards/template_variables/
- [DD-WCFG] https://docs.datadoghq.com/dashboards/widgets/configuration/
- [DD-WTYPES] https://docs.datadoghq.com/dashboards/widgets/types/
- [DD-DIST] https://docs.datadoghq.com/dashboards/widgets/distribution/
- [DD-HEATMAP] https://docs.datadoghq.com/dashboards/widgets/heatmap/
- [DD-FUNNEL] https://docs.datadoghq.com/dashboards/widgets/funnel/
- [DD-TIMESHIFT] https://docs.datadoghq.com/dashboards/functions/timeshift/
- [DD-INTERP] https://docs.datadoghq.com/dashboards/functions/interpolation/
- [DD-SHARE] https://docs.datadoghq.com/dashboards/sharing/shared_dashboards/
- [DD-CROSSORG] https://docs.datadoghq.com/account_management/org_settings/cross_org_visibility/
- [DD-METRICS] https://docs.datadoghq.com/metrics/
- [DD-DISTR] https://docs.datadoghq.com/metrics/distributions/
- [DD-TAGS] https://docs.datadoghq.com/getting_started/tagging/
- [DD-ADVFILTER] https://docs.datadoghq.com/metrics/advanced-filtering/
- [DD-COUNTFN] https://docs.datadoghq.com/dashboards/functions/count/
- [DD-RANK] https://docs.datadoghq.com/dashboards/functions/rank/
- [DD-TRACEMET] https://docs.datadoghq.com/tracing/metrics/metrics_namespace/
- [DD-JAVA] https://docs.datadoghq.com/tracing/trace_collection/library_config/java/
- [DD-APDEX] https://docs.datadoghq.com/tracing/guide/configure_an_apdex_for_your_traces_with_datadog_apm/
- [DD-RETENTION] https://docs.datadoghq.com/tracing/trace_pipeline/trace_retention/
- [DD-LOGSEARCH] https://docs.datadoghq.com/logs/explorer/search_syntax/
- [DD-RUMDATA] https://docs.datadoghq.com/real_user_monitoring/browser/data_collected/
- [DD-MIGBLOG] https://www.datadoghq.com/blog/datadog-migration-mindset/
- [DD-INTDASH] https://docs.datadoghq.com/developers/integrations/create-an-integration-dashboard
- [DD-NRINT] https://docs.datadoghq.com/integrations/new_relic/
- [DD-CREST] https://docs.datadoghq.com/integrations/crest-data-systems-new-relic-to-datadog-migration/
- [HCL] https://developer.hashicorp.com/terraform/language/expressions/strings
- Terraform resources confirmed to exist (docs files return HTTP 200): `datadog_webhook`, `datadog_spans_metric`, `datadog_rum_metric`, `datadog_logs_metric`, `datadog_monitor_notification_rule`, `datadog_restriction_policy`, `datadog_integration_slack_channel`, `datadog_integration_pagerduty_service_object`, `datadog_integration_ms_teams_tenant_based_handle`, `datadog_integration_opsgenie_service_object`, `datadog_downtime_schedule`, `datadog_dashboard_list`.
