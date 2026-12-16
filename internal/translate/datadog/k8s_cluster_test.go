package datadog

import (
	"encoding/json"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

// The 13 widgets of testbed/newrelic/dashboard_infra_kubernetes.tf: node,
// pod, deployment, daemonset and namespace samples. None may be manual.
func TestK8sClusterWidgets(t *testing.T) {
	type q struct{ name, query, aggregator string }
	const (
		w  = " WHERE clusterName = 'o11y-lab'"
		sc = "kube_cluster_name:o11y-lab"
		ns = "{kube_node:*," + sc + "}" // node samples: scope_tags then the WHERE terms
	)
	cases := []struct {
		name, viz, nrql string
		status          Status
		queries         []q
		formulas        []string
		aliases         []string // "" = none
	}{
		{"1 nodes", "viz.billboard", "SELECT uniqueCount(nodeName) FROM K8sNodeSample" + w,
			StatusAutoWarn, []q{{"query1", "avg:kubernetes_state.node.cpu_allocatable" + ns + " by {kube_node}", "avg"}},
			[]string{"count_not_null(query1)"}, nil},
		{"2 running pods (space sum)", "viz.billboard", "SELECT average(runningPods) FROM K8sNodeSample" + w,
			StatusAuto, []q{{"query1", "sum:kubernetes.pods.running" + ns, "avg"}},
			[]string{"query1"}, nil},
		{"3 node cpu cores", "viz.billboard", "SELECT average(cpuUsedCores) FROM K8sNodeSample" + w,
			StatusAuto, []q{
				{"query1", "avg:system.cpu.idle" + ns, "avg"},
				{"query2", "avg:system.cpu.num_cores" + ns, "avg"}},
			[]string{"((100 - query1) / 100 * query2)"}, nil},
		{"4 node cpu percent of allocatable", "viz.billboard", "SELECT average(allocatableCpuCoresUtilization) FROM K8sNodeSample" + w,
			StatusAuto, []q{
				{"query1", "avg:system.cpu.idle" + ns, "avg"},
				{"query2", "avg:system.cpu.num_cores" + ns, "avg"},
				{"query3", "avg:kubernetes_state.node.cpu_allocatable" + ns, "avg"}},
			[]string{"((100 - query1) * query2 / query3)"}, nil},
		{"5 namespaces", "viz.billboard", "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample" + w,
			StatusAuto, []q{{"query1", "sum:kubernetes_state.namespace.count{" + sc + "}", "max"}},
			[]string{"query1"}, nil},
		{"6 pods in o11y-load", "viz.billboard", "SELECT uniqueCount(podName) FROM K8sPodSample" + w + " AND namespaceName = 'o11y-load'",
			StatusAuto, []q{{"query1", "sum:kubernetes_state.pod.status_phase{" + sc + ",kube_namespace:o11y-load}", "max"}},
			[]string{"query1"}, nil},
		{"7 cpu used vs allocatable", "viz.line", "SELECT average(cpuUsedCores) AS 'used', average(allocatableCpuCores) AS 'allocatable' FROM K8sNodeSample" + w + " TIMESERIES AUTO",
			StatusAuto, []q{
				{"query1", "avg:system.cpu.idle" + ns, ""},
				{"query2", "avg:system.cpu.num_cores" + ns, ""},
				{"query3", "avg:kubernetes_state.node.cpu_allocatable" + ns, ""}},
			[]string{"((100 - query1) / 100 * query2)", "query3"}, []string{"used", "allocatable"}},
		{"8 pods by namespace (FACET)", "viz.bar", "SELECT uniqueCount(podName) FROM K8sPodSample" + w + " FACET namespaceName",
			StatusAuto, []q{{"query1", "sum:kubernetes_state.pod.status_phase{" + sc + "} by {kube_namespace}", "max"}},
			[]string{"query1"}, nil},
		{"9 pods by phase (FACET status)", "viz.pie", "SELECT uniqueCount(podName) FROM K8sPodSample" + w + " FACET status",
			StatusAuto, []q{{"query1", "sum:kubernetes_state.pod.status_phase{" + sc + "} by {pod_phase}", "max"}},
			[]string{"query1"}, nil},
		{"10 deployments desired vs available", "viz.table",
			"SELECT latest(podsDesired) AS 'Desired', latest(podsAvailable) AS 'Available', latest(podsUnavailable) AS 'Unavailable', latest(podsReady) AS 'Ready' FROM K8sDeploymentSample" + w + " AND namespaceName = 'o11y-load' FACET deploymentName",
			StatusAuto, []q{
				{"query1", "avg:kubernetes_state.deployment.replicas_desired{" + sc + ",kube_namespace:o11y-load} by {kube_deployment}", "last"},
				{"query2", "avg:kubernetes_state.deployment.replicas_available{" + sc + ",kube_namespace:o11y-load} by {kube_deployment}", "last"},
				{"query3", "avg:kubernetes_state.deployment.replicas_unavailable{" + sc + ",kube_namespace:o11y-load} by {kube_deployment}", "last"},
				{"query4", "avg:kubernetes_state.deployment.replicas_ready{" + sc + ",kube_namespace:o11y-load} by {kube_deployment}", "last"}},
			[]string{"query1", "query2", "query3", "query4"}, []string{"Desired", "Available", "Unavailable", "Ready"}},
		{"11 available replicas by deployment", "viz.line",
			"SELECT average(podsAvailable) FROM K8sDeploymentSample" + w + " AND namespaceName = 'o11y-load' FACET deploymentName TIMESERIES AUTO",
			StatusAuto, []q{{"query1", "avg:kubernetes_state.deployment.replicas_available{" + sc + ",kube_namespace:o11y-load} by {kube_deployment}", ""}},
			[]string{"query1"}, nil},
		{"12 daemonsets", "viz.table",
			"SELECT latest(podsDesired) AS 'Desired', latest(podsReady) AS 'Ready', latest(podsAvailable) AS 'Available' FROM K8sDaemonsetSample" + w + " FACET daemonsetName",
			StatusAuto, []q{
				{"query1", "avg:kubernetes_state.daemonset.desired{" + sc + "} by {kube_daemon_set}", "last"},
				{"query2", "avg:kubernetes_state.daemonset.ready{" + sc + "} by {kube_daemon_set}", "last"},
				{"query3", "avg:kubernetes_state.daemonset.daemons_available{" + sc + "} by {kube_daemon_set}", "last"}},
			[]string{"query1", "query2", "query3"}, []string{"Desired", "Ready", "Available"}},
		{"13 node capacity", "viz.table",
			"SELECT latest(allocatableCpuCores) AS 'CPU cores', latest(allocatableMemoryBytes) / 1e9 AS 'Memory GB', latest(allocatablePods) AS 'Pods', average(fsCapacityUtilization) AS 'Disk used %' FROM K8sNodeSample" + w + " FACET nodeName",
			StatusAuto, []q{
				{"query1", "avg:kubernetes_state.node.cpu_allocatable{kube_node:*," + sc + "} by {kube_node}", "last"},
				{"query2", "avg:kubernetes_state.node.memory_allocatable{kube_node:*," + sc + "} by {kube_node}", "last"},
				{"query3", "avg:kubernetes_state.node.pods_allocatable{kube_node:*," + sc + "} by {kube_node}", "last"},
				{"query4", "avg:kubernetes.node.filesystem.usage_pct{kube_node:*," + sc + "} by {kube_node}", "avg"}},
			[]string{"query1", "(query2 / 1000000000)", "query3", "(query4 * 100)"}, []string{"CPU cores", "Memory GB", "Pods", "Disk used %"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("1", c.viz, "W", c.nrql))
			if r.Status != c.status {
				t.Fatalf("status = %s, want %s: %v", r.Status, c.status, r.Reasons)
			}
			req := requestOf(t, r)
			qb, _ := json.Marshal(req["queries"])
			var queries []map[string]any
			_ = json.Unmarshal(qb, &queries)
			if len(queries) != len(c.queries) {
				t.Fatalf("queries = %s", qb)
			}
			for i, want := range c.queries {
				agg, _ := queries[i]["aggregator"].(string)
				if queries[i]["name"] != want.name || queries[i]["query"] != want.query || agg != want.aggregator {
					t.Errorf("query %d = %v, want %+v", i+1, queries[i], want)
				}
			}
			fb, _ := json.Marshal(req["formulas"])
			var formulas []map[string]any
			_ = json.Unmarshal(fb, &formulas)
			if len(formulas) != len(c.formulas) {
				t.Fatalf("formulas = %s, want %v", fb, c.formulas)
			}
			for i, want := range c.formulas {
				alias := ""
				if i < len(c.aliases) {
					alias = c.aliases[i]
				}
				if formulas[i]["formula"] != want {
					t.Errorf("formula %d = %v, want %s", i+1, formulas[i]["formula"], want)
				}
				if a, _ := formulas[i]["alias"].(string); a != alias {
					t.Errorf("alias %d = %q, want %q", i+1, a, alias)
				}
			}
		})
	}
}

// space: sum pins the space aggregator whatever the function is; the function
// still sets the time aggregation (scalar aggregator, rollup, monitor window).
func TestSpaceAggregatorOverridesTheFunction(t *testing.T) {
	const scope = "{kube_node:*,kube_cluster_name:o11y-lab}"
	for _, c := range []struct{ fn, aggregator string }{
		{"average", "avg"}, {"sum", "sum"}, {"max", "max"}, {"min", "min"},
	} {
		r := oneWidget(t, wdg("1", "viz.billboard", "W", "SELECT "+c.fn+"(runningPods) FROM K8sNodeSample WHERE clusterName = 'o11y-lab'"))
		if r.Status != StatusAuto && r.Status != StatusAutoWarn {
			t.Fatalf("%s: %s %v", c.fn, r.Status, r.Reasons)
		}
		req := requestOf(t, r)
		qb, _ := json.Marshal(req["queries"])
		if !strings.Contains(string(qb), `"query":"sum:kubernetes.pods.running`+scope+`"`) || !strings.Contains(string(qb), `"aggregator":"`+c.aggregator+`"`) {
			t.Errorf("%s(runningPods) = %s", c.fn, qb)
		}
	}
	// a timeseries rollup carries the function, not the space aggregator
	r := oneWidget(t, wdg("2", "viz.line", "W", "SELECT max(runningPods) FROM K8sNodeSample TIMESERIES 5 minutes"))
	qb, _ := json.Marshal(requestOf(t, r)["queries"])
	if !strings.Contains(string(qb), `sum:kubernetes.pods.running{kube_node:*}.rollup(max, 300)`) {
		t.Errorf("rollup = %s", qb)
	}
	// without the catalog space the function decides, as before
	r = oneWidget(t, wdg("3", "viz.billboard", "W", "SELECT average(cpuLimitCores) FROM K8sContainerSample"))
	qb, _ = json.Marshal(requestOf(t, r)["queries"])
	if !strings.Contains(string(qb), `"query":"avg:kubernetes.cpu.limits`) {
		t.Errorf("no space = %s", qb)
	}
	// an alert keeps the function as the monitor's time aggregator
	a := tr(t, rule("SELECT average(runningPods) FROM K8sNodeSample WHERE clusterName = 'o11y-lab'", term("CRITICAL", "BELOW", 20, 300, "ALL")))
	if a.Status != StatusAuto || a.Monitor.Query != "avg(last_5m):sum:kubernetes.pods.running{kube_node:*,kube_cluster_name:o11y-lab} < 20" {
		t.Errorf("alert = %s %q %v", a.Status, a.Monitor.Query, a.Reasons)
	}
	a = tr(t, rule("SELECT max(runningPods) FROM K8sNodeSample", term("CRITICAL", "ABOVE", 100, 300, "ALL")))
	if a.Monitor.Query != "max(last_5m):sum:kubernetes.pods.running{kube_node:*} > 100" {
		t.Errorf("max alert = %q", a.Monitor.Query)
	}
}

// uniqueCount of the entity attribute is sum:<metric> by {facet tags}: exact, and
// with a FACET it gives one count per facet value.
func TestEntityCountQueries(t *testing.T) {
	cases := []struct {
		name, nrql, query string
	}{
		{"no facet", "SELECT uniqueCount(podName) FROM K8sPodSample",
			"sum:kubernetes_state.pod.status_phase{*}"},
		{"facet", "SELECT uniqueCount(podName) FROM K8sPodSample FACET namespaceName",
			"sum:kubernetes_state.pod.status_phase{*} by {kube_namespace}"},
		{"two facets", "SELECT uniqueCount(podName) FROM K8sPodSample FACET namespaceName, status",
			"sum:kubernetes_state.pod.status_phase{*} by {kube_namespace,pod_phase}"},
		{"capitalised status value is mapped", "SELECT uniqueCount(podName) FROM K8sPodSample WHERE status = 'Running' FACET namespaceName",
			"sum:kubernetes_state.pod.status_phase{pod_phase:running} by {kube_namespace}"},
		{"status IN list", "SELECT uniqueCount(podName) FROM K8sPodSample WHERE status IN ('Pending', 'Failed')",
			"sum:kubernetes_state.pod.status_phase{pod_phase IN (pending,failed)}"},
		{"status !=", "SELECT uniqueCount(podName) FROM K8sPodSample WHERE status != 'Running'",
			"sum:kubernetes_state.pod.status_phase{!pod_phase:running}"},
		{"a value that is not in the map is lowercased", "SELECT uniqueCount(podName) FROM K8sPodSample WHERE status = 'Terminating'",
			"sum:kubernetes_state.pod.status_phase{pod_phase:terminating}"},
		{"namespaces by status", "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample WHERE status = 'Active'",
			"sum:kubernetes_state.namespace.count{phase:active}"},
		{"namespaces facet", "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample FACET status",
			"sum:kubernetes_state.namespace.count{*} by {phase}"},
		{"timeseries", "SELECT uniqueCount(podName) FROM K8sPodSample FACET namespaceName TIMESERIES 1 minute",
			"sum:kubernetes_state.pod.status_phase{*} by {kube_namespace}.rollup(max, 60)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			viz := "viz.table"
			if strings.Contains(c.nrql, "TIMESERIES") {
				viz = "viz.line"
			}
			r := oneWidget(t, wdg("1", viz, "W", c.nrql))
			if r.Status != StatusAuto {
				t.Fatalf("status %s: %v", r.Status, r.Reasons)
			}
			req := requestOf(t, r)
			qb, _ := json.Marshal(req["queries"])
			var queries []map[string]any
			_ = json.Unmarshal(qb, &queries)
			if len(queries) != 1 || queries[0]["query"] != c.query {
				t.Errorf("query = %s, want %s", qb, c.query)
			}
			if fb, _ := json.Marshal(req["formulas"]); !strings.Contains(string(fb), `"formula":"query1"`) || strings.Contains(string(fb), "count_not_null") {
				t.Errorf("formulas = %s", fb)
			}
		})
	}
	// what is counted is said in a note, not a warning: the count is exact
	r := oneWidget(t, wdg("1", "viz.billboard", "W", "SELECT uniqueCount(podName) FROM K8sPodSample"))
	if all := strings.Join(r.Reasons, "\n"); !strings.Contains(all, "note: uniqueCount(podName) of K8sPodSample is the sum of kubernetes_state.pod.status_phase, which reports 1 per entity") || strings.Contains(all, "warn:") {
		t.Errorf("reasons: %s", all)
	}
}

// Anything the entity-count metric cannot answer stays manual, with the reason.
func TestEntityCountLimits(t *testing.T) {
	cases := []struct{ name, nrql, reason string }{
		// the namespace metric has no namespace-name tag: no silent empty result
		{"namespace filter", "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample WHERE namespaceName = 'o11y-load'", `attribute "namespaceName" of K8sNamespaceSample is not in the mapping catalog`},
		{"namespace facet", "SELECT uniqueCount(namespaceName) FROM K8sNamespaceSample FACET namespaceName", `attribute "namespaceName" of K8sNamespaceSample is not in the mapping catalog`},
		// pods have no unique_metric, so only the entity attribute is countable
		{"other attribute", "SELECT uniqueCount(nodeName) FROM K8sPodSample", ""},
		{"count star", "SELECT count(*) FROM K8sPodSample", ""},
		{"node memory used", "SELECT average(memoryUsedBytes) FROM K8sNodeSample", `attribute "memoryUsedBytes" of K8sNodeSample is not in the mapping catalog`},
		{"node memory working set", "SELECT average(memoryWorkingSetBytes) FROM K8sNodeSample", `attribute "memoryWorkingSetBytes" of K8sNodeSample is not in the mapping catalog`},
		{"node memory utilisation", "SELECT average(allocatableMemoryUtilization) FROM K8sNodeSample", `attribute "allocatableMemoryUtilization" of K8sNodeSample is not in the mapping catalog`},
		// a multi-metric expr cannot be maxed
		{"max of a multi-metric expr", "SELECT max(cpuUsedCores) FROM K8sNodeSample", "not the combination of the per-metric maxs"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("1", "viz.billboard", "W", c.nrql))
			if r.Status != StatusManual || !strings.Contains(strings.Join(r.Reasons, "\n"), c.reason) {
				t.Errorf("status %s: %v", r.Status, r.Reasons)
			}
		})
	}
}

// An event with both unique_metric and an entity count uses the entity count for
// that attribute (it works with a FACET); the unique_metric form still serves
// the other attributes of the event.
func TestEntityCountWinsOverUniqueMetric(t *testing.T) {
	over := "events:\n  K8sPodSample:\n    unique_metric: kubernetes_state.pod.ready\n"
	c, err := mapping.LoadWithOverride(strings.NewReader(over))
	if err != nil {
		t.Fatal(err)
	}
	translate := func(nrql string) WidgetResult {
		d := model.Dashboard{GUID: "G", Name: "D", Pages: []model.Page{{GUID: "P", Name: "P", Widgets: []model.Widget{wdg("1", "viz.table", "W", nrql)}}}}
		return TranslateDashboard(d, c).Pages[0].Widgets[0]
	}
	r := translate("SELECT uniqueCount(podName) FROM K8sPodSample FACET namespaceName")
	qb, _ := json.Marshal(requestOf(t, r)["queries"])
	if r.Status != StatusAuto || !strings.Contains(string(qb), `"sum:kubernetes_state.pod.status_phase{*} by {kube_namespace}"`) {
		t.Errorf("podName: %s %s %v", r.Status, qb, r.Reasons)
	}
	r = translate("SELECT uniqueCount(nodeName) FROM K8sPodSample")
	qb, _ = json.Marshal(requestOf(t, r)["queries"])
	if r.Status != StatusAutoWarn || !strings.Contains(string(qb), `avg:kubernetes_state.pod.ready{*} by {kube_node}`) {
		t.Errorf("nodeName: %s %s %v", r.Status, qb, r.Reasons)
	}
}

// Parenthesised multi-metric exprs reach the monitor query as written, with every
// operand rolled up on its own over several buckets.
func TestParenthesisedExprAlerts(t *testing.T) {
	const (
		idle  = "avg:system.cpu.idle{kube_node:*,kube_cluster_name:o11y-lab}"
		cores = "avg:system.cpu.num_cores{kube_node:*,kube_cluster_name:o11y-lab}"
		alloc = "avg:kubernetes_state.node.cpu_allocatable{kube_node:*,kube_cluster_name:o11y-lab}"
		where = " FROM K8sNodeSample WHERE clusterName = 'o11y-lab'"
	)
	a := tr(t, rule("SELECT average(cpuUsedCores)"+where, term("CRITICAL", "ABOVE", 2, 300, "ALL")))
	if a.Status != StatusAuto || a.Monitor.Query != "avg(last_5m):(100 - "+idle+") / 100 * "+cores+" > 2" {
		t.Errorf("cpuUsedCores = %s %q %v", a.Status, a.Monitor.Query, a.Reasons)
	}
	a = tr(t, rule("SELECT average(allocatableCpuCoresUtilization)"+where, term("CRITICAL", "ABOVE", 80, 300, "ALL")))
	if a.Monitor.Query != "avg(last_5m):(100 - "+idle+") * "+cores+" / "+alloc+" > 80" {
		t.Errorf("utilisation = %q", a.Monitor.Query)
	}
	a = tr(t, rule("SELECT average(cpuUsedCores)"+where, term("CRITICAL", "ABOVE", 2, 600, "ALL")))
	want := "(100 - " + idle + ".rollup(avg, 300)) / 100 * " + cores + ".rollup(avg, 300) > 2"
	if !strings.HasSuffix(a.Monitor.Query, want) {
		t.Errorf("bucketed = %q", a.Monitor.Query)
	}
	// max/min of a combination is refused, as for every multi-metric attribute
	for _, fn := range []string{"max", "min"} {
		if a := tr(t, rule("SELECT "+fn+"(cpuUsedCores)"+where)); a.Status != StatusManual {
			t.Errorf("%s of a multi-metric expr: %s", fn, a.Status)
		}
	}
	// fsCapacityUtilization is a 0-1 fraction: the threshold is divided by 100 and the scale recorded
	a = tr(t, rule("SELECT average(fsCapacityUtilization)"+where+" FACET nodeName", term("CRITICAL", "ABOVE", 85, 300, "ALL")))
	if a.Monitor.Query != "avg(last_5m):avg:kubernetes.node.filesystem.usage_pct{kube_node:*,kube_cluster_name:o11y-lab} by {kube_node} > 0.85" || a.ValueScale != 0.01 {
		t.Errorf("fs = %q scale %v", a.Monitor.Query, a.ValueScale)
	}
}
