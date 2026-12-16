# Phase 3: The tool (`o11y-migrate`, Go, single binary)

Goal: read a New Relic account and produce the equivalent Datadog monitors and dashboards as Terraform, with a status per item and a parity check.

**Status: done** (2026-12-10). `discover`, `report`, `plan`, `generate` and `validate` all run against the live New Relic account and the live Datadog org. `compare` (screenshots) is Phase 4. The generated Terraform has **not** been applied to Datadog.

## Pipeline
`discover` (NerdGraph, read-only) -> `report` -> `plan` (translate) -> `generate` (Terraform) -> `validate` (parity) -> `compare` (Phase 4)

Exit codes: 0 ok, 1 runtime error, 2 usage error, 3 partial (some item needs manual work, or `validate` found a difference, missing data or a rejected query).

## What was verified live
- `discover` on account 8835323: 5 services, 1 host, 1 browser app, 5 dashboards (66 widgets), 12 conditions in 4 policies, 2 destinations. NerdGraph field fixes: workflow `workflowEnabled` alias, per-page dashboard copies skipped, host entity mapped, email recipient read from `link_sent_email`.
- Dashboard permalinks are captured; `generate` writes a `dashboard_urls` Terraform output for `compare`.
- Generated Terraform (11 monitors, 9 dashboards): `terraform init` + `validate` pass with the Datadog provider and the files are `terraform fmt` clean.
- `validate` live run (5 minute window, both copies fed by `generate-traffic-both.ps1`): see below.

## `generate --dashboard` and `apply`
`migrate generate --snapshot <dir> --dashboard <GUID|name|page title> [--dashboard ...] [--monitors] [--out <dir>]` writes only the selected dashboards (or pages) into a self-contained Terraform folder. Monitors are left out unless `--monitors` is given. A value that matches nothing is a usage error (exit 2) and nothing is written.

`migrate apply --dir <folder> [--yes] [--destroy] [--terraform <path>] [--datadog-site datadoghq.com]` runs Terraform in that folder: `init`, then `plan -out=tfplan` (`-destroy` with `--destroy`). **Without `--yes` it stops after the plan and creates nothing.** With `--yes` it runs `apply tfplan`, then reads `terraform output -json`, prints each dashboard's title, id and URL and writes `published.json` (`[{title, id, url, key, nrKey}]`) into the folder. `--destroy --yes` destroys what the folder manages. It needs `DD_API_KEY` and `DD_APP_KEY` in the environment (the provider reads them; they are never written to disk or printed, and are masked in the output). The full Terraform output goes to `<folder>/apply.log`. `--datadog-site` (or `DD_SITE`) sets the `datadog_api_url` variable and the web URLs. Exit codes: 0 ok, 1 Terraform or runtime failure (including missing keys), 2 usage.

## `validate`
`migrate validate --snapshot <dir> [--window 5m] [--tolerance-count 0.25] [--tolerance 0.5]`
Needs `NEW_RELIC_USER_KEY`, `DD_API_KEY`, `DD_APP_KEY` (and `DD_SITE` if not datadoghq.com). Writes `validate.json` and `validate.html` into the snapshot.

For each auto/auto_warn alert and widget it runs the NRQL on New Relic (rewritten to the same window) and the converted query on Datadog (`/api/v1/query`, `/api/v2/query/scalar`), and compares within a tolerance. Monitors also go through `/api/v1/monitor/validate`. Verdicts: match, close (within 1.5x tolerance), different, no_data, error, valid (ran, nothing to compare, for example logs, anomaly, faceted), skipped (not migrated automatically). A 401 stops the run; a 403 fails only that item.

## Live result (test bed, 5 minute window)
match 10, close 2, different 4, no_data 8, error 13, valid 25, skipped 16 (first run). After the scope fix and the gap fixes: match 20, different 2, no_data 9, error 0, valid 31, skipped 16 (30 minute window, little fresh traffic).
The tool itself is not the cause of any remaining failure. They are findings about the test bed or the account:
| Finding | Items | What it means |
|---|---|---|
| Datadog app key could not read RUM/log data (HTTP 403 "Access denied to requested log data") | 13 browser widgets | **Fixed 2026-12-10**: added `rum_apps_read` and `logs_read_index_data` to the scopes of `o11y-migrate-appkey` (owner: service account `o11y-migrate-test`) in the Datadog UI. The widgets now run. |
| The test bed's NR variable `host_name = "CRUSADER"` does not match the real host name `Crusader` (NR reports `Crusader`); Datadog host tag values keep the reported case and filters on them are case-sensitive, so `host:*CRUSADER*` matches nothing | 8 host alerts/widgets show no data | Test-bed naming bug, not a translator bug: set `host_name` to `Crusader` (confirmed live: `host:Crusader` works, `host:crusader` returns nothing). The translator keeps host values as written. Datadog lowercases other tag values at ingest, so the translator now lowercases non-host tag values in metric filters (`device:C:` becomes `device:c:`). |
| New Relic counts HTTP 404 as an error, Datadog's Java agent does not (default error statuses 500-599), so `trace.servlet.request.errors` is empty | 4 error-rate items (NR about 1%, DD 0) | Real behaviour gap. Fix on the Datadog side with `DD_TRACE_HTTP_SERVER_ERROR_STATUSES=400-599`, or accept it. |
| Counts differ about 30 to 40% (the two copies are separate instances with different sampling) | inventory-service count, log lines | Expected; shown as close. |
p95 latency, Apdex and the pricing-service error rate match within 5%.

## Done
All pieces in the pipeline, with unit tests (`go test ./...` green, `go vet` clean, `gofmt` clean): masked `Secret`, atomic writes, strict config, NerdGraph client with read-only guard and `NRQL` runner, Datadog client (retries, Retry-After, backoff, request budget, no redirects, keys never in errors), NRQL parser, mapping catalog, alert and dashboard translation, `plan`/`generate`/`report`/`validate`, golden pairs (12 alert + 14 dashboard).

## Not done (Phase 4 or later)
- `compare` and `internal/compare` (screenshots, side-by-side page), `testbed/ui-review/verdicts.yaml`, scoreboard additions.
- Applying the generated Terraform to Datadog (needs your OK; it writes to the Datadog org).
- Still unverified: DDSQL function names for spans and RUM, APM operation name for services other than `servlet.request`, the quickstart parse-rate test (corpus not downloaded).
