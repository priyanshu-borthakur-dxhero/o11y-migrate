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

## Phase 3.5 gap fixes
See `PLAN.md` (Phase 3.5) and `MIGRATION-GAPS.md`. Done: F21 (dashboard tags), F22 (widget time), F3/F4 (alert buckets, ratio rollups), F1/F2 (routing filters, priority-gated handles, no-route warning), part of F5/F6/F8 (fill option, violation limit, runbook). Next: scatter and list_stream substitutions, remaining F5 fields, F6 to F11, F31 warnings pass.
