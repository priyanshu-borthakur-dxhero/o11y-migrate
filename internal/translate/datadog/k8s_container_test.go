package datadog

import (
	"encoding/json"
	"strings"
	"testing"
)

// The New Relic "Containers" dashboard (K8sContainerSample): every widget
// query converts to a Datadog formula request over container.* / kubernetes.*
// metrics. Units: container.cpu.usage is nanocores (cpuUsedCores is cores, so
// the formula divides by 1e9); the utilisation attributes are ratios of two
// metrics in the same unit times 100; memory is bytes on both sides.
func TestK8sContainerWidgets(t *testing.T) {
	type q struct{ name, query, aggregator string }
	const (
		scope = "kube_cluster_name:o11y-lab,kube_namespace:o11y-load"
		where = "WHERE clusterName = 'o11y-lab' AND namespaceName = 'o11y-load'"
	)
	cases := []struct {
		name, viz, nrql string
		status          Status
		queries         []q
		formulas        []string
		aliases         []string // "" = none
	}{
		{"1 pods", "viz.billboard", "SELECT uniqueCount(podName) FROM K8sContainerSample " + where + " SINCE 30 minutes ago",
			StatusAutoWarn, []q{{"query1", "avg:container.cpu.usage{pod_name:*," + scope + "} by {pod_name}", "avg"}},
			[]string{"count_not_null(query1)"}, nil},
		{"2 avg cpu cores", "viz.billboard", "SELECT average(cpuUsedCores) FROM K8sContainerSample " + where + " SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:container.cpu.usage{pod_name:*," + scope + "}", "avg"}},
			[]string{"(query1 / 1000000000)"}, nil},
		{"3 latest restarts of one container", "viz.billboard", "SELECT latest(restartCount) FROM K8sContainerSample " + where + " AND containerName = 'crasher' SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:kubernetes_state.container.restarts{pod_name:*," + scope + ",kube_container_name:crasher}", "last"}},
			[]string{"query1"}, nil},
		{"4 cpu by container (toplist)", "viz.bar", "SELECT average(cpuUsedCores) FROM K8sContainerSample " + where + " FACET containerName SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:container.cpu.usage{pod_name:*," + scope + "} by {kube_container_name}", "avg"}},
			[]string{"(query1 / 1000000000)"}, nil},
		{"5 cpu by pod", "viz.line", "SELECT average(cpuUsedCores) FROM K8sContainerSample " + where + " FACET podName TIMESERIES AUTO SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:container.cpu.usage{pod_name:*," + scope + "} by {pod_name}", ""}},
			[]string{"(query1 / 1000000000)"}, nil},
		{"6 cpu utilisation", "viz.line", "SELECT average(cpuCoresUtilization) FROM K8sContainerSample " + where + " FACET containerName TIMESERIES AUTO SINCE 30 minutes ago",
			StatusAuto, []q{
				{"query1", "avg:container.cpu.usage{pod_name:*," + scope + "} by {kube_container_name}", ""},
				{"query2", "avg:container.cpu.limit{pod_name:*," + scope + "} by {kube_container_name}", ""}},
			[]string{"(query1 / query2 * 100)"}, nil},
		{"7 cpu by namespace", "viz.line", "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE clusterName='o11y-lab' FACET namespaceName TIMESERIES AUTO SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:container.cpu.usage{pod_name:*,kube_cluster_name:o11y-lab} by {kube_namespace}", ""}},
			[]string{"(query1 / 1000000000)"}, nil},
		{"8 working set MB", "viz.line", "SELECT average(memoryWorkingSetBytes) / 1e6 AS 'MB' FROM K8sContainerSample " + where + " FACET containerName TIMESERIES AUTO SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:container.memory.working_set{pod_name:*," + scope + "} by {kube_container_name}", ""}},
			[]string{"(query1 / 1000000)"}, []string{"MB"}},
		{"9 memory utilisation", "viz.line", "SELECT average(memoryWorkingSetUtilization) FROM K8sContainerSample " + where + " FACET containerName TIMESERIES AUTO SINCE 30 minutes ago",
			StatusAuto, []q{
				{"query1", "avg:container.memory.working_set{pod_name:*," + scope + "} by {kube_container_name}", ""},
				{"query2", "avg:container.memory.limit{pod_name:*," + scope + "} by {kube_container_name}", ""}},
			[]string{"(query1 / query2 * 100)"}, nil},
		{"10 max restarts by pod", "viz.bar", "SELECT max(restartCount) FROM K8sContainerSample " + where + " FACET podName SINCE 30 minutes ago",
			StatusAutoWarn, []q{{"query1", "max:kubernetes_state.container.restarts{pod_name:*," + scope + "} by {pod_name}", "max"}},
			[]string{"query1"}, nil},
		{"11 limits and requests", "viz.table",
			"SELECT latest(cpuLimitCores) AS 'CPU limit', latest(cpuRequestedCores) AS 'CPU request', latest(memoryLimitBytes) / 1e6 AS 'Mem limit MB', latest(memoryRequestedBytes) / 1e6 AS 'Mem request MB' FROM K8sContainerSample " + where + " FACET containerName SINCE 30 minutes ago",
			StatusAuto, []q{
				{"query1", "avg:kubernetes.cpu.limits{pod_name:*," + scope + "} by {kube_container_name}", "last"},
				{"query2", "avg:kubernetes.cpu.requests{pod_name:*," + scope + "} by {kube_container_name}", "last"},
				{"query3", "avg:kubernetes.memory.limits{pod_name:*," + scope + "} by {kube_container_name}", "last"},
				{"query4", "avg:kubernetes.memory.requests{pod_name:*," + scope + "} by {kube_container_name}", "last"}},
			[]string{"query1", "query2", "(query3 / 1000000)", "(query4 / 1000000)"},
			[]string{"CPU limit", "CPU request", "Mem limit MB", "Mem request MB"}},
		{"12 readiness", "viz.bar", "SELECT average(isReady) AS 'Ready' FROM K8sContainerSample " + where + " FACET containerName SINCE 30 minutes ago",
			StatusAuto, []q{{"query1", "avg:kubernetes_state.container.ready{pod_name:*," + scope + "} by {kube_container_name}", "avg"}},
			[]string{"query1"}, []string{"Ready"}},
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

// uniqueCount(podName) is count_not_null of a metric every container reports,
// so the warning says what is counted; with a FACET it has no formula form.
func TestK8sUniqueCountPods(t *testing.T) {
	r := oneWidget(t, wdg("1", "viz.billboard", "Pods", "SELECT uniqueCount(podName) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' SINCE 30 minutes ago"))
	all := strings.Join(r.Reasons, "\n")
	if r.Status != StatusAutoWarn || !strings.Contains(all, "number of pod_name groups reporting container.cpu.usage (count_not_null)") {
		t.Errorf("status %s: %s", r.Status, all)
	}
	if strings.Contains(all, "Agent heartbeat") {
		t.Errorf("a container count must not mention the Agent heartbeat: %s", all)
	}
	r = oneWidget(t, wdg("2", "viz.table", "Pods per namespace", "SELECT uniqueCount(podName) FROM K8sContainerSample FACET namespaceName SINCE 30 minutes ago"))
	if r.Status != StatusManual || !strings.Contains(strings.Join(r.Reasons, "\n"), "with FACET has no Datadog formula form") {
		t.Errorf("faceted uniqueCount: %s %v", r.Status, r.Reasons)
	}
	// hosts keep the heartbeat form and wording
	r = oneWidget(t, wdg("3", "viz.billboard", "Hosts", "SELECT uniqueCount(hostname) FROM SystemSample WHERE hostname LIKE '%localhost%' SINCE 30 minutes ago"))
	req := requestOf(t, r)
	qb, _ := json.Marshal(req["queries"])
	fb, _ := json.Marshal(req["formulas"])
	if !strings.Contains(string(qb), `"avg:datadog.agent.running{host:*localhost*} by {host}"`) || !strings.Contains(string(fb), `"count_not_null(query1)"`) {
		t.Errorf("hosts: %s %s", qb, fb)
	}
	if all := strings.Join(r.Reasons, "\n"); !strings.Contains(all, "reporting the Agent heartbeat datadog.agent.running (count_not_null); it counts hosts seen") {
		t.Errorf("hosts warning changed: %s", all)
	}
}

// Attributes left out of the catalog on purpose are reported manual with the
// attribute named, not silently dropped.
func TestK8sUnmappedAttributesAreManual(t *testing.T) {
	for _, a := range []string{"status", "reason", "restartCountDelta", "fsUsedBytes", "fsCapacityBytes", "lastTerminatedExitCode"} {
		r := oneWidget(t, wdg("1", "viz.billboard", "W", "SELECT latest("+a+") FROM K8sContainerSample WHERE namespaceName = 'o11y-load' SINCE 30 minutes ago"))
		all := strings.Join(r.Reasons, "\n")
		if r.Status != StatusManual || !strings.Contains(all, `attribute "`+a+`" of K8sContainerSample is not in the mapping catalog`) {
			t.Errorf("%s: status %s, %s", a, r.Status, all)
		}
	}
	r := oneWidget(t, wdg("2", "viz.billboard", "W", "SELECT count(*) FROM K8sContainerSample SINCE 30 minutes ago"))
	if r.Status != StatusManual {
		t.Errorf("count(*) of containers: %s %v", r.Status, r.Reasons)
	}
}

// New Relic's containerImage includes the image tag, Datadog's image_name does
// not: filters and groups on it warn.
func TestK8sContainerImageWarns(t *testing.T) {
	for _, nrql := range []string{
		"SELECT average(cpuUsedCores) FROM K8sContainerSample FACET containerImage SINCE 30 minutes ago",
		"SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE containerImage = 'nginx:1.27-alpine' SINCE 30 minutes ago",
	} {
		r := oneWidget(t, wdg("1", "viz.bar", "W", nrql))
		if r.Status != StatusAutoWarn || !strings.Contains(strings.Join(r.Reasons, "\n"), "warn: containerImage maps to Datadog's image_name tag, which has no tag part") {
			t.Errorf("%s: %s %v", nrql, r.Status, r.Reasons)
		}
	}
	if r := oneWidget(t, wdg("2", "viz.bar", "W", "SELECT average(cpuUsedCores) FROM K8sContainerSample FACET containerName SINCE 30 minutes ago")); strings.Contains(strings.Join(r.Reasons, "\n"), "containerImage") {
		t.Errorf("unexpected image warning: %v", r.Reasons)
	}
}

// Alerts over the same event: the percent-of-limit attributes are a ratio of two
// grouped queries, cpuUsedCores thresholds are scaled to nanocores and the
// result records the scale for validation.
func TestK8sContainerAlerts(t *testing.T) {
	cases := []struct {
		name, nrql string
		critical   float64
		query      string
		status     Status
		scale      float64
	}{
		{"cpu utilisation", "SELECT average(cpuCoresUtilization) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET containerName", 90,
			"avg(last_5m):avg:container.cpu.usage{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} / avg:container.cpu.limit{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} * 100 > 90", StatusAuto, 0},
		{"memory utilisation", "SELECT average(memoryWorkingSetUtilization) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET containerName", 85,
			"avg(last_5m):avg:container.memory.working_set{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} / avg:container.memory.limit{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} * 100 > 85", StatusAuto, 0},
		{"cpu cores are scaled to nanocores", "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET containerName", 0.2,
			"avg(last_5m):avg:container.cpu.usage{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} > 200000000", StatusAuto, 1e9},
		{"restarts", "SELECT max(restartCount) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET podName", 3,
			"max(last_5m):max:kubernetes_state.container.restarts{pod_name:*,kube_namespace:o11y-load} by {pod_name} > 3", StatusAutoWarn, 0},
		{"readiness", "SELECT average(isReady) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET containerName", 0.5,
			"avg(last_5m):avg:kubernetes_state.container.ready{pod_name:*,kube_namespace:o11y-load} by {kube_container_name} > 0.5", StatusAuto, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := tr(t, rule(c.nrql, term("CRITICAL", "ABOVE", c.critical, 300, "ALL")))
			if r.Status != c.status || r.Monitor.Query != c.query || r.ValueScale != c.scale {
				t.Errorf("status %s scale %v query %q\n want %s %v %q\n%v", r.Status, r.ValueScale, r.Monitor.Query, c.status, c.scale, c.query, r.Reasons)
			}
		})
	}
	// a ratio over several buckets rolls each operand up on its own
	r := tr(t, rule("SELECT average(cpuCoresUtilization) FROM K8sContainerSample WHERE namespaceName = 'o11y-load' FACET containerName", term("CRITICAL", "ABOVE", 90, 600, "ALL")))
	if !strings.Contains(r.Monitor.Query, "by {kube_container_name}.rollup(avg, 300) / avg:container.cpu.limit{pod_name:*,kube_namespace:o11y-load} by {kube_container_name}.rollup(avg, 300) * 100 > 90") {
		t.Errorf("bucketed ratio = %q", r.Monitor.Query)
	}
	// uniqueCount and count(*) of containers have no monitor form
	for _, n := range []string{"SELECT uniqueCount(podName) FROM K8sContainerSample", "SELECT count(*) FROM K8sContainerSample"} {
		if r := tr(t, rule(n)); r.Status != StatusManual {
			t.Errorf("%s: %s", n, r.Status)
		}
	}
	// a disk percent (divide: 100) records its scale too: the 0-1 fraction is 0.01 of New Relic's value
	if r := tr(t, rule("SELECT max(diskUsedPercent) FROM StorageSample FACET hostname", term("CRITICAL", "ABOVE", 95, 300, "ALL"))); r.ValueScale != 0.01 {
		t.Errorf("disk scale = %v", r.ValueScale)
	}
}
