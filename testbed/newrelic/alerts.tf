# 4 alert policies, 12 NRQL alert conditions.
#
#   apm_performance : p95 latency (static + baseline), Apdex          -> 3 conditions
#   apm_errors      : error rate per service (x3), loss of signal     -> 4 conditions
#   infrastructure  : host CPU, host disk, host loss of signal        -> 3 conditions
#   logs_browser    : log error count, browser JS error anomaly       -> 2 conditions

locals {
  # Services that get a dedicated error-rate condition.
  error_rate_services = {
    "api-gateway"     = { critical = 5, warning = 2 }
    "order-service"   = { critical = 5, warning = 2 }
    "pricing-service" = { critical = 2, warning = 1 }
  }
}

resource "newrelic_alert_policy" "apm_performance" {
  name                = "${local.name_prefix}APM Performance"
  account_id          = var.account_id
  incident_preference = "PER_CONDITION"
}

resource "newrelic_alert_policy" "apm_errors" {
  name                = "${local.name_prefix}APM Errors and Availability"
  account_id          = var.account_id
  incident_preference = "PER_CONDITION_AND_TARGET"
}

resource "newrelic_alert_policy" "infrastructure" {
  name                = "${local.name_prefix}Infrastructure"
  account_id          = var.account_id
  incident_preference = "PER_POLICY"
}

resource "newrelic_alert_policy" "logs_browser" {
  name                = "${local.name_prefix}Logs and Browser"
  account_id          = var.account_id
  incident_preference = "PER_CONDITION"
}

# -----------------------------------------------------------------------------
# apm_performance
# -----------------------------------------------------------------------------

# Static threshold, p95 latency, critical + warning.
resource "newrelic_nrql_alert_condition" "api_gateway_p95_latency" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.apm_performance.id
  name                         = "${local.name_prefix}api-gateway p95 latency"
  description                  = "p95 response time of api-gateway is high."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 60
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  slide_by                     = 30
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'api-gateway'"
  }

  critical {
    operator              = "above"
    threshold             = 2
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "above"
    threshold             = 1
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

# Baseline (anomaly) condition on order-service p95 latency.
resource "newrelic_nrql_alert_condition" "order_service_latency_anomaly" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.apm_performance.id
  name                         = "${local.name_prefix}order-service p95 latency anomaly"
  description                  = "order-service p95 latency deviates above its learned baseline."
  type                         = "baseline"
  baseline_direction           = "upper_only"
  enabled                      = true
  aggregation_window           = 300
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'order-service'"
  }

  critical {
    operator              = "above"
    threshold             = 3
    threshold_duration    = 600
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "above"
    threshold             = 2
    threshold_duration    = 600
    threshold_occurrences = "ALL"
  }
}

# Apdex below target (static, "below" operator).
resource "newrelic_nrql_alert_condition" "order_service_apdex" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.apm_performance.id
  name                         = "${local.name_prefix}order-service Apdex low"
  description                  = "Apdex (T=0.5s) of order-service dropped."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 60
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT apdex(duration, t: 0.5) FROM Transaction WHERE appName = 'order-service'"
  }

  critical {
    operator              = "below"
    threshold             = 0.7
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "below"
    threshold             = 0.85
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

# -----------------------------------------------------------------------------
# apm_errors
# -----------------------------------------------------------------------------

# Error rate per service (one condition per entry in local.error_rate_services).
resource "newrelic_nrql_alert_condition" "error_rate" {
  for_each = local.error_rate_services

  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.apm_errors.id
  name                         = "${local.name_prefix}${each.key} error rate"
  description                  = "Percentage of failed transactions in ${each.key}."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 60
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = '${each.key}'"
  }

  critical {
    operator              = "above"
    threshold             = each.value.critical
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "above"
    threshold             = each.value.warning
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

# Loss of signal: inventory-service stops reporting transactions.
resource "newrelic_nrql_alert_condition" "inventory_service_loss_of_signal" {
  account_id                     = var.account_id
  policy_id                      = newrelic_alert_policy.apm_errors.id
  name                           = "${local.name_prefix}inventory-service stopped reporting"
  description                    = "No transactions received from inventory-service."
  type                           = "static"
  enabled                        = true
  aggregation_window             = 60
  aggregation_method             = "EVENT_FLOW"
  aggregation_delay              = 120
  expiration_duration            = 300
  open_violation_on_expiration   = true
  close_violations_on_expiration = false
  violation_time_limit_seconds   = 86400

  nrql {
    query = "SELECT count(*) FROM Transaction WHERE appName = 'inventory-service'"
  }

  critical {
    operator              = "below"
    threshold             = 1
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

# -----------------------------------------------------------------------------
# infrastructure
# -----------------------------------------------------------------------------

resource "newrelic_nrql_alert_condition" "host_cpu" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.infrastructure.id
  name                         = "${local.name_prefix}host CPU high"
  description                  = "CPU utilisation on ${var.host_name} hosts."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 60
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT average(cpuPercent) FROM SystemSample WHERE ${local.host_filter} FACET hostname"
  }

  critical {
    operator              = "above"
    threshold             = 90
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "above"
    threshold             = 80
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

resource "newrelic_nrql_alert_condition" "host_disk" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.infrastructure.id
  name                         = "${local.name_prefix}host disk usage high"
  description                  = "Disk usage per mount point on ${var.host_name} hosts."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 300
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT max(diskUsedPercent) FROM StorageSample WHERE ${local.host_filter} FACET hostname, mountPoint"
  }

  critical {
    operator              = "above"
    threshold             = 95
    threshold_duration    = 600
    threshold_occurrences = "ALL"
  }

  warning {
    operator              = "above"
    threshold             = 85
    threshold_duration    = 600
    threshold_occurrences = "ALL"
  }
}

# Loss of signal on the host agent.
resource "newrelic_nrql_alert_condition" "host_loss_of_signal" {
  account_id                     = var.account_id
  policy_id                      = newrelic_alert_policy.infrastructure.id
  name                           = "${local.name_prefix}host stopped reporting"
  description                    = "No SystemSample data from ${var.host_name} hosts."
  type                           = "static"
  enabled                        = true
  aggregation_window             = 60
  aggregation_method             = "EVENT_FLOW"
  aggregation_delay              = 120
  expiration_duration            = 600
  open_violation_on_expiration   = true
  close_violations_on_expiration = false
  violation_time_limit_seconds   = 86400

  nrql {
    query = "SELECT count(*) FROM SystemSample WHERE ${local.host_filter}"
  }

  critical {
    operator              = "below"
    threshold             = 1
    threshold_duration    = 300
    threshold_occurrences = "ALL"
  }
}

# -----------------------------------------------------------------------------
# logs_browser
# -----------------------------------------------------------------------------

resource "newrelic_nrql_alert_condition" "log_error_count" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.logs_browser.id
  name                         = "${local.name_prefix}error log count"
  description                  = "ERROR/FATAL log lines across the storefront services."
  type                         = "static"
  enabled                      = true
  aggregation_window           = 300
  aggregation_method           = "EVENT_TIMER"
  aggregation_timer            = 60
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT count(*) FROM Log WHERE entity.name IN (${local.app_list}) AND level IN ('ERROR', 'FATAL')"
  }

  critical {
    operator              = "above"
    threshold             = 100
    threshold_duration    = 300
    threshold_occurrences = "AT_LEAST_ONCE"
  }

  warning {
    operator              = "above"
    threshold             = 25
    threshold_duration    = 300
    threshold_occurrences = "AT_LEAST_ONCE"
  }
}

# Baseline condition on browser JavaScript errors (critical term only).
resource "newrelic_nrql_alert_condition" "browser_js_error_anomaly" {
  account_id                   = var.account_id
  policy_id                    = newrelic_alert_policy.logs_browser.id
  name                         = "${local.name_prefix}storefront-web JS error anomaly"
  description                  = "JavaScript error volume in ${local.browser_app} deviates from baseline."
  type                         = "baseline"
  baseline_direction           = "upper_only"
  enabled                      = true
  aggregation_window           = 300
  aggregation_method           = "EVENT_FLOW"
  aggregation_delay            = 120
  violation_time_limit_seconds = 86400

  nrql {
    query = "SELECT count(*) FROM JavaScriptError WHERE appName = '${local.browser_app}'"
  }

  critical {
    operator              = "above"
    threshold             = 4
    threshold_duration    = 600
    threshold_occurrences = "ALL"
  }
}
