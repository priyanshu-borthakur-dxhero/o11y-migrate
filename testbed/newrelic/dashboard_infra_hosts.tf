# Infrastructure test, dashboard 1 of 3: hosts.
# Two hosts: the Windows laptop running both host agents ("Crusader") and the Linux
# Kubernetes node of the local Docker Desktop cluster ("docker-desktop").
# Covers SystemSample, StorageSample and NetworkSample with billboard, line, bar and
# table widgets and average / max / latest / uniqueCount aggregations.
locals {
  lab_hosts       = ["Crusader", "docker-desktop"]
  lab_host_list   = join(", ", [for h in local.lab_hosts : "'${h}'"])
  lab_host_filter = "hostname IN (${local.lab_host_list})"
}

resource "newrelic_one_dashboard" "infra_hosts" {
  name        = "${local.name_prefix}Infra - Hosts"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Host CPU, memory, load, disk and network for the o11y-lab hosts."

  page {
    name = "Hosts"

    widget_billboard {
      title  = "Hosts reporting"
      row    = 1
      column = 1
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(hostname) FROM SystemSample WHERE ${local.lab_host_filter}"
      }
    }

    widget_billboard {
      title  = "Average CPU %"
      row    = 1
      column = 4
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuPercent) FROM SystemSample WHERE ${local.lab_host_filter}"
      }
    }

    widget_billboard {
      title  = "Average memory used %"
      row    = 1
      column = 7
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryUsedPercent) FROM SystemSample WHERE ${local.lab_host_filter}"
      }
    }

    widget_bar {
      title  = "Peak CPU % by host"
      row    = 1
      column = 10
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT max(cpuPercent) FROM SystemSample WHERE ${local.lab_host_filter} FACET hostname"
      }
    }

    widget_line {
      title  = "CPU % by host"
      row    = 3
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuPercent) FROM SystemSample WHERE ${local.lab_host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "CPU user and system % by host"
      row    = 3
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUserPercent) AS 'user', average(cpuSystemPercent) AS 'system' FROM SystemSample WHERE ${local.lab_host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Memory used % by host"
      row    = 3
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryUsedPercent) FROM SystemSample WHERE ${local.lab_host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Memory used GB by host"
      row    = 6
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryUsedBytes) / 1e9 AS 'used GB' FROM SystemSample WHERE ${local.lab_host_filter} FACET hostname TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Load average 1 / 5 / 15 min (Linux node)"
      row    = 6
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(loadAverageOneMinute) AS '1m', average(loadAverageFiveMinute) AS '5m', average(loadAverageFifteenMinute) AS '15m' FROM SystemSample WHERE hostname = 'docker-desktop' TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Network receive bytes/s by host and interface"
      row    = 6
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(receiveBytesPerSecond) FROM NetworkSample WHERE ${local.lab_host_filter} FACET hostname, interfaceName LIMIT 10 TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "Disk by host and mount point"
      row    = 9
      column = 1
      width  = 12
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(diskUsedPercent) AS 'Used %', latest(diskTotalBytes) / 1e9 AS 'Total GB', latest(diskFreeBytes) / 1e9 AS 'Free GB' FROM StorageSample WHERE ${local.lab_host_filter} FACET hostname, mountPoint LIMIT 20"
      }
    }
  }
}
