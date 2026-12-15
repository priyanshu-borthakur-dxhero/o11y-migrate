package validate

import (
	"context"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/datadog"
	tdd "o11y-migrate/internal/translate/datadog"
)

var (
	winFrom = time.Date(2026, 12, 15, 11, 36, 0, 0, time.UTC)
	winTo   = time.Date(2026, 12, 15, 11, 51, 0, 0, time.UTC)
)

func fixedOpts() Options { return Options{From: winFrom, To: winTo} }

// groupCol is a scalar group column: every value is a one-element list, as the
// Datadog endpoint answers.
func groupCol(name string, vals ...string) datadog.ScalarColumn {
	c := datadog.ScalarColumn{Name: name, Type: "group"}
	for _, v := range vals {
		c.Values = append(c.Values, []any{v})
	}
	return c
}

func numCol(name string, vals ...float64) datadog.ScalarColumn {
	c := datadog.ScalarColumn{Name: name, Type: "number"}
	for _, v := range vals {
		c.Values = append(c.Values, v)
	}
	return c
}

func scalarOf(cols ...datadog.ScalarColumn) *datadog.Scalar { return &datadog.Scalar{Columns: cols} }

func metricQ(name, q string) map[string]any {
	return map[string]any{"data_source": "metrics", "name": name, "query": q}
}

func formulaDef(typ string, queries []any, formulas []any) map[string]any {
	return map[string]any{"type": typ, "requests": []any{map[string]any{"queries": queries, "formulas": formulas}}}
}

func widgetsOf(nrqls []string, def map[string]any, reasons ...string) []tdd.DashboardResult {
	return []tdd.DashboardResult{{Name: "D", Pages: []tdd.PageResult{{PageName: "P", Widgets: []tdd.WidgetResult{
		{Title: "W", Status: tdd.StatusAutoWarn, NRQL: nrqls, Definition: def, Reasons: reasons},
	}}}}}
}

func series(it Item, key, col string) *SeriesResult {
	for i := range it.Series {
		if it.Series[i].Key == key && it.Series[i].Column == col {
			return &it.Series[i]
		}
	}
	return nil
}

func nrFacetRow(facet any, kv map[string]any) map[string]any {
	row := map[string]any{"facet": facet}
	for k, v := range kv {
		row[k] = v
	}
	return row
}

const svcFilter = "service IN (api-gateway,order-service)"

func TestFacetedTimeseriesRate(t *testing.T) {
	nrql := "SELECT rate(count(apm.service.transaction.duration), 1 minute) FROM Metric WHERE appName IN ('api-gateway', 'order-service') AND transactionType = 'Web' FACET appName TIMESERIES AUTO SINCE 3 hours ago"
	def := formulaDef("timeseries",
		[]any{metricQ("query1", "sum:trace.servlet.request.hits{"+svcFilter+"} by {service}.as_rate()")},
		[]any{map[string]any{"formula": "(query1 * 60)"}})
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"appName": "api-gateway", "c0": 1996.0}),
		nrFacetRow("order-service", map[string]any{"appName": "order-service", "c0": 1381.0}),
	}}
	dd := &fakeDD{scalar: scalarOf(groupCol("service", "order-service", "api-gateway"), numCol("(query1 * 60)", 1300, 2016))}
	items, err := Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	it := items[0]
	if len(it.Series) != 2 {
		t.Fatalf("series = %+v", it.Series)
	}
	a := series(it, "service=api-gateway", "rate(count(transaction.duration))")
	o := series(it, "service=order-service", "rate(count(transaction.duration))")
	if a == nil || o == nil || a.Kind != kindRate {
		t.Fatalf("series = %+v", it.Series)
	}
	if a.Verdict != VerdictMatch || *a.NR != 1996 || *a.DD != 2016 {
		t.Errorf("api-gateway: %+v", a)
	}
	if o.Verdict != VerdictClose { // 1381 vs 1300: 5.9% of the larger value, inside 1.5 x 5%
		t.Errorf("order-service verdict %s", o.Verdict)
	}
	if it.Verdict != o.Verdict {
		t.Errorf("widget verdict %s, worst series %s", it.Verdict, o.Verdict)
	}

	// the Datadog request: the window, an explicit aggregator, the formula as is
	if !dd.from.Equal(winFrom) || !dd.to.Equal(winTo) {
		t.Errorf("datadog window %v - %v", dd.from, dd.to)
	}
	q := dd.scalarCalls[0][0][0].(map[string]any)
	if q["aggregator"] != "avg" || !strings.Contains(q["query"].(string), "by {service}.as_rate()") {
		t.Errorf("scalar query = %v", q)
	}
	// the New Relic query: one value per facet over the fixed window
	got := nr.asked[0]
	for _, want := range []string{"AS 'c0'", "FACET appName", "LIMIT MAX", "SINCE 1797334560000 UNTIL 1797335460000"} {
		if !strings.Contains(got, want) {
			t.Errorf("nrql %q lacks %q", got, want)
		}
	}
	for _, bad := range []string{"TIMESERIES", "3 hours ago", "COMPARE"} {
		if strings.Contains(got, bad) {
			t.Errorf("nrql %q still has %q", got, bad)
		}
	}
}

func TestMultiColumnPercentileTable(t *testing.T) {
	nrql := "SELECT percentile(duration, 50, 95, 99) FROM Transaction WHERE appName IN ('api-gateway', 'order-service') FACET appName"
	var qs []any
	var fs []any
	for i, p := range []string{"p50", "p95", "p99"} {
		q := metricQ("query"+string(rune('1'+i)), p+":trace.servlet.request{"+svcFilter+"} by {service}")
		q["aggregator"] = "percentile"
		qs = append(qs, q)
		fs = append(fs, map[string]any{"formula": "query" + string(rune('1'+i)), "alias": p})
	}
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"c0": map[string]any{"50": 0.020, "95": 0.1445, "99": 0.3672}}),
		nrFacetRow("order-service", map[string]any{"c0": map[string]any{"50": 0.0644, "95": 0.1445, "99": 0.4453}}),
	}}
	dd := &fakeDD{scalar: scalarOf(groupCol("service", "api-gateway", "order-service"),
		numCol("p50", 0.0201, 0.0623), numCol("p95", 0.144, 0.1462), numCol("p99", 0.3484, 0.60))}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, formulaDef("query_table", qs, fs)), nr, dd, fixedOpts())
	it := items[0]
	if len(it.Series) != 6 {
		t.Fatalf("series = %+v", it.Series)
	}
	if s := series(it, "service=order-service", "p99"); s == nil || s.Verdict != VerdictDifferent || s.Kind != kindPercentile {
		t.Errorf("order-service p99 = %+v", s)
	}
	if s := series(it, "service=api-gateway", "p99"); s == nil || s.Verdict != VerdictMatch { // 5.1% of 0.3672
		t.Errorf("api-gateway p99 = %+v", s)
	}
	if s := series(it, "service=order-service", "p50"); s == nil || s.Verdict != VerdictMatch {
		t.Errorf("order-service p50 = %+v", s)
	}
	if it.Verdict != VerdictDifferent || !Partial(items) {
		t.Errorf("widget verdict = %s", it.Verdict)
	}
	// the query already carried the percentile aggregator: untouched
	if a := dd.scalarCalls[0][0][1].(map[string]any)["aggregator"]; a != "percentile" {
		t.Errorf("aggregator = %v", a)
	}
	// every percentile is its own column of the one New Relic query
	if len(nr.asked) != 1 || !strings.Contains(nr.asked[0], "percentile(duration, 50, 95, 99) AS 'c0'") {
		t.Errorf("nrql = %v", nr.asked)
	}
}

func TestPercentageFormulaInPoints(t *testing.T) {
	nrql := "SELECT percentage(count(*), WHERE http.statusCode >= 400) FROM Span WHERE entity.name IN ('api-gateway', 'order-service') AND span.kind = 'client' FACET entity.name TIMESERIES AUTO"
	def := formulaDef("timeseries",
		[]any{
			metricQ("query1", "sum:trace.http.request.errors{"+svcFilter+"} by {service}.as_count()"),
			metricQ("query2", "sum:trace.http.request.hits{"+svcFilter+"} by {service}.as_count()"),
		},
		[]any{map[string]any{"formula": "(query1 / query2 * 100)"}})
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"c0": 2.72}),
		nrFacetRow("order-service", map[string]any{"c0": 0.65}),
	}}
	dd := &fakeDD{scalar: scalarOf(groupCol("service", "api-gateway", "order-service"), numCol("f", 2.60, 4.0))}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	it := items[0]
	a := series(it, "service=api-gateway", "percentage")
	o := series(it, "service=order-service", "percentage")
	if a == nil || o == nil {
		t.Fatalf("series = %+v", it.Series)
	}
	// 2.72 -> 2.60 is 4.4% relative but only 0.12 points: percentages are judged in points
	if a.Verdict != VerdictMatch || a.DiffUnit != "points" || *a.Diff > -0.11 || *a.Diff < -0.13 {
		t.Errorf("api-gateway: %+v diff=%v", a, *a.Diff)
	}
	if o.Verdict != VerdictDifferent {
		t.Errorf("order-service: %+v", o)
	}
	// both aggregators are sums of counts
	for _, q := range dd.scalarCalls[0][0] {
		if q.(map[string]any)["aggregator"] != "sum" {
			t.Errorf("query = %v", q)
		}
	}
}

func TestExternalHostDimensionDropped(t *testing.T) {
	nrql := "SELECT rate(count(apm.service.external.host.duration), 1 minute) FROM Metric WHERE appName IN ('api-gateway', 'order-service') FACET appName, external.host TIMESERIES AUTO"
	def := formulaDef("timeseries",
		[]any{metricQ("query1", "sum:trace.http.request.hits{"+svcFilter+"} by {service,peer.service}.as_rate()")},
		[]any{map[string]any{"formula": "(query1 * 60)"}})
	nr := &fakeNR{byQuery: func(q string) []map[string]any {
		if strings.Contains(q, ", external.host") {
			t.Errorf("external.host must be dropped from the New Relic facets: %s", q)
		}
		return []map[string]any{
			nrFacetRow("api-gateway", map[string]any{"c0": 2476.4}),
			nrFacetRow("order-service", map[string]any{"c0": 2516.3}),
		}
	}}
	dd := &fakeDD{scalarFn: func(qs, fs []any) *datadog.Scalar {
		if q := qs[0].(map[string]any)["query"].(string); strings.Contains(q, "peer.service") || !strings.Contains(q, "by {service}.as_rate()") {
			t.Errorf("peer.service must be dropped from the Datadog group-by: %s", q)
		}
		return scalarOf(groupCol("service", "api-gateway", "order-service"), numCol("f", 2501.2, 2537.2))
	}}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	it := items[0]
	if it.Verdict != VerdictMatch || len(it.Series) != 2 {
		t.Fatalf("item = %+v", it)
	}
	if series(it, "service=api-gateway", "rate(count(host.duration))") == nil {
		t.Errorf("series = %+v", it.Series)
	}
	found := false
	for _, c := range it.Checks {
		found = found || (strings.Contains(c, "compared per service") && strings.Contains(c, "peer.service values differ by design"))
	}
	if !found {
		t.Errorf("checks = %v", it.Checks)
	}
}

func TestExplainedVerdicts(t *testing.T) {
	errWarn := "error definitions differ: Datadog's tracer marks only HTTP 5xx as errors by default (DD_TRACE_HTTP_SERVER_ERROR_STATUSES=400-599 adds 4xx), while New Relic also counts what the agent flagged"
	nrql := "SELECT count(apm.service.error.count) FROM Metric WHERE appName IN ('api-gateway', 'order-service') FACET appName TIMESERIES AUTO"
	def := formulaDef("timeseries",
		[]any{metricQ("query1", "sum:trace.servlet.request.errors{"+svcFilter+"} by {service}.as_count()")},
		[]any{map[string]any{"formula": "query1"}})
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"c0": 459.0}),
		nrFacetRow("order-service", map[string]any{"c0": 232.0}),
	}}
	// Datadog has no error series at all
	dd := &fakeDD{scalar: scalarOf()}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def, "warn: "+errWarn), nr, dd, fixedOpts())
	it := items[0]
	if it.Verdict != VerdictExplained || Partial(items) {
		t.Fatalf("explained item = %+v", it)
	}
	if !strings.Contains(it.Detail, "error definitions differ") || !strings.Contains(it.Series[0].Note, "error definition") {
		t.Errorf("detail = %q note = %q", it.Detail, it.Series[0].Note)
	}
	// without the warning the same numbers differ
	items, _ = Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	if items[0].Verdict != VerdictDifferent || !Partial(items) {
		t.Fatalf("unexplained = %s", items[0].Verdict)
	}
	// an unrelated warning explains nothing
	items, _ = Run(context.Background(), nil, widgetsOf([]string{nrql}, def, "warn: Datadog times outbound HTTP calls from connect/request-body send"), nr, dd, fixedOpts())
	if items[0].Verdict != VerdictDifferent {
		t.Fatalf("wrong warning explained the difference: %s", items[0].Verdict)
	}

	// timing warning: explains durations only where Datadog is higher
	timing := "warn: Datadog times outbound HTTP calls from connect/request-body send; New Relic's HttpURLConnection timing starts at getResponseCode"
	nrql = "SELECT average(apm.service.external.host.duration) FROM Metric WHERE appName IN ('api-gateway', 'order-service') FACET appName, external.host TIMESERIES AUTO"
	def = formulaDef("timeseries",
		[]any{metricQ("query1", "avg:trace.http.request{"+svcFilter+"} by {service,peer.service}")},
		[]any{map[string]any{"formula": "query1"}})
	nr = &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"c0": 0.0395}),
		nrFacetRow("order-service", map[string]any{"c0": 0.0162}),
	}}
	run := func(a, o float64) Item {
		dd := &fakeDD{scalarFn: func(qs, _ []any) *datadog.Scalar {
			return scalarOf(groupCol("service", "api-gateway", "order-service"), numCol("f", a, o))
		}}
		items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def, timing), nr, dd, fixedOpts())
		return items[0]
	}
	if it := run(0.0398, 0.0187); it.Verdict != VerdictExplained || series(it, "service=order-service", "average(host.duration)").Verdict != VerdictExplained {
		t.Errorf("Datadog higher: %+v", it)
	}
	if it := run(0.0398, 0.0120); it.Verdict != VerdictDifferent {
		t.Errorf("Datadog lower must not be explained by the timing warning: %+v", it.Verdict)
	}
}

func TestMissingGroupIsNoData(t *testing.T) {
	nrql := "SELECT average(duration) FROM Transaction WHERE appName IN ('api-gateway', 'order-service') FACET appName"
	def := formulaDef("query_table",
		[]any{metricQ("query1", "avg:trace.servlet.request{"+svcFilter+"} by {service}")},
		[]any{map[string]any{"formula": "query1"}})
	nr := &fakeNR{rows: []map[string]any{
		nrFacetRow("api-gateway", map[string]any{"c0": 0.05}),
		nrFacetRow("order-service", map[string]any{"c0": 0.07}),
	}}
	dd := &fakeDD{scalar: scalarOf(groupCol("service", "api-gateway"), numCol("f", 0.05))}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	it := items[0]
	if it.Verdict != VerdictNoData || series(it, "service=order-service", "average(duration)").Verdict != VerdictNoData {
		t.Fatalf("item = %+v", it)
	}
	// the widget's own query is compared as it is: no hidden rewrite of avg: into sum / hits
	qs := dd.scalarCalls[0][0]
	if len(qs) != 1 || qs[0].(map[string]any)["query"] != "avg:trace.servlet.request{"+svcFilter+"} by {service}" || qs[0].(map[string]any)["aggregator"] != "avg" {
		t.Errorf("queries = %v", qs)
	}
	if f := dd.scalarCalls[0][1][0].(map[string]any)["formula"]; f != "query1" {
		t.Errorf("formula = %v", f)
	}
}

// The request-weighted mean the translator emits (sum of durations / hits) is
// sent as the widget has it, both queries summed over the window.
func TestWeightedMeanFormulaIsComparedAsIs(t *testing.T) {
	nrql := "SELECT average(duration) FROM Transaction WHERE appName IN ('api-gateway') FACET appName"
	def := formulaDef("query_table",
		[]any{
			metricQ("query1", "sum:trace.servlet.request{"+svcFilter+"} by {service}"),
			metricQ("query2", "sum:trace.servlet.request.hits{"+svcFilter+"} by {service}.as_count()"),
		},
		[]any{map[string]any{"formula": "(query1 / query2)"}})
	nr := &fakeNR{rows: []map[string]any{nrFacetRow("api-gateway", map[string]any{"c0": 0.05})}}
	dd := &fakeDD{scalar: scalarOf(groupCol("service", "api-gateway"), numCol("f", 0.05))}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def), nr, dd, fixedOpts())
	if items[0].Verdict != VerdictMatch {
		t.Fatalf("item = %+v", items[0])
	}
	qs := dd.scalarCalls[0][0]
	if len(qs) != 2 || qs[0].(map[string]any)["aggregator"] != "sum" || qs[1].(map[string]any)["aggregator"] != "sum" {
		t.Errorf("queries = %v", qs)
	}
	if f := dd.scalarCalls[0][1][0].(map[string]any)["formula"]; f != "(query1 / query2)" {
		t.Errorf("formula = %v", f)
	}
}

func TestShapeMismatchIsNotCompared(t *testing.T) {
	// the Datadog query groups by service, the New Relic one has no FACET
	def := formulaDef("query_value",
		[]any{metricQ("query1", "sum:trace.x.hits{*} by {service}.as_count()")},
		[]any{map[string]any{"formula": "query1"}})
	items, _ := Run(context.Background(), nil, widgetsOf([]string{"SELECT count(*) FROM Transaction"}, def), &fakeNR{}, &fakeDD{}, fixedOpts())
	if items[0].Verdict != VerdictValid || !strings.Contains(items[0].Detail, "not compared") {
		t.Fatalf("item = %+v", items[0])
	}
	// dashboard variables cannot be run on New Relic
	items, _ = Run(context.Background(), nil, widgetsOf([]string{"SELECT count(*) FROM Transaction WHERE appName = {{app}}"}, def), &fakeNR{}, &fakeDD{}, fixedOpts())
	if items[0].Verdict != VerdictValid {
		t.Fatalf("variables: %+v", items[0])
	}
}

func TestParseScalarGroups(t *testing.T) {
	// two tags, two rows with the same first tag: both rows survive
	rows, err := parseScalar(scalarOf(groupCol("service", "a", "a"), groupCol("peer.service", "x", "y"), numCol("f", 1, 2)), 2)
	if err != nil || len(rows) != 2 || rows[0].Group[1] != "x" || rows[1].Group[1] != "y" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	// a multi-valued tag is joined, not cut to its first value
	multi := datadog.ScalarColumn{Name: "env", Type: "group", Values: []any{[]any{"prod", "eu"}, []any{"prod", "us"}}}
	rows, err = parseScalar(scalarOf(multi, numCol("f", 1, 2)), 1)
	if err != nil || len(rows) != 2 || rows[0].Group[0] != "prod,eu" || rows[1].Group[0] != "prod,us" {
		t.Fatalf("multi-valued rows=%+v err=%v", rows, err)
	}
	// fewer group columns than tags: refuse instead of comparing the wrong groups
	if _, err := parseScalar(scalarOf(groupCol("service", "a", "b"), numCol("f", 1, 2)), 2); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("missing group column: %v", err)
	}
	// two rows that collapse to the same group
	if _, err := parseScalar(scalarOf(groupCol("service", "a", "a"), numCol("f", 1, 2)), 1); err == nil {
		t.Fatal("duplicate groups must be an error")
	}
	// nothing returned: no rows, no error
	if rows, err := parseScalar(scalarOf(), 2); err != nil || len(rows) != 0 {
		t.Fatalf("empty: %v %v", rows, err)
	}
}

func TestBuildDD(t *testing.T) {
	qs := []any{
		metricQ("query1", "sum:trace.servlet.request{service:a} by {service,peer.service}"),
		metricQ("query2", "sum:trace.servlet.request.hits{service:a} by {service,peer.service}.as_count()"),
	}
	fs := []any{
		map[string]any{"formula": `top(query2, 5, "mean", "desc")`, "alias": "n"},
		map[string]any{"formula": "hour_before(query2)", "alias": "n (1 hour ago)"},
		map[string]any{"formula": "query1"},
	}
	p, err := buildDD(qs, fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.formulas) != 2 || p.formulas[0] != "query2" || p.formulas[1] != "query1" {
		t.Errorf("formulas = %v", p.formulas)
	}
	if strings.Join(p.tags, ",") != "service,peer.service" || len(p.queries) != 2 {
		t.Errorf("tags = %v queries = %d", p.tags, len(p.queries))
	}
	if p.queries[0]["aggregator"] != "sum" || p.queries[1]["aggregator"] != "sum" {
		t.Errorf("aggregators = %v, %v", p.queries[0]["aggregator"], p.queries[1]["aggregator"])
	}
	if got := dropMetricTags("sum:x{*} by {service,peer.service}.as_rate()", map[int]bool{1: true}); got != "sum:x{*} by {service}.as_rate()" {
		t.Errorf("drop = %q", got)
	}
	if got := dropMetricTags("sum:x{*} by {peer.service}.as_rate()", map[int]bool{0: true}); got != "sum:x{*}.as_rate()" {
		t.Errorf("drop all = %q", got)
	}
	// template variables and mixed grouping are refused
	if _, err := buildDD([]any{metricQ("query1", "avg:x{service:$svc}")}, fs); err == nil {
		t.Error("template variables must be refused")
	}
	if _, err := buildDD([]any{metricQ("query1", "avg:x{*} by {a}"), metricQ("query2", "avg:y{*} by {b}")}, fs); err == nil {
		t.Error("different group-bys must be refused")
	}
	// an events query: facets are the group-by
	ev := map[string]any{"data_source": "logs", "name": "query1", "search": map[string]any{"query": "status:error"},
		"compute": map[string]any{"aggregation": "count"}, "group_by": []any{map[string]any{"facet": "service"}, map[string]any{"facet": "status"}}}
	p, err = buildDD([]any{ev}, []any{map[string]any{"formula": "query1"}})
	if err != nil || strings.Join(p.tags, ",") != "service,status" {
		t.Fatalf("events plan = %+v %v", p, err)
	}
	reqQ, _ := p.request(map[int]bool{1: true})
	if gb := reqQ[0].(map[string]any)["group_by"].([]any); len(gb) != 1 || gb[0].(map[string]any)["facet"] != "service" {
		t.Errorf("group_by = %v", gb)
	}
}

func TestPlanNR(t *testing.T) {
	src := "SELECT percentile(duration, 95, 50) AS lat, count(*), apdex(duration, t: 0.5) FROM Transaction WHERE appName = 'a' FACET appName, external.host ORDER BY count(*) LIMIT 5 SINCE 1 day ago UNTIL 1 hour ago TIMESERIES 5 minutes COMPARE WITH 1 week ago"
	p, facets, err := planNR(src, winFrom, winTo, map[int]bool{1: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT percentile(duration, 95, 50) AS 'c0', count(*) AS 'c1', apdex(duration, t: 0.5) AS 'c2' FROM Transaction WHERE appName = 'a' FACET appName LIMIT MAX SINCE 1797334560000 UNTIL 1797335460000"
	if p.Text != want {
		t.Errorf("text:\n got %s\nwant %s", p.Text, want)
	}
	if strings.Join(facets, ",") != "appName,external.host" || strings.Join(p.Facets, ",") != "appName" {
		t.Errorf("facets = %v kept = %v", facets, p.Facets)
	}
	var labels []string
	for _, c := range p.Cols {
		labels = append(labels, c.Label+"/"+c.Kind)
	}
	if got := strings.Join(labels, " "); got != "lat p95/percentile lat p50/percentile count(*)/count apdex(duration)/apdex" {
		t.Errorf("columns = %s", got)
	}
	// percentile ranks are read by value, whatever the order the answer lists them in
	rows := parseNRRows([]map[string]any{{"facet": "a", "c0": map[string]any{"50": 1.0, "95": 2.0}, "c1": 7.0, "c2": map[string]any{"score": 0.9}}}, p)
	if len(rows) != 1 || *rows[0].Cells[0] != 2 || *rows[0].Cells[1] != 1 || *rows[0].Cells[2] != 7 || *rows[0].Cells[3] != 0.9 {
		t.Errorf("rows = %+v", rows)
	}
	if _, _, err := planNR("SELECT count(*) FROM T FACET cases(WHERE a = 1)", winFrom, winTo, nil); err == nil {
		t.Error("a FACET CASES expression is not a plain attribute")
	}
}

func TestJudge(t *testing.T) {
	tol := DefaultTolerances()
	cases := []struct {
		kind   string
		nr, dd float64
		want   Verdict
	}{
		{kindCount, 1000, 1040, VerdictMatch},
		{kindCount, 1000, 930, VerdictClose}, // 7% <= 7.5%
		{kindCount, 1000, 900, VerdictDifferent},
		{kindCount, 3, 4, VerdictMatch}, // off by one
		{kindCount, 0, 0, VerdictMatch},
		{kindCount, 226, 0, VerdictDifferent},
		{kindRate, 2000, 2090, VerdictMatch},
		{kindAverage, 0.0162, 0.0187, VerdictClose}, // 13.4%
		{kindAverage, 0.0162, 0.0230, VerdictDifferent},
		{kindAverage, 0.0543, 0.0560, VerdictMatch},
		{kindPercentile, 0.1113, 0.1040, VerdictMatch},
		{kindPercentage, 2.72, 3.60, VerdictMatch},     // 0.88 points
		{kindPercentage, 2.72, 4.00, VerdictClose},     // 1.28 points
		{kindPercentage, 2.72, 5.00, VerdictDifferent}, // 2.28 points
		{kindPercentage, 90, 99, VerdictDifferent},
	}
	for _, c := range cases {
		if got, _, _ := tol.judge(c.kind, c.nr, c.dd); got != c.want {
			t.Errorf("judge(%s, %v, %v) = %s, want %s", c.kind, c.nr, c.dd, got, c.want)
		}
	}
}

// The error-definition warning explains error columns only, not the request
// count next to them.
func TestErrorWarningDoesNotExplainOtherColumns(t *testing.T) {
	nrql := "SELECT count(*) AS 'Requests', filter(count(*), WHERE error IS true) AS 'Errors' FROM Transaction WHERE appName = 'api-gateway'"
	def := formulaDef("query_table",
		[]any{metricQ("query1", "sum:trace.servlet.request.hits{service:api-gateway}.as_count()"), metricQ("query2", "sum:trace.servlet.request.errors{service:api-gateway}.as_count()")},
		[]any{map[string]any{"formula": "query1", "alias": "Requests"}, map[string]any{"formula": "query2", "alias": "Errors"}})
	nr := &fakeNR{rows: []map[string]any{{"c0": 99440.0, "c1": 500.0}}}
	dd := &fakeDD{scalar: scalarOf(numCol("Requests", 115000), numCol("Errors", 20))}
	items, _ := Run(context.Background(), nil, widgetsOf([]string{nrql}, def, "warn: error definitions differ: Datadog's tracer marks only HTTP 5xx"), nr, dd, fixedOpts())
	it := items[0]
	if r := series(it, "", "Requests"); r == nil || r.Verdict != VerdictDifferent {
		t.Errorf("Requests = %+v", r)
	}
	if e := series(it, "", "Errors"); e == nil || e.Verdict != VerdictExplained {
		t.Errorf("Errors = %+v", e)
	}
	if it.Verdict != VerdictDifferent {
		t.Errorf("widget verdict = %s", it.Verdict)
	}
}
