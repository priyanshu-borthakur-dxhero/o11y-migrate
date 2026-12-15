# Plan: New Relic → Datadog migration tool (test bed + milestone 1)

## Context
The idea is a tool that **performs** a customer's move from another observability platform to Datadog, not just a report about it. It starts with New Relic (NR), and more source platforms get added later. Existing tools already cover parts of this: Datadog's own Splunk import, and Crest Data's NR-to-Datadog and Splunk-to-Datadog Marketplace apps convert dashboards and queries. Where we stand out:
- end to end: alerts and their recipients, dashboards, and later synthetic tests, SLOs and teams;
- every converted query checked against live data on both platforms (a parity report);
- later, a cost forecast;
- a translation library that improves with every migration DxHero runs.

Decisions so far:
- **Source:** an NR free account. It has one full user, 100 GB a month, 500 synthetic checks and no expiry, which is enough.
- **Target:** the DxHero Technology Datadog org. Everything created there is tagged so it can be found and removed.
- **Milestone 1:** alerts and dashboards.
- **Output:** Terraform first; a direct API apply comes later.
- **Where:** the user builds and runs everything on their Windows machine.

**Approach in one line:** run the storefront demo in two copies (one on New Relic, one on Datadog), create the NR setup as code, then have the tool discover it, translate it, generate Terraform and validate the result. Score the result against hand-made "golden" pairs, then compare the two UIs side by side and run an alert fire drill on both (Phase 4).

---

## Phase 0: Accounts and keys (user, about 1 hour)
1. **New Relic:** create a free account (note the region, US or EU) and one browser app for the storefront. Create a **User key** for the tool's read-only NerdGraph calls and a **License key** for the agents.
2. **Datadog, DxHero Technology org:**
   - Create a service account `o11y-migrate-test` with an application key scoped to `dashboards_read`, `dashboards_write`, `monitors_read`, `monitors_write` and `timeseries_query`.
   - Add `apm_read` and `logs_read_data` for validation.
   - Reuse the org's API key.
3. **Key storage:** keep keys in user environment variables or in files locked with `icacls` (owner only). Never put them in the repo, and the tool never prints or logs them.

## Phase 1: Test bed on Windows (user, 1 to 2 days)
1. **Two copies of the storefront.** Copy `apm-test-apps` to `apm-test-apps-nr`, and give the copy new ports: frontend 5400, gateway 8170, services 8171 to 8174. Each JVM then runs only one agent; two bytecode agents in one JVM can clash on trace headers. Keep the **same service names** in both copies.
2. **NR Java agent** (download it from New Relic): in the copy's `run-all-services.ps1`, add `-javaagent:newrelic.jar` plus `NEW_RELIC_APP_NAME=<service>`, `NEW_RELIC_LICENSE_KEY`, and `NEW_RELIC_APPLICATION_LOGGING_FORWARDING_ENABLED=true` for logs in context.
3. **NR browser agent:** paste the snippet from NR into the copy's `index.html`, and remove `datadogRUM-init.js` from the copy.
4. **NR infrastructure agent (Windows MSI)** on the host, set up to forward the copy's `logs\*.log`.
5. **Traffic:** extend `generate-traffic.ps1` (or the rum-apm-demo-traffic skill) so it drives both copies with the same pattern at the same time. Parity checks need comparable load.
6. **Check:** NR shows 5 services, 1 browser app, 1 host and logs. Datadog shows the same 5 services from the original copy.

## Phase 2: NR setup as code (`testbed/newrelic/`, Terraform `newrelic` provider)
Build a reproducible "customer" that can be rebuilt with `terraform apply` and removed with `terraform destroy`:
- **Dashboards:**
  - 4 to 5 dashboards adapted from New Relic's public quickstarts repo (Apache 2.0) for Java APM, infrastructure, browser and logs.
  - 1 hand-written **edge-case** dashboard covering FACET, TIMESERIES, `percentile()`, `percentage()`, `rate()`, `filter()`, COMPARE WITH, `uniqueCount()`, funnel, histogram, billboard thresholds, markdown, several pages, template variables, and a subquery/JOIN.
- **Alerts:**
  - 4 policies with about 12 NRQL conditions: static thresholds, baseline (anomaly), loss of signal, error rate per service, p95 latency, host CPU and disk, log error count, Apdex.
  - Workflows plus destinations: email and a dummy webhook.
- **Check in the NR UI before moving on:** every dashboard renders with data on every page; every condition shows under its policy; a test notification from each destination arrives. This is the "before" side that Phase 4 compares against.

## Phase 3: The tool (`o11y-migrate`, Go, single binary)
```
cmd/migrate/                CLI: discover | plan | generate | apply | validate | compare
internal/source/newrelic    NerdGraph client (GraphQL POST, cursor paging, rate limits) + discover
internal/model              vendor-neutral: Entity, Dashboard/Page/Widget/Query, AlertRule/Threshold/Window, NotifyTarget
internal/nrql               NRQL lexer + parser -> query AST
internal/mapping            YAML catalog: NR event/attribute -> Datadog metric/tag/facet (grows with every migration)
internal/translate/datadog  AST -> Datadog queries; widget map; condition -> monitor; destination -> @handle
internal/target/datadog     Terraform writer (datadog_dashboard_json, datadog_monitor) + JSON drafts
internal/validate           same window on both sides, compare
internal/report             HTML migration report: inventory, status per item, parity
internal/compare            headless-browser screenshots of NR and DD dashboards + side-by-side page (Phase 4)
testbed/                    NR Terraform setup + golden pairs
```
**Building blocks to write first:**
- `internal/secrets`: a masked `Secret` type that never prints its value, loaded from environment variables or owner-only files;
- `internal/snapshot`: writes raw API pages plus a `manifest.json`, and reads them back, so later steps run offline;
- atomic file writes (write to a temp file, then rename);
- strict YAML config loading that rejects unknown keys;
- CLI exit codes: 0 ok, 1 failed, 2 bad flags or config, 3 partial;
- `internal/datadog`: an HTTP client with retries, backoff, a request budget, and no redirects followed.

**NerdGraph is different:** every request is a POST with the cursor inside the request body. That needs a GraphQL client and a pager that builds the next request from the last response.

**Steps, in order:**
1. **discover** (read-only, NerdGraph queries only, never mutations):
   - `entitySearch`: APM apps, hosts, browser apps, dashboards, workloads;
   - dashboard pages, widgets with `rawConfiguration`, and variables;
   - alert policies and `nrqlConditionsSearch`;
   - workflows and notification destinations/channels.

   Saves raw pages, `manifest.json` and `inventory.json`.
2. **Migration report v0:** counts and lists, for example "5 services · 1 host · 1 browser app · 6 dashboards / 43 widgets · 12 conditions in 4 policies · 3 destinations".
3. **Translate alerts first** (fewer query shapes):
   - NRQL condition → Datadog monitor: query, thresholds, window, evaluation delay, no-data handling;
   - destination → `@email` or `@webhook-…` handle.

   Each item gets a status, tried in this order:
   - `auto`: a standard Datadog query;
   - `auto_ddsql`: the DDSQL backup, explained in its own section below;
   - `auto_warn`: an approximation, for example baseline → anomaly;
   - `manual`, with a reason.

   Nothing is ever dropped silently.
4. **Translate dashboards:**
   - widgets: line, area, bar, billboard → query value, table, pie, markdown, histogram/heatmap;
   - NR variables → template variables;
   - FACET → group by.
5. **generate:**
   - Terraform plus JSON drafts.
   - Every resource is tagged `migrated-by:o11y-migrate`, `source:newrelic` and `nr-guid:<guid>`, with team `migration-test`.
   - The user runs `terraform plan` and `terraform apply` against the DxHero Technology org, or lets `migrate apply --dir <folder>` do it (plan only; `--yes` to create).
   - `generate --dashboard <guid|name|page title>` writes just the selected dashboards (no monitors unless `--monitors`).
6. **validate:**
   - For each converted query, run the NRQL through NerdGraph and the Datadog query through the timeseries API over the same window, then compare within a tolerance: tight for counts, looser for percentiles.
   - Monitors also go through `POST /api/v1/monitor/validate`.
   - The result is a parity report per item.

## DDSQL as the backup step
When a New Relic query has no standard Datadog form (joins, subqueries, complex grouping), translate it to **DDSQL**, Datadog's SQL query language, before giving up. New Relic's query language is SQL-like, so many queries carry over almost word for word.
- **Checked on 2026-12-10:** DDSQL works in the Datadog org connected here, with 237 built-in tables. I haven't confirmed which org that is; confirm it's the DxHero Technology org.
- **Mapping:**

  | New Relic | DDSQL |
  |---|---|
  | `FROM Transaction` / `Span` | `dd.spans(...)` |
  | `FROM Log` | `dd.logs(...)` |
  | `FROM PageView` / `BrowserInteraction` | the RUM table function |
  | `FROM Metric` | `dd.metrics_timeseries(...)` / `dd.metrics_scalar(...)` |
  | `FACET` | `GROUP BY` |
  | `TIMESERIES 5 minutes` | `DATE_BIN` / `DATE_TRUNC` |
  | `percentile(x, 95)` | `APPROX_PERCENTILE(0.95) WITHIN GROUP (ORDER BY x)` |
  | `uniqueCount(x)` | `COUNT(DISTINCT x)` |
  | `SINCE` / `UNTIL` | the query's time range |
  | subquery / `JOIN` | CTE or `JOIN` |

  Unsupported: `ROLLUP`, `PERCENTILE()`, `->>`. Verify the exact RUM and spans function names in the spec (`ddsql_get_spec`) when building.
- **Where the output goes:**
  - a saved DDSQL query exported to a dashboard widget;
  - a DDSQL alert, which Datadog supports only for logs, metrics, RUM, spans and Product Analytics.
- **Limits:**
  - I found no public REST API for DDSQL (only the Datadog MCP server, in preview), and Terraform support isn't confirmed.
  - So in milestone 1, DDSQL items come out as reviewed drafts (the SQL plus where to put it), and the user adds them by hand.
  - Automate that step once Datadog publishes an API.
- **Validation:** during development, use the Datadog MCP `ddsql_run_query` to check that converted DDSQL returns data and matches New Relic.

## Golden pairs and scoring
- **Golden pairs:** for about 20 NR items (10 widgets and 10 conditions), a DxHero engineer builds the correct Datadog version by hand once and exports it as JSON to `testbed/golden/`. Tests compare the translator's output with them on meaning: query, grouping, thresholds and window.
- **Parse-rate test:** run the parser over every NRQL query in the public quickstarts repo, a large real-world corpus with no customer data.
- **Scoreboard per run:** the share of items that are `auto`, `auto_ddsql`, `auto_warn` and `manual`, and the parity pass rate. Record the first run as the baseline and raise it with every iteration.

---

## Phase 3.5: Gap fixes (from `MIGRATION-GAPS.md`)

The doc audit (2026-12-10) found gaps the first version of the tool does not cover. `MIGRATION-GAPS.md` has the 31 work items (F1 to F31) and 16 open decisions. Order of work, riskiest first:

| Step | Items | State |
|---|---|---|
| Dashboard tags: `team:` only, guid kept in the description (must precede the first apply) | F21 | done |
| Widget time follows the dashboard picker unless `ignoreTimeRange` | F22 | done |
| Alert "for N minutes" mapped to the same buckets (rollup plus min/max); ratio monitors rolled up per bucket; count thresholds scaled where bucketing is impossible | F3, F4 | done; Datadog accepts all 11 live monitors. Finding: min/max monitors reject `.as_count()`, so the bucketed form uses `rollup(sum, N)` without it. Firing behaviour not yet proven by a drill |
| Notification routing: full workflow filters, priority-aware handles, "no route" becomes a warning | F1, F2 | done (priority and condition-name filters; any other filter warns). Filter attribute names are unverified live: the test bed has no filtered workflow yet |
| Read the missing condition fields (fill option, violation time limit, runbook, evaluation offset, tags) | F5 | partly: fill option/value, violation time limit and runbook URL are read (verified live) and shown as warnings or a runbook line. Still to read: evaluation offset, title template, signal evaluation delay, entity tags |
| Promote behaviour-changing notes to `auto_warn` | F31 | partly (occurrence notes) |
| **Closest-widget substitution** (below) | new | partly: bullet becomes a single value and stacked-bar-percent becomes stacked bars, both `auto_warn` and titled "(approximated)". Scatter, JSON, event feed and funnel remain `manual` (see below) |
| Gap fill, loss of signal, runbook and message variables, priority, disabled conditions as drafts, incident preference | F6 to F11 | partly: gap fill and violation limit warn, runbook line added. F8 done: `{{tags.X}}` in a condition description becomes `{{X.name}}` when the monitor is grouped by X, otherwise it is removed with a warning (title_template and entity tags not done). F11 partly done (now with a unit test): PER_CONDITION policies with a grouped (`by {..}`) monitor get `notify_by = ["*"]` (Datadog accepted it; no dedicated unit test yet; `new_group_delay` not done). F9 done: every monitor gets `priority = 2` (NR critical) and the warning block carries `{{override_priority 'P3'}}`; Datadog accepted both. This P2/P3 mapping is a default of mine, not from the New Relic account, so please confirm it. F10 done: disabled NR conditions become `draft_status = "draft"` monitors (never evaluate or notify; provider supports it). F7 close-on-expiration now sets `on_missing_data=resolve` (Datadog accepted it). Not done: writing the fill into the query, log/RUM `show_and_notify_no_data`, `{{tags.x}}` rewrite, priority, draft status, notify_by |
| Discover non-NRQL and infra conditions, muting rules; notification integrations as code | F12 to F14 | planned |
| Case normalisation, error-definition warnings, anomaly clamps, catalog coverage | F15 to F18 | partly: F16 done (every error count/rate monitor or widget is `auto_warn` with the 5xx-vs-4xx explanation). Not done: F15 case normalisation, F17 anomaly clamps, F18 catalog coverage |
| Pages as tabs, widget formatting, linked facets, cross-account, permissions, variables, stable resource names | F23 to F30 | planned |
| Validation upgrades: alert backtest, "empty on both sides" as its own verdict, per-group FACET comparison | F20 | planned |

### Closest-widget substitution (decided 2026-12-10)
Today a widget with no Datadog form is `manual`: nothing deployed, a note widget in its place. Change this so the tool substitutes the closest widget that keeps the meaning, and says so.
- Status is `auto_warn`, never `auto`. The widget title gets a suffix such as "(approximated)" and its description records the New Relic original and what differs. The report counts approximated widgets.
- Confirmed with the Datadog widget expert (2026-12-10): scatter to `scatterplot` (two formulas as X and Y; faceting by an arbitrary dimension may be weaker), JSON and event feed to `list_stream` (less flexible columns), funnel only on RUM or Product Analytics data, so it stays `manual` for arbitrary NRQL. Scatter and list_stream still need building (M each).
- Original candidate mappings: bullet to query value with thresholds, stacked-bar-percent to a stacked timeseries with a percentage formula, funnel to a toplist of step counts (Datadog's funnel is RUM/Product Analytics only), JSON to a log list, event feed to `list_stream`, scatter to a scatter plot if the docs confirm it.
- Fall back to a note (`manual`) only when no widget keeps the meaning.
- Alerts stay stricter: a monitor that fires differently is riskier than a widget that looks different, so default `manual` unless the behaviour is equivalent.
- Tests: a golden pair per substituted widget; the report shows approximated counts.

## Phase 4: UI-to-UI comparison (after Phase 3's `terraform apply`; user 1 to 2 days, tool about 2 days)
**Why:** `validate` compares numbers through APIs. It doesn't show whether a migrated dashboard **looks and behaves** like the original, or whether an alert **fires in both places** when something breaks. This phase checks both in the two UIs, side by side, and produces a before-and-after gallery that doubles as a customer demo.

**Same window on both sides:** run traffic on both copies, then pick one fixed, absolute time window (for example the last full hour) and use it for every comparison.

### 4.1 Manual walkthrough (user, about half a day)
Open each NR dashboard and its migrated Datadog dashboard in two windows, set to the same window, and go widget by widget:
- **Per widget:** title; chart type; series and group names; values (roughly; exact numbers are `validate`'s job); units and axis; thresholds and colours; legend.
- **Per dashboard:** NR pages → Datadog tabs or groups; template variables filter every widget the same way on both sides; changing the time range redraws both the same way.
- **Record a verdict** per widget in `testbed/ui-review/verdicts.yaml`: `match`, `close` (say what differs) or `different` (say why). Each `close` or `different` becomes a translator or mapping fix, or a documented limit.

### 4.2 Alert fire drill (user, about half a day)
Inject the same fault into both copies at the same moment and watch both platforms.

| Fault | How | Conditions it should trip |
|---|---|---|
| Service down | stop one service's process in both copies | loss of signal, throughput |
| Error burst | the demo's error injection, or a small `/chaos/error` endpoint added to both copies | error rate, log error count |
| Slow responses | latency injection, or `/chaos/latency` | p95 latency, Apdex |
| Host CPU | a CPU stress loop for 10 minutes (one host, so it hits both sides) | host CPU |
| Disk | write a large temp file, then delete it | disk |

- **Record per condition:** time it fired on NR, time it fired on Datadog, notification received on both, recovered on both. **Target:** both fire, within one evaluation window of each other.
- **Baseline (anomaly) conditions** need several days of history on both sides. Drill them last, or mark them "not tested yet".

### 4.3 Automated side-by-side (`migrate compare`)
- **Browser:** headless Chrome or Edge driven by `chromedp` (pure Go, so the tool stays a single binary).
- **Sign-in:** a dedicated browser profile folder for the tool. You sign in to NR and Datadog in it once, by hand; the tool reuses that session and never sees a password.
- **URLs:**
  - NR: the dashboard `permalink` from `discover`.
  - Datadog: the dashboard URL from `generate`'s output, with `from_ts`, `to_ts` and `live=false` to pin the window.
  - NR's time-range URL parameters aren't confirmed yet; check them while building, and fall back to setting the time picker.
  - Use TV or kiosk mode where available, so screenshots leave out the account header.
- **Capture:** a full-page screenshot of every dashboard page on both sides, taken after the widgets finish loading.
- **Output, `out/compare/index.html`:**
  - per dashboard page, NR on the left and Datadog on the right;
  - under it, a widget table: NR widget | Datadog widget | status (`auto` / `auto_ddsql` / `auto_warn` / `manual`) | parity result from `validate` | your verdict from `verdicts.yaml`;
  - for the golden-pair widgets, a third column with the hand-made Datadog version, to show how close the tool gets to a person;
  - for alerts, the fire-drill table plus links to each NR condition and Datadog monitor.
- **No pixel diff:** the two UIs draw charts differently, so a pixel diff would flag everything. Numbers are checked by `validate`; looks are judged by a person.

### 4.4 Scoreboard additions
- Share of widgets rated `match` / `close` / `different`.
- Share of conditions that fired on both sides in the drill, and the median gap in time to alert.

**Done when:** every migrated dashboard has a side-by-side page with a verdict for every widget, every condition except the baseline ones has a drill result, and the compare page is clean enough to show a customer.

## Guardrails
- The tool only reads from New Relic. The NR Terraform setup is separate, and the user runs it.
- Datadog changes happen only through Terraform that the user applies, only in the DxHero Technology org, and always tagged. `terraform destroy` removes them.
- No customer data in the repo; test data comes from the test bed and public quickstarts only.
- Keys are never printed, logged or committed.
- The `compare` browser profile holds live sessions for both accounts, so treat it like a key: owner-only (`icacls`), never committed, zipped or shared, and deleted when testing ends.
- Screenshots can show account names, emails and IDs; keep them in `out/` (gitignored) and out of the repo.
- Fault injection only on the two test-bed copies on your machine.
- Coding is done by Sonnet 5.5 subagents.

## Verification
- **Unit:**
  - NRQL parser table tests plus the quickstart parse rate;
  - translator golden-pair tests;
  - a fake NerdGraph `httptest` server (cursor paging, 429s, errors) for discover;
  - `terraform validate` on the generated output.
- **End to end on Windows:**
  - run traffic on both copies for 30 minutes;
  - run `migrate discover`, then `plan`, then `generate`;
  - run `terraform apply`, then `migrate validate`;
  - open the report;
  - confirm that the Datadog dashboards and monitors appear under `migrated-by:o11y-migrate` and show data;
  - run `migrate compare`, open `out/compare/index.html`, and check that every dashboard page has both screenshots with data for the same window;
  - do the Phase 4 walkthrough and fire drill, and fill in `verdicts.yaml`;
  - finish with `terraform destroy`.

## Hand-off
After approval, copy this plan to `~/Downloads/o11y-migrate-plan.md` and send it with SendUserFile so the user can carry it to the Windows machine.
