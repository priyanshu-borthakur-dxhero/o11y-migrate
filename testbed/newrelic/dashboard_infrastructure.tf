# Host / infrastructure dashboard, scoped by var.host_name.
resource "newrelic_one_dashboard" "infrastructure" {
  name        = "${local.name_prefix}Infrastructure - Storefront Hosts"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "CPU, memory, load and disk for the hosts running the storefront."

  page {
    name = "Hosts"

    widget_billboard {
      title    = "Avg CPU %"
      row      = 1
      column   = 1
      width    = 3
      height   = 3
      critical = 90
      warning  = 75
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuPercent) FROM SystemSample WHERE ${local.host_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title    = "Avg memory used %"
      row      = 1
      column   = 4
      width    = 3
      height   = 3
      critical = 90
      warning  = 80
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryUsedPercent) FROM SystemSample WHERE ${local.host_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "Load average (1m)"
      row    = 1
      column = 7
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(loadAverageOneMinute) FROM SystemSample WHERE ${local.host_filter} SINCE 30 minutes ago"
      }
    }

    widget_billboard {
      title  = "Hosts reporting"
      row    = 1
      column = 10
      width  = 3
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(hostname) FROM SystemSample WHERE ${local.host_filter} SINCE 30 minutes ago"
      }
    }

    widget_line {
      title  = "CPU % by host"
      row    = 4
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuPercent) FROM SystemSample WHERE ${local.host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Memory used % by host"
      row    = 4
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryUsedPercent) FROM SystemSample WHERE ${local.host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_area {
      title  = "Network throughput (bytes/s)"
      row    = 7
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(receiveBytesPerSecond) AS 'rx', average(transmitBytesPerSecond) AS 'tx' FROM NetworkSample WHERE ${local.host_filter} TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Root disk used % by host"
      row    = 7
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(diskUsedPercent) AS 'root disk used %' FROM SystemSample WHERE ${local.host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_bar {
      title  = "Disk used % by mount point"
      row    = 10
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(diskUsedPercent) FROM StorageSample WHERE ${local.host_filter} FACET hostname, mountPoint LIMIT 20 SINCE 30 minutes ago"
      }
    }

    widget_table {
      title  = "Disk free space"
      row    = 10
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(diskFreeBytes) / 1e9 AS 'Free GB', latest(diskUsedPercent) AS 'Used %' FROM StorageSample WHERE ${local.host_filter} FACET hostname, mountPoint LIMIT 20 SINCE 30 minutes ago"
      }
    }
  }
}
