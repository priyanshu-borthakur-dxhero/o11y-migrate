# Phase 2: New Relic setup as code (`testbed/newrelic/`)

Goal: a reproducible "customer" in New Relic account **8835323** (US), built with `terraform apply` and removed with `terraform destroy`. This is the "before" side that Phase 3 migrates and Phase 4 compares.

**Status: APPLIED (2026-12-10).** 29 resources exist in account 8835323: 5 dashboards, 4 policies, 12 conditions, 2 destinations, 2 channels, 4 workflows. Still to do: the UI check below.

Apply note: the first apply created 21 and failed on the 2 destinations, because New Relic rejects `.invalid` domains. Placeholders are now `qa@example.com` and `https://example.com/hook`; the second apply added the remaining 8. A fired alert will POST to example.com and get an error; that is expected.

## What the Terraform builds
| Area | Contents | Files |
|---|---|---|
| Dashboards | 5 dashboards, 66 widgets: Java APM, infrastructure, browser, logs, and one hand-written edge-case dashboard (FACET, TIMESERIES, percentile, percentage, rate, filter, COMPARE WITH, uniqueCount, funnel, histogram, billboard thresholds, markdown, several pages, variables, subquery) | `dashboard_*.tf` |
| Alerts | 4 policies, 12 NRQL conditions (static, baseline, loss of signal, error rate and p95 per service, host CPU and disk, log errors, Apdex) | `alerts.tf` |
| Notifications | 2 destinations (email, dummy webhook), 2 channels, 4 workflows | `notifications.tf` |
| Config | account, region, host name, alert email | `variables.tf`, `locals.tf`, `example.tfvars` |

All resources are named `[migrate-test] ...` so they are easy to spot and destroy.

## UI check results (2026-12-10, via NerdGraph, read-only; `scripts/check-nr-dashboards.ps1`)
- **Conditions:** all 12 present and enabled under their policies (APM Errors 4, APM Performance 3, Infrastructure 3, Logs and Browser 2).
- **Dashboards:** 5 dashboards exist; 102 widget queries return data. Empty over the last 30 minutes, all explainable:
  - Browser: JS-error widgets (no JavaScript errors happened) and AJAX widgets (only 3 AJAX events in the last hour; the failure-rate widget is a true 0%).
  - Logs: error-log widgets (the app only logs INFO and WARN, no ERROR).
  - Java APM: datastore span duration (the app has no database spans).
  - edge-cases: JSON widget (`TransactionError` for pricing-service has none) and the JOIN widget.
- **2 edge-case widgets "error" only in the checker**: they use dashboard template variables, which NerdGraph cannot substitute. They work in the UI.
- Java APM page seen in the UI: error rate 0.83%, throughput 2.61k rpm, Apdex 1.
- **Not verified:** test notifications. The email goes to example.com (no mailbox) and the webhook to example.com (returns an error), so nothing is expected to arrive.
- Note: about 1.04 million log lines in the last hour, which suggests log duplication (infra agent file forwarding plus APM log forwarding). Fine for a test, but check before leaving it running.

## Done (verified)
- [x] `terraform fmt` and `terraform validate` pass (provider `newrelic/newrelic` 3.102.4).
- [x] Service names match the real topology (`pricing-service`, not `payment-service`); host is `CRUSADER`.
- [x] The 12 conditions and 5 dashboards are the inputs the offline Go tool already translates (9 auto, 2 auto_warn, 1 manual for conditions).
- [x] New Relic User key saved and tested with NerdGraph, so `terraform apply` can authenticate.

## Not done (needs a go-ahead, because it writes to your New Relic account)
1. `terraform plan` (read-only): shows exactly what will be created.
2. `terraform apply`: creates the resources. Reversible with `terraform destroy`.
3. Check in the New Relic UI (the plan's checkpoint):
   - every dashboard renders with data on every page;
   - every condition shows under its policy;
   - a test notification from each destination arrives (the email goes to a placeholder `qa@example.invalid`, so set `alert_email` first if you want to receive it).

## Known risks
- Some dashboard widgets may be empty until the storefront has produced enough traffic (the dual traffic run covers this).
- Infrastructure widgets and host conditions depend on the infra agent, which is now running.
- The webhook destination is a dummy URL, so its test notification will fail by design.
- Never applied before: expect to fix a few provider-schema errors on the first `apply`.
