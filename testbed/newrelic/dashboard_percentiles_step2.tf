# Step 2 of the small-step migration test: latency percentiles from Transaction events.
resource "newrelic_one_dashboard" "percentiles_step2" {
  name        = "${local.name_prefix}Percentiles step 2 - latency"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Response time percentiles (p50 to p99) for the Java storefront services."

  page {
    name = "Percentiles"

    widget_line {
      title  = "Latency percentiles - all services (s)"
      row    = 1
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 50, 90, 95, 99) FROM Transaction WHERE ${local.app_filter} TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "p95 response time by service (s)"
      row    = 1
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "p50 / p95 / p99 by service (s)"
      row    = 1
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 50, 95, 99) FROM Transaction WHERE ${local.app_filter} FACET appName"
      }
    }
  }
}
