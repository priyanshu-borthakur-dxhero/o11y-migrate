package mapping

import (
	"strings"
	"testing"
)

func TestK8sContainerSampleCatalog(t *testing.T) {
	c := MustDefault()
	ev, ok := c.Event("K8sContainerSample")
	if !ok || ev.Kind != KindInfra {
		t.Fatalf("K8sContainerSample = %+v", ev)
	}
	// every container reports container.cpu.usage, so uniqueCount(podName) counts its pod_name series;
	// there is no heartbeat, so count(*) of containers has no metric form
	if ev.UniqueMetric != "container.cpu.usage" || ev.HeartbeatMetric != "" {
		t.Errorf("unique_metric %q heartbeat_metric %q", ev.UniqueMetric, ev.HeartbeatMetric)
	}

	tags := map[string]string{
		"containerName": "kube_container_name", "podName": "pod_name", "namespaceName": "kube_namespace",
		"namespace": "kube_namespace", "deploymentName": "kube_deployment", "clusterName": "kube_cluster_name",
		"nodeName": "kube_node", "hostname": "host", "fullHostname": "host",
		"replicasetName": "kube_replica_set", "daemonsetName": "kube_daemon_set", "containerImage": "image_name",
	}
	for name, tag := range tags {
		if a, ok := ev.Attribute(name); !ok || a.Tag != tag || a.IsMeasure() {
			t.Errorf("%s = %+v, want tag %s", name, a, tag)
		}
	}
	if a, _ := ev.Attribute("containerImage"); !strings.Contains(a.Warn, "image_tag") {
		t.Errorf("containerImage must warn that the image tag is not in image_name: %q", a.Warn)
	}

	metrics := map[string]string{
		"cpuUsedCores": "container.cpu.usage", "memoryWorkingSetBytes": "container.memory.working_set",
		"cpuLimitCores": "kubernetes.cpu.limits", "cpuRequestedCores": "kubernetes.cpu.requests",
		"memoryLimitBytes": "kubernetes.memory.limits", "memoryRequestedBytes": "kubernetes.memory.requests",
		"restartCount": "kubernetes_state.container.restarts", "isReady": "kubernetes_state.container.ready",
	}
	for name, metric := range metrics {
		if a, ok := ev.Attribute(name); !ok || a.Metric != metric {
			t.Errorf("%s = %+v, want metric %s", name, a, metric)
		}
	}
	// nanocores -> cores: NR value * 1e9 = Datadog value, the convention of the RUM durations
	cpu, _ := ev.Attribute("cpuUsedCores")
	if !cpu.Scaled() || cpu.ToDD(0.25) != 2.5e8 {
		t.Errorf("cpuUsedCores ToDD(0.25) = %v, want 2.5e8 (nanocores)", cpu.ToDD(0.25))
	}
	// requests and limits are already in cores / bytes in Datadog
	for _, name := range []string{"cpuLimitCores", "cpuRequestedCores", "memoryLimitBytes", "memoryRequestedBytes", "memoryWorkingSetBytes"} {
		if a, _ := ev.Attribute(name); a.Scaled() {
			t.Errorf("%s must not be scaled: %+v", name, a)
		}
	}

	// the percent-of-limit attributes are a ratio of two metrics in one unit
	ratios := map[string][2]string{
		"cpuCoresUtilization":         {"container.cpu.usage", "container.cpu.limit"},
		"memoryWorkingSetUtilization": {"container.memory.working_set", "container.memory.limit"},
	}
	for name, ms := range ratios {
		a, _ := ev.Attribute(name)
		ops := a.Operands()
		if len(ops) != 2 || ops[0].Metric != ms[0] || ops[1].Metric != ms[1] || a.Scaled() ||
			a.Expr != "{"+ops[0].Name+"} / {"+ops[1].Name+"} * 100" {
			t.Errorf("%s = %+v (operands %v), want %s / %s * 100", name, a, ops, ms[0], ms[1])
		}
	}

	// left unmapped on purpose: queries on them are reported manual
	for _, name := range []string{"status", "reason", "restartCountDelta", "fsUsedBytes", "fsCapacityBytes", "lastTerminatedReason", "lastTerminatedExitCode"} {
		if a, ok := ev.Attribute(name); ok {
			t.Errorf("%s must stay unmapped, got %+v", name, a)
		}
	}
}

// unique_metric is inherited by an event that extends the container sample and
// can be overridden from a user file.
func TestUniqueMetricInheritsAndOverrides(t *testing.T) {
	over := "events:\n  K8sContainerSample:\n    unique_metric: kubernetes.cpu.requests\n  MyContainers:\n    kind: infra\n    extends: K8sContainerSample\n"
	c, err := LoadWithOverride(strings.NewReader(over))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Events["K8sContainerSample"].UniqueMetric; got != "kubernetes.cpu.requests" {
		t.Errorf("override = %q", got)
	}
	if got := c.Events["MyContainers"].UniqueMetric; got != "kubernetes.cpu.requests" {
		t.Errorf("inherited = %q", got)
	}
	if a, ok := c.Events["MyContainers"].Attribute("podName"); !ok || a.Tag != "pod_name" {
		t.Errorf("inherited podName = %+v", a)
	}
}
