# Browser dashboard for the storefront-web app.
resource "newrelic_one_dashboard" "browser" {
  name        = "${local.name_prefix}Browser - Storefront Web"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Page views, load times, JS errors and AJAX calls for ${local.browser_app}."

  page {
    name = "Page Performance"

    widget_billboard {
      title  = "Page views"
      row    = 1
      column = 1
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM PageView WHERE appName = '${local.browser_app}' SINCE 1 hour ago COMPARE WITH 1 hour ago"
      }
    }

    widget_billboard {
      title    = "Avg page load (s)"
      row      = 1
      column   = 4
      width    = 3
      height   = 3
      critical = 4
      warning  = 2.5
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) FROM PageView WHERE appName = '${local.browser_app}' SINCE 1 hour ago"
      }
    }

    widget_billboard {
      title  = "JS errors"
      row    = 1
      column = 7
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM JavaScriptError WHERE appName = '${local.browser_app}' SINCE 1 hour ago"
      }
    }

    widget_billboard {
      title  = "Unique sessions"
      row    = 1
      column = 10
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(session) FROM PageView WHERE appName = '${local.browser_app}' SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "Page load percentiles (s)"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentile(duration, 50, 75, 95) FROM PageView WHERE appName = '${local.browser_app}' TIMESERIES AUTO"
      }
    }

    widget_stacked_bar {
      title  = "Load time breakdown (s)"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(backendDuration) AS 'Backend', average(networkDuration) AS 'Network', average(domProcessingDuration) AS 'DOM processing', average(pageRenderingDuration) AS 'Rendering' FROM PageView WHERE appName = '${local.browser_app}' TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Slowest pages"
      row    = 7
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Views', average(duration) AS 'Avg (s)' FROM PageView WHERE appName = '${local.browser_app}' FACET pageUrl ORDER BY `Avg (s)` DESC LIMIT 15 SINCE 1 hour ago"
      }
    }

    widget_pie {
      title  = "Views by browser"
      row    = 7
      column = 7
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM PageView WHERE appName = '${local.browser_app}' FACET userAgentName SINCE 1 hour ago"
      }
    }

    widget_pie {
      title  = "Views by device type"
      row    = 7
      column = 10
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM PageView WHERE appName = '${local.browser_app}' FACET deviceType SINCE 1 hour ago"
      }
    }
  }

  page {
    name = "Errors and AJAX"

    widget_line {
      title  = "JavaScript errors over time"
      row    = 1
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM JavaScriptError WHERE appName = '${local.browser_app}' TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Top JavaScript errors"
      row    = 1
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Count', uniqueCount(session) AS 'Sessions' FROM JavaScriptError WHERE appName = '${local.browser_app}' FACET errorMessage LIMIT 15 SINCE 1 hour ago"
      }
    }

    widget_line {
      title  = "AJAX response time (s)"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(duration) FROM AjaxRequest WHERE appName = '${local.browser_app}' FACET requestUrl LIMIT 5 TIMESERIES AUTO"
      }
    }

    widget_area {
      title  = "AJAX failure rate (%)"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE httpResponseCode >= 400) FROM AjaxRequest WHERE appName = '${local.browser_app}' TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Slowest AJAX endpoints"
      row    = 7
      column = 1
      width  = 12
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Calls', average(duration) AS 'Avg (s)', percentile(duration, 95) AS 'p95 (s)' FROM AjaxRequest WHERE appName = '${local.browser_app}' FACET requestUrl, httpMethod ORDER BY `p95 (s)` DESC LIMIT 15 SINCE 1 hour ago"
      }
    }
  }
}
