# Infrastructure test, dashboard 3 of 3: Kubernetes.
# The local Docker Desktop cluster "o11y-lab" (testbed/k8s): one node, 7 namespaces,
# ~27 pods. The o11y-load workload has deployments that are healthy (web, cpu-burner,
# mem-holder, loadgen), never ready (unready: 0 of 2 available) and crash-looping
# (crashloop: available ~10% of the time).
# Covers K8sNodeSample, K8sPodSample, K8sDeploymentSample, K8sDaemonsetSample and
# K8sNamespaceSample: capacity vs usage, pod and namespace counts by facet,
# desired vs available replicas.
locals {
  k8s_cluster = "clusterName = 'o11y-lab'"
}

resource "newrelic_one_dashboard" "infra_kubernetes" {
  name        = "${local.name_prefix}Infra - Kubernetes"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Node capacity and usage, pods, deployments, daemonsets and namespaces of the o11y-lab cluster."

  page {
    name = "Kubernetes"

    widget_billboard {
      title  = "Nodes"
      row    = 1
      column = 1
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(nodeName) FROM K8sNodeSample WHERE ${local.k8s_cluster}"
      }
    }

    widget_billboard {
      title  = "Running pods"
      row    = 1
      column = 3
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(runningPods) FROM K8sNodeSample WHERE ${local.k8s_cluster}"
      }
    }

    widget_billboard {
      title  = "Node CPU used (cores)"
      row    = 1
      column = 5
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) FROM K8sNodeSample WHERE ${local.k8s_cluster}"
      }
    }

    widget_billboard {
      title  = "Node CPU % of allocatable"
      row    = 1
      column = 7
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(allocatableCpuCoresUtilization) FROM K8sNodeSample WHERE ${local.k8s_cluster}"
      }
    }

    widget_billboard {
      title  = "Namespaces"
      row    = 1
      column = 9
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample WHERE ${local.k8s_cluster}"
      }
    }

    widget_billboard {
      title  = "Pods in o11y-load"
      row    = 1
      column = 11
      width  = 2
      height = 2
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(podName) FROM K8sPodSample WHERE ${local.k8s_cluster} AND namespaceName = 'o11y-load'"
      }
    }

    widget_line {
      title  = "Node CPU used vs allocatable (cores)"
      row    = 3
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(cpuUsedCores) AS 'used', average(allocatableCpuCores) AS 'allocatable' FROM K8sNodeSample WHERE ${local.k8s_cluster} TIMESERIES AUTO"
      }
    }

    widget_bar {
      title  = "Pods by namespace"
      row    = 3
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(podName) FROM K8sPodSample WHERE ${local.k8s_cluster} FACET namespaceName"
      }
    }

    widget_pie {
      title  = "Pods by phase"
      row    = 3
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT uniqueCount(podName) FROM K8sPodSample WHERE ${local.k8s_cluster} FACET status"
      }
    }

    widget_table {
      title  = "Deployments: desired vs available"
      row    = 6
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(podsDesired) AS 'Desired', latest(podsAvailable) AS 'Available', latest(podsUnavailable) AS 'Unavailable', latest(podsReady) AS 'Ready' FROM K8sDeploymentSample WHERE ${local.k8s_cluster} AND namespaceName = 'o11y-load' FACET deploymentName"
      }
    }

    widget_line {
      title  = "Available replicas by deployment"
      row    = 6
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(podsAvailable) FROM K8sDeploymentSample WHERE ${local.k8s_cluster} AND namespaceName = 'o11y-load' FACET deploymentName TIMESERIES AUTO"
      }
    }

    widget_table {
      title  = "DaemonSets: desired vs ready"
      row    = 9
      column = 1
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(podsDesired) AS 'Desired', latest(podsReady) AS 'Ready', latest(podsAvailable) AS 'Available' FROM K8sDaemonsetSample WHERE ${local.k8s_cluster} FACET daemonsetName"
      }
    }

    widget_table {
      title  = "Node capacity"
      row    = 9
      column = 7
      width  = 6
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT latest(allocatableCpuCores) AS 'CPU cores', latest(allocatableMemoryBytes) / 1e9 AS 'Memory GB', latest(allocatablePods) AS 'Pods', average(fsCapacityUtilization) AS 'Disk used %' FROM K8sNodeSample WHERE ${local.k8s_cluster} FACET nodeName"
      }
    }
  }
}
