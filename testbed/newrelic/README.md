# testbed/newrelic - reproducible fake New Relic "customer"

Terraform (`newrelic/newrelic` provider, `~> 3.100`) that builds a Java storefront
setup in a **test** New Relic account: 5 dashboards, 4 alert policies, 12 NRQL
conditions, email + dummy webhook notifications and workflows. Every resource name
starts with `[migrate-test] `, so it is easy to spot and delete.

APM apps referenced in NRQL: `api-gateway`, `order-service`, `inventory-service`,
`pricing-service`, `notification-service`. Browser app: `storefront-web`.

## What gets created

| Kind | Count | Notes |
|---|---|---|
| Dashboards | 5 | Java APM, Infrastructure, Browser, Logs, `edge-cases` (3 pages) |
| Test dashboards | per step | RED step 1, percentiles step 2, inferred services step 3, `Infra - Hosts`, `Infra - Containers` and `Infra - Kubernetes` (`dashboard_infra_hosts.tf`, `dashboard_infra_containers.tf`, `dashboard_infra_kubernetes.tf`: the `testbed/k8s` lab; apply each with `-target=newrelic_one_dashboard.<name>`) |
| Alert policies | 4 | APM Performance, APM Errors and Availability, Infrastructure, Logs and Browser |
| NRQL conditions | 12 | static, baseline, loss of signal, error rate x3, p95, Apdex, CPU, disk, log errors |
| Destinations / channels | 2 / 2 | EMAIL to `alert_email`, WEBHOOK to `https://example.com/hook` |
| Workflows | 4 | one per policy, routes to both channels |

## Prerequisites

- Terraform >= 1.5 (tested with 1.8.4)
- A New Relic **test** account and a **User API key** (`NRAK-...`) for it

## Variables

| Name | Default | Notes |
|---|---|---|
| `account_id` | none (required) | number |
| `region` | `US` | `US` or `EU` |
| `alert_email` | `qa@example.com` | placeholder on the reserved example.com domain (no real mailbox) |
| `host_name` | `localhost` | matched as `hostname LIKE '%<value>%'` |

The API key is **not** a variable. The provider reads it from the `NEW_RELIC_API_KEY`
environment variable. Never put it in a `.tf` or `.tfvars` file.

## Usage (PowerShell)

```powershell
cd testbed\newrelic

# 1. Provide the key for this session only (prompt, so it is not in history)
$env:NEW_RELIC_API_KEY = Read-Host "NR User API key"

# 2. Create your tfvars (git-ignored) from the example and edit account_id
Copy-Item example.tfvars terraform.tfvars
notepad terraform.tfvars

# 3. Init, then review the plan
terraform init
terraform plan -out tfplan

# 4. Apply
terraform apply tfplan

# 5. Links to the dashboards
terraform output dashboard_permalinks

# 6. Tear everything down when finished
terraform destroy

# 7. Clear the key from the session
Remove-Item Env:NEW_RELIC_API_KEY
```

Offline checks (no API calls, no key needed to format):

```powershell
terraform fmt -check
terraform init -backend=false
terraform validate
```

Note: `terraform validate` evaluates the provider block, and the provider schema marks
`api_key` as required, so validate only succeeds when `NEW_RELIC_API_KEY` is set to any
non-empty value (a real key is not needed for validate, only for plan/apply/destroy).

## Notes

- State is local (`terraform.tfstate`, git-ignored). Keep it until `destroy` is done,
  or the resources must be removed by hand in the UI (search for `[migrate-test]`).
- `.terraform.lock.hcl` is tracked on purpose, to pin the provider build.
- Dashboards and conditions produce no data on their own; NRQL targets the app names above,
  so point the Java storefront agents at the same account to see live widgets.
- EU accounts: set `region = "EU"` and use an EU key.
