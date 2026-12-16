package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"o11y-migrate/internal/datadog"
	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

// These tests translate real K8sContainerSample NRQL with the default catalog and
// validate the result against fakes whose Datadog side EVALUATES the formula the
// translator wrote (nanocores / 1e9, usage / limit * 100, ...). A scaling that
// the translation forgot therefore shows up as a difference, not as a pass.

// evalFormula evaluates a Datadog formula over named values: numbers, names,
// + - * / and parentheses.
func evalFormula(t *testing.T, f string, vals map[string]float64) float64 {
	t.Helper()
	toks := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*|[0-9]+(?:\.[0-9]+)?|[-+*/()]`).FindAllString(f, -1)
	pos := 0
	peek := func() string {
		if pos < len(toks) {
			return toks[pos]
		}
		return ""
	}
	var expr func() float64
	atom := func() float64 {
		tok := peek()
		pos++
		switch {
		case tok == "(":
			v := expr()
			pos++ // ")"
			return v
		case unicode.IsLetter(rune(tok[0])):
			v, ok := vals[tok]
			if !ok {
				t.Fatalf("formula %q uses unknown query %q", f, tok)
			}
			return v
		}
		v, err := strconv.ParseFloat(tok, 64)
		if err != nil {
			t.Fatalf("formula %q: bad token %q", f, tok)
		}
		return v
	}
	term := func() float64 {
		v := atom()
		for peek() == "*" || peek() == "/" {
			op := peek()
			pos++
			r := atom()
			if op == "*" {
				v *= r
			} else {
				v /= r
			}
		}
		return v
	}
	expr = func() float64 {
		v := term()
		for peek() == "+" || peek() == "-" {
			op := peek()
			pos++
			r := term()
			if op == "+" {
				v += r
			} else {
				v -= r
			}
		}
		return v
	}
	return expr()
}

var reMetricOf = regexp.MustCompile(`^[a-z]+:([A-Za-z0-9_.]+)\{`)

// k8sDD answers a scalar request from raw per-group metric values (Datadog's
// units): data[metric][group index]. The group tag is read from the first query.
func k8sDD(t *testing.T, tag string, groups []string, data map[string][]float64) *fakeDD {
	return &fakeDD{scalarFn: func(qs, fs []any) *datadog.Scalar {
		names := make([]string, len(qs))
		metrics := make([]string, len(qs))
		for i, q := range qs {
			m := q.(map[string]any)
			names[i] = m["name"].(string)
			sub := reMetricOf.FindStringSubmatch(m["query"].(string))
			if sub == nil {
				t.Fatalf("cannot read the metric of %v", m["query"])
			}
			metrics[i] = sub[1]
		}
		var cols []datadog.ScalarColumn
		if tag != "" {
			cols = append(cols, groupCol(tag, groups...))
		}
		for _, f := range fs {
			formula := f.(map[string]any)["formula"].(string)
			vals := make([]float64, len(groups))
			for gi := range groups {
				env := map[string]float64{}
				for i, n := range names {
					env[n] = data[metrics[i]][gi]
				}
				vals[gi] = evalFormula(t, formula, env)
			}
			cols = append(cols, numCol("f", vals...))
		}
		return scalarOf(cols...)
	}}
}

func k8sWidget(t *testing.T, viz, nrql string) []tdd.DashboardResult {
	t.Helper()
	d := model.Dashboard{GUID: "G", Name: "D", Pages: []model.Page{{GUID: "P", Name: "P", Widgets: []model.Widget{{
		ID: "1", Title: "W", Visualization: viz,
		Layout:  model.Layout{Column: 1, Row: 1, Width: 4, Height: 3},
		Queries: []model.Query{{AccountIDs: []int64{1}, NRQL: nrql}},
	}}}}}
	r := tdd.TranslateDashboard(d, mapping.MustDefault())
	if w := r.Pages[0].Widgets[0]; w.Status != tdd.StatusAuto && w.Status != tdd.StatusAutoWarn {
		t.Fatalf("%s: status %s: %v", nrql, w.Status, w.Reasons)
	}
	return []tdd.DashboardResult{r}
}

// withFormula rewrites a formula of the first widget's definition.
func withFormula(t *testing.T, dash []tdd.DashboardResult, old, repl string) []tdd.DashboardResult {
	t.Helper()
	w := &dash[0].Pages[0].Widgets[0]
	b, err := json.Marshal(w.Definition)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"formula":"`+old+`"`) {
		t.Fatalf("definition has no formula %q: %s", old, b)
	}
	var def map[string]any
	if err := json.Unmarshal([]byte(strings.Replace(string(b), `"formula":"`+old+`"`, `"formula":"`+repl+`"`, 1)), &def); err != nil {
		t.Fatal(err)
	}
	w.Definition = def
	return dash
}

const k8sWhere = "WHERE clusterName = 'o11y-lab' AND namespaceName = 'o11y-load'"

func runK8s(t *testing.T, dash []tdd.DashboardResult, nr *fakeNR, dd *fakeDD) Item {
	t.Helper()
	items, err := Run(context.Background(), nil, dash, nr, dd, fixedOpts())
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	return items[0]
}

// cpuUsedCores: Datadog's nanocores are divided by 1e9 in the formula, so the
// per-container values match New Relic's cores; the unscaled request does not.
func TestK8sCpuCoresScaleCompares(t *testing.T) {
	nrql := "SELECT average(cpuUsedCores) FROM K8sContainerSample " + k8sWhere + " FACET containerName SINCE 30 minutes ago"
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("crasher", map[string]any{"c0": 0.25}),
		nrFacetRow("mem-holder", map[string]any{"c0": 0.012}),
	}}
	dd := k8sDD(t, "kube_container_name", []string{"crasher", "mem-holder"}, map[string][]float64{"container.cpu.usage": {2.5e8, 1.2e7}})
	it := runK8s(t, k8sWidget(t, "viz.bar", nrql), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 2 {
		t.Fatalf("verdict %s: %+v", it.Verdict, it.Series)
	}
	if s := series(it, "kube_container_name=crasher", "average(cpuUsedCores)"); s == nil || *s.NR != 0.25 || *s.DD != 0.25 {
		t.Errorf("crasher = %+v", s)
	}
	if f := dd.scalarCalls[0][1][0].(map[string]any)["formula"]; f != "(query1 / 1000000000)" {
		t.Errorf("formula = %v", f)
	}
	// the same widget without the scaling is caught
	bad := withFormula(t, k8sWidget(t, "viz.bar", nrql), "(query1 / 1000000000)", "query1")
	if it := runK8s(t, bad, nr, dd); it.Verdict != VerdictDifferent {
		t.Errorf("unscaled nanocores: %s %+v", it.Verdict, it.Series)
	}
}

// cpuCoresUtilization and memoryWorkingSetUtilization are usage / limit * 100:
// both operands are queried and the Datadog side computes the percentage.
func TestK8sUtilisationRatioCompares(t *testing.T) {
	data := map[string][]float64{
		"container.cpu.usage":          {2.5e8, 1e7},
		"container.cpu.limit":          {2.5e8, 2.5e8},
		"container.memory.working_set": {1.579e8, 9e7},
		"container.memory.limit":       {2.68e8, 1e9},
	}
	groups := []string{"crasher", "mem-holder"}
	cases := []struct {
		attr    string
		nr      [2]float64
		formula string
	}{
		{"cpuCoresUtilization", [2]float64{100, 4}, "(query1 / query2 * 100)"},
		{"memoryWorkingSetUtilization", [2]float64{58.9, 9}, "(query1 / query2 * 100)"},
	}
	for _, c := range cases {
		t.Run(c.attr, func(t *testing.T) {
			nrql := "SELECT average(" + c.attr + ") FROM K8sContainerSample " + k8sWhere + " FACET containerName TIMESERIES AUTO SINCE 30 minutes ago"
			nr := &fakeNR{rows: []map[string]any{
				nrFacetRow("crasher", map[string]any{"c0": c.nr[0]}),
				nrFacetRow("mem-holder", map[string]any{"c0": c.nr[1]}),
			}}
			dd := k8sDD(t, "kube_container_name", groups, data)
			it := runK8s(t, k8sWidget(t, "viz.line", nrql), nr, dd)
			if it.Verdict != VerdictMatch || len(it.Series) != 2 {
				t.Fatalf("verdict %s: %+v", it.Verdict, it.Series)
			}
			qs, fs := dd.scalarCalls[0][0], dd.scalarCalls[0][1]
			if len(qs) != 2 || fs[0].(map[string]any)["formula"] != c.formula {
				t.Errorf("request = %v / %v", qs, fs)
			}
			if s := series(it, "kube_container_name=crasher", "average("+c.attr+")"); s == nil || *s.DD != c.nr[0] && s.Verdict != VerdictMatch {
				t.Errorf("crasher = %+v", s)
			}
		})
	}
	// a wrong percentage (a fraction instead of x100) is caught
	nrql := "SELECT average(cpuCoresUtilization) FROM K8sContainerSample " + k8sWhere + " FACET containerName SINCE 30 minutes ago"
	nr := &fakeNR{rows: []map[string]any{nrFacetRow("crasher", map[string]any{"c0": 100.0})}}
	bad := withFormula(t, k8sWidget(t, "viz.bar", nrql), "(query1 / query2 * 100)", "(query1 / query2)")
	if it := runK8s(t, bad, nr, k8sDD(t, "kube_container_name", groups, data)); it.Verdict == VerdictMatch {
		t.Errorf("a ratio without x100 must not match: %+v", it.Series)
	}
}

// uniqueCount(podName) has no New Relic facet but the Datadog query is grouped
// by pod_name: the groups with a value are counted and compared with New
// Relic's single number.
func TestK8sUniqueCountPodsCompares(t *testing.T) {
	nrql := "SELECT uniqueCount(podName) FROM K8sContainerSample " + k8sWhere + " SINCE 30 minutes ago"
	pods := []string{"crasher-5d8f6b7c9-x2x4z", "mem-holder-7c9d-abcde", "burner-6b8-qwert"}
	data := map[string][]float64{"container.cpu.usage": {1, 2, 3}}
	dd := k8sDD(t, "pod_name", pods, data)
	it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), &fakeNR{rows: []map[string]any{{"c0": 3.0}}}, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 1 || *it.Series[0].DD != 3 || it.Series[0].Kind != kindCount {
		t.Fatalf("verdict %s: %+v (%s)", it.Verdict, it.Series, it.Detail)
	}
	// the request stays grouped by pod_name and asks for one value per pod
	q := dd.scalarCalls[0][0][0].(map[string]any)["query"].(string)
	f := dd.scalarCalls[0][1][0].(map[string]any)["formula"]
	if !strings.HasSuffix(q, "by {pod_name}") || f != "query1" {
		t.Errorf("request = %s / %v", q, f)
	}
	if len(it.Checks) == 0 || !strings.Contains(strings.Join(it.Checks, ";"), "count_not_null") {
		t.Errorf("checks = %v", it.Checks)
	}
	// a pod count far from New Relic's is different; a pod without a value is not counted
	if it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), &fakeNR{rows: []map[string]any{{"c0": 12.0}}}, k8sDD(t, "pod_name", pods, data)); it.Verdict != VerdictDifferent {
		t.Errorf("12 vs 3 pods: %s %+v", it.Verdict, it.Series)
	}
	noValue := &fakeDD{scalar: scalarOf(groupCol("pod_name", pods...), datadog.ScalarColumn{Name: "f", Type: "number", Values: []any{1.0, nil, 3.0}})}
	if it := runK8s(t, k8sWidget(t, "viz.billboard", nrql), &fakeNR{rows: []map[string]any{{"c0": 2.0}}}, noValue); it.Verdict != VerdictMatch || *it.Series[0].DD != 2 {
		t.Errorf("null series not skipped: %s %+v", it.Verdict, it.Series)
	}
}

// New Relic's podName and Datadog's pod_name hold the same string; hyphens and
// case go through the same normalisation on both sides, so the groups join.
func TestK8sGroupKeysJoin(t *testing.T) {
	nrql := "SELECT average(cpuUsedCores) FROM K8sContainerSample " + k8sWhere + " FACET podName TIMESERIES AUTO SINCE 30 minutes ago"
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("crasher-5d8f6b7c9-x2x4z", map[string]any{"c0": 0.25}),
		nrFacetRow("mem-holder-7c9d-abcde", map[string]any{"c0": 0.01}),
	}}
	dd := k8sDD(t, "pod_name", []string{"mem-holder-7c9d-abcde", "crasher-5d8f6b7c9-x2x4z"}, map[string][]float64{"container.cpu.usage": {1e7, 2.5e8}})
	it := runK8s(t, k8sWidget(t, "viz.line", nrql), nr, dd)
	if it.Verdict != VerdictMatch || len(it.Series) != 2 {
		t.Fatalf("verdict %s: %+v", it.Verdict, it.Series)
	}
	for _, s := range it.Series {
		if s.NR == nil || s.DD == nil {
			t.Errorf("group not joined: %+v", s)
		}
	}
}

// max() runs with the max aggregator and latest() with last, as in the widget;
// a cumulative counter has no unit conversion.
func TestK8sMaxAndLatestRestarts(t *testing.T) {
	data := map[string][]float64{"kubernetes_state.container.restarts": {20}}
	nrMax := &fakeNR{rows: []map[string]any{nrFacetRow("crasher-5d8f6b7c9-x2x4z", map[string]any{"c0": 20.0})}}
	dd := k8sDD(t, "pod_name", []string{"crasher-5d8f6b7c9-x2x4z"}, data)
	it := runK8s(t, k8sWidget(t, "viz.bar", "SELECT max(restartCount) FROM K8sContainerSample "+k8sWhere+" FACET podName SINCE 30 minutes ago"), nrMax, dd)
	if it.Verdict != VerdictMatch {
		t.Fatalf("max: %s %+v", it.Verdict, it.Series)
	}
	if q := dd.scalarCalls[0][0][0].(map[string]any); q["aggregator"] != "max" || !strings.HasPrefix(q["query"].(string), "max:kubernetes_state.container.restarts{pod_name:*,") {
		t.Errorf("max query = %v", q)
	}

	nrLatest := &fakeNR{rows: []map[string]any{{"c0": 20.0}}}
	dd = k8sDD(t, "", []string{"x"}, data)
	nrql := "SELECT latest(restartCount) FROM K8sContainerSample " + k8sWhere + " AND containerName = 'crasher' SINCE 30 minutes ago"
	it = runK8s(t, k8sWidget(t, "viz.billboard", nrql), nrLatest, dd)
	if it.Verdict != VerdictMatch {
		t.Fatalf("latest: %s %+v", it.Verdict, it.Series)
	}
	if q := dd.scalarCalls[0][0][0].(map[string]any); q["aggregator"] != "last" {
		t.Errorf("latest query = %v", q)
	}
}

// The group values of a containerImage facet cannot line up (New Relic keeps the
// image tag): the translation warning explains the unmatched groups.
func TestK8sContainerImageGroupsAreExplained(t *testing.T) {
	nrql := "SELECT average(cpuUsedCores) FROM K8sContainerSample " + k8sWhere + " FACET containerImage SINCE 30 minutes ago"
	dash := k8sWidget(t, "viz.bar", nrql)
	nr := &fakeNR{rows: []map[string]any{nrFacetRow("nginx:1.27-alpine", map[string]any{"c0": 0.01})}}
	dd := k8sDD(t, "image_name", []string{"nginx"}, map[string][]float64{"container.cpu.usage": {1e7}})
	it := runK8s(t, dash, nr, dd)
	if it.Verdict != VerdictExplained || len(it.Series) != 2 {
		t.Fatalf("verdict %s: %+v", it.Verdict, it.Series)
	}
	for _, s := range it.Series {
		if s.Verdict != VerdictExplained || !strings.Contains(s.Note, "containerImage includes the image tag") {
			t.Errorf("series %+v", s)
		}
	}
}

// An alert on cpuUsedCores: the monitor query is in nanocores (the threshold is
// scaled), so validation divides the Datadog value by the result's ValueScale
// before comparing it with New Relic's cores.
func TestK8sAlertCpuScaleCompares(t *testing.T) {
	rule := model.AlertRule{ID: "1", PolicyID: "p", Name: "cpu", Enabled: true, Type: "STATIC", AggregationWindow: 300,
		NRQL:  "SELECT average(cpuUsedCores) FROM K8sContainerSample WHERE namespaceName = 'o11y-load'",
		Terms: []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: 0.2, ThresholdDuration: 300, ThresholdOccurrences: "ALL"}}}
	res := tdd.TranslateRule(rule, model.AlertPolicy{ID: "p", Name: "P"}, nil, mapping.MustDefault())
	if res.ValueScale != 1e9 || !strings.Contains(res.Monitor.Query, "> 200000000") {
		t.Fatalf("translation: scale %v, query %q", res.ValueScale, res.Monitor.Query)
	}
	nr := &fakeNR{rows: []map[string]any{{"average.cpuUsedCores": 0.25}}}
	dd := &fakeDD{series: []datadog.Series{{Points: []float64{2.4e8, 2.5e8, 2.6e8}}}}
	items, err := Run(context.Background(), []tdd.Result{res}, nil, nr, dd, fixedOpts())
	if err != nil || items[0].Verdict != VerdictMatch || fmt.Sprintf("%.3f", *items[0].DD) != "0.250" {
		t.Fatalf("scaled alert: %+v %v", items, err)
	}
	// without the recorded scale the nanocores would be compared with cores
	res.ValueScale = 0
	items, _ = Run(context.Background(), []tdd.Result{res}, nil, nr, dd, fixedOpts())
	if items[0].Verdict != VerdictDifferent {
		t.Errorf("unscaled alert: %+v", items[0])
	}
	// a disk percent keeps working: the Agent reports a 0-1 fraction, New Relic 0-100
	disk := model.AlertRule{ID: "2", PolicyID: "p", Name: "disk", Enabled: true, Type: "STATIC", AggregationWindow: 300,
		NRQL:  "SELECT average(diskUsedPercent) FROM StorageSample WHERE hostname = 'h1'",
		Terms: []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: 95, ThresholdDuration: 300, ThresholdOccurrences: "ALL"}}}
	dres := tdd.TranslateRule(disk, model.AlertPolicy{ID: "p", Name: "P"}, nil, mapping.MustDefault())
	items, _ = Run(context.Background(), []tdd.Result{dres}, nil, &fakeNR{rows: []map[string]any{{"average.diskUsedPercent": 61.0}}},
		&fakeDD{series: []datadog.Series{{Points: []float64{0.61}}}}, fixedOpts())
	if items[0].Verdict != VerdictMatch {
		t.Errorf("disk alert: %+v", items[0])
	}
}
