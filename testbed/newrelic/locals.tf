locals {
  name_prefix = "[migrate-test] "

  # Exact APM app names of the Java storefront (used in NRQL appName).
  apm_services = [
    "api-gateway",
    "order-service",
    "inventory-service",
    "pricing-service",
    "notification-service",
  ]

  browser_app = "storefront-web"

  # NRQL fragments reused across dashboards and conditions.
  app_list    = join(", ", [for s in local.apm_services : "'${s}'"])
  app_filter  = "appName IN (${local.app_list})"
  host_filter = "hostname LIKE '%${var.host_name}%'"
}
