# Java APM dashboard, in the spirit of the New Relic quickstarts Java dashboards.
resource "newrelic_one_dashboard" "java_apm" {
  name        = "${local.name_prefix}Java APM - Storefront"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Golden signals for the Java storefront services."

  page {
    name        = "Overview"
    description = "Throughput, latency, errors and Apdex per service"

    widget_billboard {
      title  = "Avg response time (s)"
      row    = 1
      column = 1
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) AS 'Avg response' FROM Transaction WHERE ${local.app_filter} AND transactionType = 'Web' SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title    = "Error rate (%)"
      row      = 1
      column   = 4
      width    = 3
      height   = 3
      critical = 5
      warning  = 1
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) AS 'Error %' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "Throughput (rpm)"
      row    = 1
      column = 7
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(*), 1 minute) AS 'rpm' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "Apdex (T=0.5s)"
      row    = 1
      column = 10
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT apdex(duration, t: 0.5) AS 'Apdex' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }

    widget_line {
      title  = "Throughput by service"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(*), 1 minute) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "p95 response time by service"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_area {
      title  = "Error rate by service"
      row    = 7
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_bar {
      title  = "Apdex by service"
      row    = 7
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT apdex(duration, t: 0.5) FROM Transaction WHERE ${local.app_filter} FACET appName SINCE 1 hour ago"
      }
    }

    widget_table {
      title  = "Slowest transactions"
      row    = 10
      column = 1
      width  = 12
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Calls', average(duration) AS 'Avg (s)', percentile(duration, 95) AS 'p95 (s)' FROM Transaction WHERE ${local.app_filter} FACET appName, name ORDER BY `p95 (s)` DESC LIMIT 20 SINCE 1 hour ago"
      }
    }
  }

  page {
    name        = "Errors and Traces"
    description = "TransactionError details and distributed tracing spans"

    widget_stacked_bar {
      title  = "Errors by class"
      row    = 1
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM TransactionError WHERE ${local.app_filter} FACET error.class TIMESERIES AUTO"
      }
    }

    widget_pie {
      title  = "Errors by service"
      row    = 1
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM TransactionError WHERE ${local.app_filter} FACET appName SINCE 1 hour ago"
      }
    }

    widget_table {
      title  = "Top error messages"
      row    = 4
      column = 1
      width  = 12
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Count', latest(error.message) AS 'Message' FROM TransactionError WHERE ${local.app_filter} FACET appName, error.class LIMIT 20 SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "Datastore span duration (ms)"
      row    = 7
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration.ms) FROM Span WHERE entity.name IN (${local.app_list}) AND category = 'datastore' FACET entity.name TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Slowest external calls"
      row    = 7
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration.ms) AS 'Avg ms', count(*) AS 'Calls' FROM Span WHERE entity.name IN (${local.app_list}) AND span.kind = 'client' AND category = 'http' FACET entity.name, http.url LIMIT 15 SINCE 1 hour ago"
      }
    }
  }
}
