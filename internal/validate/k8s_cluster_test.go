package validate

import (
	"strings"
	"testing"
)

// These tests translate the NRQL of testbed/newrelic/dashboard_infra_kubernetes.tf
// with the default catalog and validate it against fakes whose Datadog side
// EVALUATES the formula the translator wrote (see k8sDD), so a wrong expression,
// scale or aggregator shows up as a difference.

const nodeWhere = "WHERE clusterName = 'o11y-lab'"

// cpuUsedCores and allocatableCpuCoresUtilization are parenthesised exprs over
// the system check: the formula keeps its grouping, and a version without the
// parentheses would read about 90 cores instead of 2.
func TestK8sNodeCpuExprCompares(t *testing.T) {
	data := map[string][]float64{
		"system.cpu.idle":                       {83.3},
		"system.cpu.num_cores":                  {12},
		"kubernetes_state.node.cpu_allocatable": {8},
	}
	cases := []struct {
		attr    string
		nr      float64
		formula string
		queries int
		broken  string
	}{
		{"cpuUsedCores", 2.004, "((100 - query1) / 100 * query2)", 2, "(100 - query1 / 100 * query2)"},
		{"allocatableCpuCoresUtilization", 25.05, "((100 - query1) * query2 / query3)", 3, "(100 - query1 * query2 / query3)"},
	}
	for _, c := range cases {
		t.Run(c.attr, func(t *testing.T) {
			nrql := "SELECT average(" + c.attr + ") FROM K8sNodeSample " + nodeWhere
			nr := &fakeNR{rows: []map[string]any{{"c0": c.nr}}}
			dd := k8sDD(t, "", []string{"node"}, data)
			it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), nr, dd)
			if it.Verdict != VerdictMatch || len(it.Series) != 1 {
				t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
			}
			qs, fs := dd.scalarCalls[0][0], dd.scalarCalls[0][1]
			if len(qs) != c.queries || fs[0].(map[string]any)["formula"] != c.formula {
				t.Errorf("request = %v / %v", qs, fs)
			}
			bad := withFormula(t, k8sWidget(t, "viz.billboard", nrql), c.formula, c.broken)
			if it := runK8s(t, bad, nr, k8sDD(t, "", []string{"node"}, data)); it.Verdict != VerdictDifferent {
				t.Errorf("an expr that lost its parentheses: %s %+v", it.Verdict, it.Series)
			}
		})
	}
}

// runningPods: the Datadog metric is one series per namespace/deployment, so the
// request sums the series (sum:, read with an avg time aggregator); an avg: query
// would give 1.5 where New Relic reports 27.
func TestK8sRunningPodsSumsTheSeries(t *testing.T) {
	nrql := "SELECT average(runningPods) FROM K8sNodeSample " + nodeWhere
	nr := &fakeNR{rows: []map[string]any{{"c0": 27.0}}}
	dd := k8sDD(t, "", []string{"node"}, map[string][]float64{"kubernetes.pods.running": {27}})
	it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), nr, dd)
	if it.Verdict != VerdictMatch {
		t.Fatalf("verdict %s: %+v", it.Verdict, it.Series)
	}
	q := dd.scalarCalls[0][0][0].(map[string]any)
	if !strings.HasPrefix(q["query"].(string), "sum:kubernetes.pods.running{") || q["aggregator"] != "avg" {
		t.Errorf("request = %v", q)
	}
	// the average of the per-series values is what the sum is there to avoid
	avg := k8sDD(t, "", []string{"node"}, map[string][]float64{"kubernetes.pods.running": {1.5}})
	if it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), nr, avg); it.Verdict != VerdictDifferent {
		t.Errorf("1.5 vs 27: %s %+v", it.Verdict, it.Series)
	}
}

// uniqueCount(podName) FACET namespaceName: one Datadog group per namespace, each
// the sum of the pod metric; the groups join New Relic's facets on their values.
func TestK8sPodsByNamespaceCompares(t *testing.T) {
	nrql := "SELECT uniqueCount(podName) FROM K8sPodSample " + nodeWhere + " FACET namespaceName"
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("o11y-load", map[string]any{"c0": 10.0}),
		nrFacetRow("kube-system", map[string]any{"c0": 9.0}),
		nrFacetRow("newrelic", map[string]any{"c0": 5.0}),
		nrFacetRow("datadog", map[string]any{"c0": 3.0}),
	}}
	groups := []string{"datadog", "kube-system", "newrelic", "o11y-load"}
	dd := k8sDD(t, "kube_namespace", groups, map[string][]float64{"kubernetes_state.pod.status_phase": {3, 9, 5, 10}})
	it := runK8s(t, k8sWidget(t, "viz.bar", nrql), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 4 || it.Series[0].Kind != kindCount {
		t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
	}
	if s := series(it, "kube_namespace=o11y-load", "uniquecount(podName)"); s == nil || *s.NR != 10 || *s.DD != 10 {
		t.Errorf("o11y-load = %+v", s)
	}
	q := dd.scalarCalls[0][0][0].(map[string]any)
	if !strings.HasSuffix(q["query"].(string), "by {kube_namespace}") || strings.Contains(strings.Join(it.Checks, ";"), "count_not_null") {
		t.Errorf("request %v, checks %v", q, it.Checks)
	}
	if !strings.Contains(strings.Join(it.Checks, ";"), "compared per kube_namespace") {
		t.Errorf("checks = %v", it.Checks)
	}
	// kubernetes_state.pod.count (5.8 pods in kube-system) is the wrong metric and is caught
	wrong := k8sDD(t, "kube_namespace", groups, map[string][]float64{"kubernetes_state.pod.status_phase": {3, 5.8, 5, 10}})
	if it := runK8s(t, k8sWidget(t, "viz.bar", nrql), nr, wrong); it.Verdict != VerdictDifferent {
		t.Errorf("kube-system 5.8 vs 9: %s %+v", it.Verdict, it.Series)
	}
}

// New Relic's phase "Running" and Datadog's pod_phase "running" are one group;
// a phase New Relic has and Datadog lacks counts as 0 there and differs.
func TestK8sPodPhasesPairCaseInsensitively(t *testing.T) {
	nrql := "SELECT uniqueCount(podName) FROM K8sPodSample " + nodeWhere + " FACET status"
	data := map[string][]float64{"kubernetes_state.pod.status_phase": {27}}
	nr := &fakeNR{rows: []map[string]any{nrFacetRow("Running", map[string]any{"c0": 27.0})}}
	it := runK8s(t, k8sWidget(t, "viz.pie", nrql), nr, k8sDD(t, "pod_phase", []string{"running"}, data))
	if it.Verdict != VerdictMatch || len(it.Series) != 1 || it.Series[0].NR == nil || it.Series[0].DD == nil {
		t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
	}
	nr = &fakeNR{rows: []map[string]any{
		nrFacetRow("Running", map[string]any{"c0": 27.0}),
		nrFacetRow("Pending", map[string]any{"c0": 2.0}),
	}}
	it = runK8s(t, k8sWidget(t, "viz.pie", nrql), nr, k8sDD(t, "pod_phase", []string{"running"}, data))
	if it.Verdict != VerdictDifferent || len(it.Series) != 2 {
		t.Fatalf("a missing Pending group: %s %+v", it.Verdict, it.Series)
	}
	if s := series(it, "pod_phase=Pending", "uniquecount(podName)"); s == nil || s.Verdict != VerdictDifferent || !strings.Contains(s.Note, "counted as 0") {
		t.Errorf("pending = %+v", s)
	}
}

// uniqueCount without a facet: the pods of one namespace, and the namespaces of
// the cluster; both are one number on each side.
func TestK8sEntityCountWithoutFacetCompares(t *testing.T) {
	pods := "SELECT uniqueCount(podName) FROM K8sPodSample " + nodeWhere + " AND namespaceName = 'o11y-load'"
	nr := &fakeNR{rows: []map[string]any{{"c0": 10.0}}}
	dd := k8sDD(t, "", []string{"x"}, map[string][]float64{"kubernetes_state.pod.status_phase": {10}})
	it := runK8s(t, k8sWidget(t, "viz.billboard", pods), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 1 || *it.Series[0].DD != 10 {
		t.Fatalf("pods: %s %+v", it.Verdict, it.Series)
	}
	if q := dd.scalarCalls[0][0][0].(map[string]any); q["query"] != "sum:kubernetes_state.pod.status_phase{kube_cluster_name:o11y-lab,kube_namespace:o11y-load}" || q["aggregator"] != "max" {
		t.Errorf("pods request = %v", q)
	}

	namespaces := "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample " + nodeWhere
	nr = &fakeNR{rows: []map[string]any{{"c0": 7.0}}}
	it = runK8s(t, k8sWidget(t, "viz.billboard", namespaces), nr, k8sDD(t, "", []string{"x"}, map[string][]float64{"kubernetes_state.namespace.count": {7}}))
	if it.Verdict != VerdictMatch {
		t.Fatalf("namespaces: %s %+v", it.Verdict, it.Series)
	}
	if it := runK8s(t, k8sWidget(t, "viz.billboard", namespaces), nr, k8sDD(t, "", []string{"x"}, map[string][]float64{"kubernetes_state.namespace.count": {3}})); it.Verdict != VerdictDifferent {
		t.Errorf("3 vs 7 namespaces: %s %+v", it.Verdict, it.Series)
	}
}

// fsCapacityUtilization: a 0-1 fraction in Datadog, a percent in New Relic.
func TestK8sNodeCapacityTableCompares(t *testing.T) {
	nrql := "SELECT latest(allocatableCpuCores) AS 'CPU cores', latest(allocatableMemoryBytes) / 1e9 AS 'Memory GB', latest(allocatablePods) AS 'Pods', average(fsCapacityUtilization) AS 'Disk used %' FROM K8sNodeSample " + nodeWhere + " FACET nodeName"
	nr := &fakeNR{rows: []map[string]any{nrFacetRow("docker-desktop", map[string]any{"c0": 12.0, "c1": 8.054308864, "c2": 110.0, "c3": 2.79})}}
	data := map[string][]float64{
		"kubernetes_state.node.cpu_allocatable":    {12},
		"kubernetes_state.node.memory_allocatable": {8054308864},
		"kubernetes_state.node.pods_allocatable":   {110},
		"kubernetes.node.filesystem.usage_pct":     {0.0279},
	}
	dd := k8sDD(t, "kube_node", []string{"docker-desktop"}, data)
	it := runK8s(t, k8sWidget(t, "viz.table", nrql), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 4 {
		t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
	}
	if s := series(it, "kube_node=docker-desktop", "Disk used %"); s == nil || *s.NR != 2.79 || *s.DD < 2.78 || *s.DD > 2.80 {
		t.Errorf("disk = %+v", s)
	}
	bad := withFormula(t, k8sWidget(t, "viz.table", nrql), "(query4 * 100)", "query4")
	if it := runK8s(t, bad, nr, k8sDD(t, "kube_node", []string{"docker-desktop"}, data)); it.Verdict != VerdictDifferent {
		t.Errorf("an unscaled fraction: %s %+v", it.Verdict, it.Series)
	}
}

// Deployments: four replica gauges per deployment, read with latest().
func TestK8sDeploymentTableCompares(t *testing.T) {
	nrql := "SELECT latest(podsDesired) AS 'Desired', latest(podsAvailable) AS 'Available', latest(podsUnavailable) AS 'Unavailable', latest(podsReady) AS 'Ready' FROM K8sDeploymentSample " + nodeWhere + " AND namespaceName = 'o11y-load' FACET deploymentName"
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("web", map[string]any{"c0": 3.0, "c1": 3.0, "c2": 0.0, "c3": 3.0}),
		nrFacetRow("unready", map[string]any{"c0": 2.0, "c1": 0.0, "c2": 2.0, "c3": 0.0}),
	}}
	data := map[string][]float64{
		"kubernetes_state.deployment.replicas_desired":     {3, 2},
		"kubernetes_state.deployment.replicas_available":   {3, 0},
		"kubernetes_state.deployment.replicas_unavailable": {0, 2},
		"kubernetes_state.deployment.replicas_ready":       {3, 0},
	}
	dd := k8sDD(t, "kube_deployment", []string{"web", "unready"}, data)
	it := runK8s(t, k8sWidget(t, "viz.table", nrql), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 8 {
		t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
	}
	for _, q := range dd.scalarCalls[0][0] {
		if q.(map[string]any)["aggregator"] != "last" {
			t.Errorf("latest() must read the last value: %v", q)
		}
	}
}
