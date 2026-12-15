# Step 1 of the small-step RED test: Rate, Errors, Duration per service from the
# APM dimensional metrics (FROM Metric), the source the converter could not map before.
resource "newrelic_one_dashboard" "red_step1" {
  name        = "${local.name_prefix}RED step 1 - service metrics"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Rate, Errors, Duration per service from APM dimensional metrics."

  page {
    name = "RED"

    widget_line {
      title  = "Rate - requests per minute by service"
      row    = 1
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(apm.service.transaction.duration), 1 minute) FROM Metric WHERE ${local.app_filter} AND transactionType = 'Web' FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Errors - error count by service"
      row    = 1
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(apm.service.error.count) FROM Metric WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Duration - avg response time by service (s)"
      row    = 1
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(apm.service.transaction.duration) FROM Metric WHERE ${local.app_filter} AND transactionType = 'Web' FACET appName TIMESERIES AUTO"
      }
    }
  }
}
