output "dashboard_permalinks" {
  description = "Permalinks of all [migrate-test] dashboards."
  value = {
    java_apm       = newrelic_one_dashboard.java_apm.permalink
    infrastructure = newrelic_one_dashboard.infrastructure.permalink
    browser        = newrelic_one_dashboard.browser.permalink
    logs           = newrelic_one_dashboard.logs.permalink
    edge_cases     = newrelic_one_dashboard.edge_cases.permalink
    apm_red        = newrelic_one_dashboard.apm_red.permalink
  }
}

output "alert_policy_ids" {
  description = "IDs of the [migrate-test] alert policies."
  value = {
    apm_performance = newrelic_alert_policy.apm_performance.id
    apm_errors      = newrelic_alert_policy.apm_errors.id
    infrastructure  = newrelic_alert_policy.infrastructure.id
    logs_browser    = newrelic_alert_policy.logs_browser.id
  }
}
