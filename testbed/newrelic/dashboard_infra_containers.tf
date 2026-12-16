# Infrastructure test, dashboard 2 of 3: containers.
# Containers of the local Docker Desktop cluster "o11y-lab" (testbed/k8s), mostly the
# steady workload in namespace o11y-load: cpu-burner (burner, 250m limit, always at
# the limit), mem-holder (holder, ~150 MB), web (nginx x3), loadgen (client),
# crashloop (crasher, restarts every ~30 s plus back-off) and unready (app).
# Covers K8sContainerSample: usage, % of limit, limits and requests, restarts and
# readiness, faceted by container, pod and namespace.
locals {
  lab_cluster = "clusterName = 'o11y-lab'"
  lab_load    = "${local.lab_cluster} AND namespaceName = 'o11y-load'"
}

resource "newrelic_one_dashboard" "infra_containers" {
  name        = "${local.name_prefix}Infra - Containers"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Container CPU, memory, limits, restarts and readiness in the o11y-lab cluster."

  page {
    name = "Containers"

    widget_billboard {
      title  = "Pods in o11y-load"
      row    = 1
      column = 1
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(podName) FROM K8sContainerSample WHERE ${local.lab_load}"
      }
    }

    widget_billboard {
      title  = "Average CPU cores per container"
      row    = 1
      column = 4
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE ${local.lab_load}"
      }
    }

    widget_billboard {
      title  = "Crashloop restarts"
      row    = 1
      column = 7
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(restartCount) FROM K8sContainerSample WHERE ${local.lab_load} AND containerName = 'crasher'"
      }
    }

    widget_bar {
      title  = "CPU cores by container"
      row    = 1
      column = 10
      width  = 3
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName"
      }
    }

    widget_line {
      title  = "CPU cores by pod"
      row    = 3
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE ${local.lab_load} FACET podName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "CPU % of limit by container"
      row    = 3
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuCoresUtilization) FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "CPU cores by namespace"
      row    = 3
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE ${local.lab_cluster} FACET namespaceName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Memory working set MB by container"
      row    = 6
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryWorkingSetBytes) / 1e6 AS 'MB' FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "Memory % of limit by container"
      row    = 6
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(memoryWorkingSetUtilization) FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName TIMESERIES AUTO"
      }
    }

    widget_bar {
      title  = "Restarts by pod"
      row    = 6
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT max(restartCount) FROM K8sContainerSample WHERE ${local.lab_load} FACET podName"
      }
    }

    widget_table {
      title  = "Limits and requests by container"
      row    = 9
      column = 1
      width  = 8
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(cpuLimitCores) AS 'CPU limit', latest(cpuRequestedCores) AS 'CPU request', latest(memoryLimitBytes) / 1e6 AS 'Mem limit MB', latest(memoryRequestedBytes) / 1e6 AS 'Mem request MB' FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName"
      }
    }

    widget_table {
      title  = "Ready ratio by container"
      row    = 9
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(isReady) AS 'Ready' FROM K8sContainerSample WHERE ${local.lab_load} FACET containerName"
      }
    }
  }
}
