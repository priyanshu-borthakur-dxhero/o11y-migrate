# Hand-written edge-case dashboard. It deliberately exercises every NRQL feature
# and widget type the migration tool has to translate. Literal app names are used
# on purpose (no locals) so the queries read exactly as a customer would write them.
resource "newrelic_one_dashboard" "edge_cases" {
  name        = "${local.name_prefix}edge-cases"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "NRQL and widget edge cases for migration testing."

  # ---------------------------------------------------------------------------
  # Page 1: aggregation functions, FACET, TIMESERIES, COMPARE WITH
  # ---------------------------------------------------------------------------
  page {
    name        = "Aggregations and Facets"
    description = "FACET, TIMESERIES, percentile, percentage, rate, filter, COMPARE WITH, uniqueCount"

    widget_markdown {
      title  = "About this dashboard"
      row    = 1
      column = 1
      width  = 12
      height = 2
      text   = <<-MD
        # Migration edge cases
        This dashboard exists **only** to exercise NRQL translation.

        * Page 1: aggregations, `FACET`, `TIMESERIES`, `COMPARE WITH`
        * Page 2: funnel, histogram, billboard thresholds
        * Page 3: template variables, subquery, `JOIN`

        See [New Relic NRQL docs](https://docs.newrelic.com/docs/nrql/get-started/introduction-nrql-new-relics-query-language/).
      MD
    }

    widget_line {
      title  = "Throughput by service (FACET + TIMESERIES)"
      row    = 3
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Transaction WHERE appName IN ('api-gateway', 'order-service', 'inventory-service', 'pricing-service', 'notification-service') FACET appName TIMESERIES 5 minutes SINCE 3 hours ago"
      }
    }

    widget_line {
      title  = "Latency percentiles (api-gateway)"
      row    = 3
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 50, 90, 95, 99) FROM Transaction WHERE appName = 'api-gateway' TIMESERIES AUTO SINCE 3 hours ago"
      }
    }

    widget_bar {
      title  = "Error percentage by service"
      row    = 6
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) AS 'Error %' FROM Transaction WHERE appName IN ('api-gateway', 'order-service', 'pricing-service') FACET appName SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "Request rate per minute"
      row    = 6
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(*), 1 minute) AS 'rpm' FROM Transaction WHERE appName = 'order-service' FACET name LIMIT 5 TIMESERIES AUTO SINCE 3 hours ago"
      }
    }

    widget_area {
      title  = "Slow vs failed vs all (filter)"
      row    = 9
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT filter(count(*), WHERE duration > 1) AS 'Slow (>1s)', filter(count(*), WHERE error IS true) AS 'Errors', count(*) AS 'All' FROM Transaction WHERE appName = 'order-service' TIMESERIES AUTO SINCE 3 hours ago"
      }
    }

    widget_line {
      title  = "Traffic vs last week (COMPARE WITH)"
      row    = 9
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' TIMESERIES 10 minutes SINCE 6 hours ago COMPARE WITH 1 week ago"
      }
    }

    widget_billboard {
      title  = "Distinct transaction names"
      row    = 12
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(name) AS 'Unique transactions' FROM Transaction WHERE appName = 'api-gateway' SINCE 1 day ago COMPARE WITH 1 day ago"
      }
    }

    widget_table {
      title  = "Distinct sessions per page"
      row    = 12
      column = 5
      width  = 8
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(session) AS 'Sessions', count(*) AS 'Views' FROM PageView WHERE appName = 'storefront-web' FACET pageUrl LIMIT 20 SINCE 1 day ago"
      }
    }
  }

  # ---------------------------------------------------------------------------
  # Page 2: funnel, histogram, billboard thresholds, pie, heatmap
  # ---------------------------------------------------------------------------
  page {
    name        = "Funnel and Distributions"
    description = "funnel(), histogram(), billboard thresholds"

    widget_funnel {
      title  = "Checkout funnel"
      row    = 1
      column = 1
      width  = 6
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT funnel(session, WHERE pageUrl LIKE '%/products%' AS 'Browse', WHERE pageUrl LIKE '%/cart%' AS 'Cart', WHERE pageUrl LIKE '%/checkout%' AS 'Checkout', WHERE pageUrl LIKE '%/confirmation%' AS 'Confirmed') FROM PageView WHERE appName = 'storefront-web' SINCE 1 day ago"
      }
    }

    widget_histogram {
      title  = "order-service latency distribution"
      row    = 1
      column = 7
      width  = 6
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT histogram(duration, 10, 20) FROM Transaction WHERE appName = 'order-service' SINCE 1 hour ago"
      }
    }

    widget_billboard {
      title    = "pricing-service p95 (s)"
      row      = 5
      column   = 1
      width    = 4
      height   = 3
      critical = 2
      warning  = 1
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'pricing-service' SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title    = "api-gateway error rate (%)"
      row      = 5
      column   = 5
      width    = 4
      height   = 3
      critical = 5
      warning  = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = 'api-gateway' SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title    = "inventory-service Apdex (lower is worse)"
      row      = 5
      column   = 9
      width    = 4
      height   = 3
      critical = 0.7
      warning  = 0.85
      nrql_query {
        account_id = var.account_id
        query      = "SELECT apdex(duration, t: 0.5) FROM Transaction WHERE appName = 'inventory-service' SINCE 30 minutes ago"
      }
    }

    widget_pie {
      title  = "Transactions by service"
      row    = 8
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Transaction WHERE appName IN ('api-gateway', 'order-service', 'inventory-service', 'pricing-service', 'notification-service') FACET appName SINCE 1 hour ago"
      }
    }

    widget_heatmap {
      title  = "Duration by host (heatmap)"
      row    = 8
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT histogram(duration, 5, 10) FROM Transaction WHERE appName = 'order-service' FACET host SINCE 1 hour ago"
      }
    }

    widget_json {
      title  = "Latest error attributes (JSON)"
      row    = 8
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT * FROM TransactionError WHERE appName = 'pricing-service' LIMIT 1 SINCE 1 day ago"
      }
    }
  }

  # ---------------------------------------------------------------------------
  # Page 3: template variables, subquery, JOIN
  # ---------------------------------------------------------------------------
  page {
    name        = "Variables, Subqueries and JOIN"
    description = "Template variables (NRQL + enum), FROM (SELECT ...), JOIN"

    widget_line {
      title  = "Response time for selected app(s)"
      row    = 1
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) FROM Transaction WHERE appName IN ({{app}}) AND transactionType = {{txn_type}} FACET appName TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Top transactions for selected app(s)"
      row    = 1
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Calls', percentile(duration, 95) AS 'p95' FROM Transaction WHERE appName IN ({{app}}) AND transactionType = {{txn_type}} FACET name LIMIT 10 SINCE 1 hour ago"
      }
    }

    widget_billboard {
      title  = "Avg calls per transaction name (subquery)"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(calls) AS 'Avg calls per name', max(calls) AS 'Max calls' FROM (SELECT count(*) AS calls FROM Transaction WHERE appName = 'api-gateway' FACET name LIMIT MAX) SINCE 1 hour ago"
      }
    }

    widget_table {
      title  = "Transactions joined with error logs (JOIN)"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "FROM Transaction JOIN (FROM Log SELECT count(*) AS errorLogs WHERE level = 'ERROR' FACET entity.guid LIMIT MAX) ON entityGuid = entity.guid SELECT average(duration) AS 'Avg duration', sum(errorLogs) AS 'Error logs' WHERE appName IN ('api-gateway', 'order-service') FACET appName SINCE 1 hour ago"
      }
    }
  }

  # NRQL-backed variable: values come from a query, multi-select.
  variable {
    name                 = "app"
    title                = "Application"
    type                 = "nrql"
    default_values       = ["api-gateway"]
    is_multi_selection   = true
    replacement_strategy = "string"
    nrql_query {
      account_ids = [var.account_id]
      query       = "FROM Transaction SELECT uniques(appName) WHERE appName IN ('api-gateway', 'order-service', 'inventory-service', 'pricing-service', 'notification-service') SINCE 1 day ago LIMIT MAX"
    }
  }

  # Enum variable: static list of choices, single select.
  variable {
    name                 = "txn_type"
    title                = "Transaction type"
    type                 = "enum"
    default_values       = ["Web"]
    is_multi_selection   = false
    replacement_strategy = "string"
    item {
      title = "Web"
      value = "Web"
    }
    item {
      title = "Other (background)"
      value = "Other"
    }
  }
}
