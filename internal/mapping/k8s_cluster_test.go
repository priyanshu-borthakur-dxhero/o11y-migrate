package mapping

import (
	"strings"
	"testing"
)

func TestK8sClusterCatalog(t *testing.T) {
	c := MustDefault()
	for _, n := range []string{"K8sNodeSample", "K8sPodSample", "K8sDeploymentSample", "K8sDaemonsetSample", "K8sNamespaceSample"} {
		if ev, ok := c.Event(n); !ok || ev.Kind != KindInfra {
			t.Fatalf("%s = %+v", n, ev)
		}
	}

	node, _ := c.Event("K8sNodeSample")
	if node.UniqueMetric != "kubernetes_state.node.cpu_allocatable" || node.EntityCountMetric != "" || len(node.ScopeTags) != 1 || node.ScopeTags[0] != "kube_node:*" {
		t.Errorf("node: unique_metric %q entity %q scope %v", node.UniqueMetric, node.EntityCountMetric, node.ScopeTags)
	}
	// runningPods is split per namespace/deployment series: summed whatever the function
	if a, _ := node.Attribute("runningPods"); a == nil || a.Metric != "kubernetes.pods.running" || a.Space != "sum" {
		t.Errorf("runningPods = %+v", a)
	}
	// the node CPU attributes are parenthesised multi-metric exprs
	multi := map[string]struct {
		expr    string
		metrics map[string]string
	}{
		"cpuUsedCores": {"(100 - {idle}) / 100 * {cores}", map[string]string{"idle": "system.cpu.idle", "cores": "system.cpu.num_cores"}},
		"allocatableCpuCoresUtilization": {"(100 - {idle}) * {cores} / {alloc}", map[string]string{
			"idle": "system.cpu.idle", "cores": "system.cpu.num_cores", "alloc": "kubernetes_state.node.cpu_allocatable"}},
	}
	for name, want := range multi {
		a, _ := node.Attribute(name)
		if a == nil || a.Expr != want.expr || len(a.Metrics) != len(want.metrics) {
			t.Errorf("%s = %+v", name, a)
			continue
		}
		for k, m := range want.metrics {
			if a.Metrics[k] != m {
				t.Errorf("%s metrics[%s] = %q, want %q", name, k, a.Metrics[k], m)
			}
		}
		if len(a.Operands()) != len(want.metrics) || a.Space != "" {
			t.Errorf("%s operands %v space %q", name, a.Operands(), a.Space)
		}
	}
	if a, _ := node.Attribute("cpuUsedCores"); a.Unit != "cores" {
		t.Errorf("cpuUsedCores unit = %q", a.Unit)
	}
	// the 0-1 filesystem fraction is New Relic's percent / 100
	if a, _ := node.Attribute("fsCapacityUtilization"); a == nil || a.Metric != "kubernetes.node.filesystem.usage_pct" || a.ToDD(2.79) != 0.0279 {
		t.Errorf("fsCapacityUtilization = %+v", a)
	}
	measures := map[string]string{
		"allocatableCpuCores": "kubernetes_state.node.cpu_allocatable", "allocatableMemoryBytes": "kubernetes_state.node.memory_allocatable",
		"allocatablePods": "kubernetes_state.node.pods_allocatable",
	}
	for name, metric := range measures {
		if a, ok := node.Attribute(name); !ok || a.Metric != metric || a.Scaled() {
			t.Errorf("%s = %+v, want %s", name, a, metric)
		}
	}
	// no Datadog node metric matches these: they stay manual
	for _, name := range []string{"memoryUsedBytes", "memoryWorkingSetBytes", "allocatableMemoryUtilization"} {
		if a, ok := node.Attribute(name); ok {
			t.Errorf("%s must stay unmapped, got %+v", name, a)
		}
	}

	pod, _ := c.Event("K8sPodSample")
	if pod.EntityAttribute != "podName" || pod.EntityCountMetric != "kubernetes_state.pod.status_phase" || pod.UniqueMetric != "" {
		t.Errorf("pod entity %q %q", pod.EntityAttribute, pod.EntityCountMetric)
	}
	tags := map[string]string{"podName": "pod_name", "namespaceName": "kube_namespace", "namespace": "kube_namespace", "clusterName": "kube_cluster_name", "nodeName": "kube_node", "deploymentName": "kube_deployment", "status": "pod_phase"}
	for name, tag := range tags {
		if a, ok := pod.Attribute(name); !ok || a.Tag != tag {
			t.Errorf("pod %s = %+v, want tag %s", name, a, tag)
		}
	}
	// New Relic's capitalised phases map to Datadog's lowercase pod_phase
	st, _ := pod.Attribute("status")
	for _, v := range []string{"Running", "Pending", "Succeeded", "Failed", "Unknown"} {
		if got := st.Values[v]; len(got) != 1 || got[0] != strings.ToLower(v) {
			t.Errorf("status %s -> %v", v, got)
		}
	}

	ns, _ := c.Event("K8sNamespaceSample")
	if ns.EntityAttribute != "namespaceName" || ns.EntityCountMetric != "kubernetes_state.namespace.count" {
		t.Errorf("namespace entity %q %q", ns.EntityAttribute, ns.EntityCountMetric)
	}
	if a, _ := ns.Attribute("status"); a == nil || a.Tag != "phase" || a.Values["Active"][0] != "active" || a.Values["Terminating"][0] != "terminating" {
		t.Errorf("namespace status = %+v", a)
	}
	if _, ok := ns.Attribute("namespaceName"); ok {
		t.Error("kubernetes_state.namespace.count has no namespace tag: namespaceName must stay unmapped")
	}

	dep, _ := c.Event("K8sDeploymentSample")
	for name, metric := range map[string]string{
		"podsDesired": "kubernetes_state.deployment.replicas_desired", "podsAvailable": "kubernetes_state.deployment.replicas_available",
		"podsUnavailable": "kubernetes_state.deployment.replicas_unavailable", "podsReady": "kubernetes_state.deployment.replicas_ready",
		"podsTotal": "kubernetes_state.deployment.replicas",
	} {
		if a, ok := dep.Attribute(name); !ok || a.Metric != metric {
			t.Errorf("deployment %s = %+v, want %s", name, a, metric)
		}
	}
	if a, _ := dep.Attribute("deploymentName"); a == nil || a.Tag != "kube_deployment" {
		t.Errorf("deploymentName = %+v", a)
	}
	ds, _ := c.Event("K8sDaemonsetSample")
	for name, metric := range map[string]string{
		"podsDesired": "kubernetes_state.daemonset.desired", "podsReady": "kubernetes_state.daemonset.ready",
		"podsAvailable": "kubernetes_state.daemonset.daemons_available", "podsUnavailable": "kubernetes_state.daemonset.daemons_unavailable",
		"podsScheduled": "kubernetes_state.daemonset.scheduled",
	} {
		if a, ok := ds.Attribute(name); !ok || a.Metric != metric {
			t.Errorf("daemonset %s = %+v, want %s", name, a, metric)
		}
	}
	if a, _ := ds.Attribute("daemonsetName"); a == nil || a.Tag != "kube_daemon_set" {
		t.Errorf("daemonsetName = %+v", a)
	}
}

// The new fields are strictly decoded, validated and inherited like the others.
func TestSpaceAndEntityFieldsValidate(t *testing.T) {
	bad := []struct{ name, yaml, want string }{
		{"unknown space", "events:\n  E:\n    kind: infra\n    attributes:\n      x: {metric: m, space: median}\n", `space "median"`},
		{"space on a tag", "events:\n  E:\n    kind: infra\n    attributes:\n      x: {tag: t, space: sum}\n", "space needs a metric or metrics"},
		{"space with decreasing", "events:\n  E:\n    kind: infra\n    attributes:\n      x: {metric: m, expr: \"100 - {m}\", decreasing: true, space: sum}\n", "decreasing and space cannot be combined"},
		{"entity attribute alone", "events:\n  E:\n    kind: infra\n    entity_attribute: podName\n", "must be set together"},
		{"entity metric alone", "events:\n  E:\n    kind: infra\n    entity_count_metric: m\n", "must be set together"},
		{"entity on a logs event", "events:\n  E:\n    kind: logs\n    entity_attribute: a\n    entity_count_metric: m\n", "only for infra events"},
		{"typo", "events:\n  E:\n    kind: infra\n    entity_attributes: a\n", "entity_attributes"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadWithOverride(strings.NewReader(c.yaml))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}

	over := "events:\n  K8sPodSample:\n    entity_count_metric: kubernetes_state.pod.count\n  MyPods:\n    kind: infra\n    extends: K8sPodSample\n    attributes:\n      sumPods: {metric: kubernetes.pods.running, space: sum}\n"
	c, err := LoadWithOverride(strings.NewReader(over))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Events["K8sPodSample"].EntityCountMetric; got != "kubernetes_state.pod.count" {
		t.Errorf("override = %q", got)
	}
	mine := c.Events["MyPods"]
	if mine.EntityAttribute != "podName" || mine.EntityCountMetric != "kubernetes_state.pod.count" {
		t.Errorf("inherited entity = %q %q", mine.EntityAttribute, mine.EntityCountMetric)
	}
	if a, ok := mine.Attribute("sumPods"); !ok || a.Space != "sum" {
		t.Errorf("space = %+v", a)
	}
	if a, ok := mine.Attribute("podName"); !ok || a.Tag != "pod_name" {
		t.Errorf("inherited podName = %+v", a)
	}
}
