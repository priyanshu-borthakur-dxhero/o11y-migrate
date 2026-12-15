# Logs dashboard for the Java storefront services.
resource "newrelic_one_dashboard" "logs" {
  name        = "${local.name_prefix}Logs - Storefront Services"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Log volume, error logs and recent log lines for the Java storefront."

  page {
    name = "Log Overview"

    widget_billboard {
      title  = "Log lines"
      row    = 1
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Log WHERE entity.name IN (${local.app_list}) SINCE 1 hour ago COMPARE WITH 1 hour ago"
      }
    }

    widget_billboard {
      title    = "Error logs"
      row      = 1
      column   = 5
      width    = 4
      height   = 3
      critical = 100
      warning  = 25
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Log WHERE entity.name IN (${local.app_list}) AND level IN ('ERROR', 'FATAL') SINCE 1 hour ago"
      }
    }

    widget_billboard {
      title  = "Error log ratio (%)"
      row    = 1
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE level IN ('ERROR', 'FATAL')) FROM Log WHERE entity.name IN (${local.app_list}) SINCE 1 hour ago"
      }
    }

    widget_stacked_bar {
      title  = "Log volume by level"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Log WHERE entity.name IN (${local.app_list}) FACET level TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Error logs by service"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) FROM Log WHERE entity.name IN (${local.app_list}) AND level IN ('ERROR', 'FATAL') FACET entity.name TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Top error messages"
      row    = 7
      column = 1
      width  = 12
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT count(*) AS 'Count' FROM Log WHERE entity.name IN (${local.app_list}) AND level IN ('ERROR', 'FATAL') FACET entity.name, message LIMIT 20 SINCE 1 hour ago"
      }
    }

    widget_log_table {
      title  = "Recent logs"
      row    = 10
      column = 1
      width  = 12
      height = 4
      nrql_query {
        account_id = var.account_id
        query      = "SELECT * FROM Log WHERE entity.name IN (${local.app_list}) SINCE 30 minutes ago"
      }
    }
  }
}
