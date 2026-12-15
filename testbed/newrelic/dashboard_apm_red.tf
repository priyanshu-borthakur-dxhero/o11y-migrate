# APM RED (Rate, Errors, Duration) dashboard with latency percentiles and
# external ("inferred") services, modelled on the Datadog service pages.
resource "newrelic_one_dashboard" "apm_red" {
  name        = "${local.name_prefix}APM RED - Services and Dependencies"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "RED metrics, latency percentiles and external (inferred) services for the Java storefront."

  # ---------------------------------------------------------------- RED overview
  page {
    name        = "RED overview"
    description = "Rate, Errors, Duration per service"

    widget_markdown {
      title  = "About this dashboard"
      row    = 1
      column = 1
      width  = 12
      height = 2
      text   = <<-EOT
        **RED** = **R**ate (throughput), **E**rrors (error count and %), **D**uration (response time).

        Source: `Transaction` events and APM dimensional metrics.

        Pages: *RED overview*, *Latency percentiles*, *External and inferred services*.
      EOT
    }

    widget_billboard {
      title  = "Throughput (rpm)"
      row    = 3
      column = 1
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(*), 1 minute) AS 'rpm' FROM Transaction WHERE ${local.app_filter} AND transactionType = 'Web' SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title    = "Error rate (%)"
      row      = 3
      column   = 4
      width    = 3
      height   = 3
      warning  = 1
      critical = 5
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) AS 'Error %' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "Avg response time (s)"
      row    = 3
      column = 7
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) AS 'Avg (s)' FROM Transaction WHERE ${local.app_filter} AND transactionType = 'Web' SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "p95 response time vs 1 hour ago (s)"
      row    = 3
      column = 10
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) AS 'p95 (s)' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago COMPARE WITH 1 hour ago"
      }
    }

    widget_line {
      title  = "Throughput by service (rpm)"
      row    = 6
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(*), 1 minute) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Errors by service"
      row    = 6
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM TransactionError WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_area {
      title  = "Error rate by service (%)"
      row    = 9
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Avg response time by service (s)"
      row    = 9
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "RED by service"
      row    = 12
      column = 1
      width  = 8
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Requests', rate(count(*), 1 minute) AS 'rpm', percentage(count(*), WHERE error IS true) AS 'Error %', average(duration) AS 'Avg (s)', percentile(duration, 95) AS 'p95 (s)' FROM Transaction WHERE ${local.app_filter} FACET appName SINCE 1 hour ago"
      }
    }

    widget_bar {
      title  = "Requests by HTTP status"
      row    = 12
      column = 9
      width  = 4
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Transaction WHERE ${local.app_filter} FACET http.statusCode SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "Throughput by service - dimensional metric (rpm)"
      row    = 16
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(apm.service.transaction.duration), 1 minute) FROM Metric WHERE ${local.app_filter} AND transactionType = 'Web' FACET appName TIMESERIES AUTO"
      }
    }

    widget_stacked_bar {
      title  = "Requests: errors vs OK"
      row    = 16
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Transaction WHERE ${local.app_filter} FACET CASES (WHERE error IS true AS 'Error', WHERE error IS false AS 'OK') TIMESERIES AUTO"
      }
    }
  }

  # ---------------------------------------------------------------- Latency percentiles
  page {
    name        = "Latency percentiles"
    description = "p50 to p99, distribution and heatmap"

    widget_line {
      title  = "Latency percentiles - all services (s)"
      row    = 1
      column = 1
      width  = 8
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 50, 90, 95, 99) FROM Transaction WHERE ${local.app_filter} TIMESERIES AUTO"
      }
    }

    widget_billboard {
      title    = "p99 response time (s)"
      row      = 1
      column   = 9
      width    = 4
      height   = 3
      warning  = 0.5
      critical = 1
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 99) AS 'p99 (s)' FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }

    widget_line {
      title  = "p99 by service (s)"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 99) FROM Transaction WHERE ${local.app_filter} FACET appName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "p95 - now vs 1 hour ago (s)"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) FROM Transaction WHERE ${local.app_filter} TIMESERIES AUTO SINCE 1 hour ago COMPARE WITH 1 hour ago"
      }
    }

    widget_histogram {
      title  = "Response time distribution (s)"
      row    = 7
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT histogram(duration, width: 0.05, buckets: 40) FROM Transaction WHERE ${local.app_filter}"
      }
    }

    widget_heatmap {
      title  = "Response time heatmap by service (s)"
      row    = 7
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT histogram(duration, width: 0.05, buckets: 40) FROM Transaction WHERE ${local.app_filter} FACET appName"
      }
    }

    widget_table {
      title  = "Endpoint percentiles"
      row    = 10
      column = 1
      width  = 8
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Calls', percentile(duration, 50, 95, 99) FROM Transaction WHERE ${local.app_filter} FACET appName, name LIMIT 20 SINCE 1 hour ago"
      }
    }

    widget_bullet {
      title  = "p95 vs 0.5 s target"
      row    = 10
      column = 9
      width  = 4
      height = 4
      limit  = 0.5
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) FROM Transaction WHERE ${local.app_filter} SINCE 30 minutes ago"
      }
    }
  }

  # ---------------------------------------------------------------- External and inferred services
  page {
    name        = "External and inferred services"
    description = "Outbound HTTP calls (NR external services) and datastores"

    widget_markdown {
      title  = "About this page"
      row    = 1
      column = 1
      width  = 12
      height = 2
      text   = <<-EOT
        New Relic **external services** are outbound calls seen by the APM agent (dimensional metric `apm.service.external.host.duration` and client `Span` events). In Datadog these are the **inferred services** built from peer tags.

        In this test bed every outbound call goes to `localhost` (service-to-service); there is no real third-party host, and SQLite calls are not instrumented by the NR agent, so the datastore table is empty.
      EOT
    }

    widget_line {
      title  = "External call throughput by host (rpm)"
      row    = 3
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(apm.service.external.host.duration), 1 minute) FROM Metric WHERE ${local.app_filter} FACET external.host TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "External call avg duration by caller and host (s)"
      row    = 3
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(apm.service.external.host.duration) FROM Metric WHERE ${local.app_filter} FACET appName, external.host TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Outbound calls by caller and URL"
      row    = 6
      column = 1
      width  = 12
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Calls', average(duration.ms) AS 'Avg ms', percentile(duration.ms, 95) AS 'p95 ms' FROM Span WHERE entity.name IN (${local.app_list}) AND span.kind = 'client' AND category = 'http' FACET entity.name, http.url LIMIT 20 SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "Outbound call p95 by caller (ms)"
      row    = 10
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration.ms, 95) FROM Span WHERE entity.name IN (${local.app_list}) AND span.kind = 'client' FACET entity.name TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Outbound call errors by caller"
      row    = 10
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Span WHERE entity.name IN (${local.app_list}) AND span.kind = 'client' AND error.class IS NOT NULL FACET entity.name TIMESERIES AUTO"
      }
    }

    widget_area {
      title  = "Time in external calls vs total (s)"
      row    = 13
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(externalDuration) AS 'External', average(duration) AS 'Total' FROM Transaction WHERE appName IN ('api-gateway', 'order-service') TIMESERIES AUTO"
      }
    }

    widget_billboard {
      title  = "External calls per request"
      row    = 13
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(externalCallCount) FROM Transaction WHERE appName IN ('api-gateway', 'order-service') FACET appName SINCE 30 minutes ago"
      }
    }

    widget_table {
      title  = "Datastore operations"
      row    = 16
      column = 1
      width  = 12
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(apm.service.datastore.operation.duration) AS 'Calls', average(apm.service.datastore.operation.duration) AS 'Avg (s)' FROM Metric WHERE ${local.app_filter} FACET appName, datastoreType, table, operation SINCE 1 hour ago"
      }
    }
  }
}
