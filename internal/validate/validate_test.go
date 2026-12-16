package validate

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/datadog"
	tdd "o11y-migrate/internal/translate/datadog"
)

func TestWindowNRQL(t *testing.T) {
	from := time.UnixMilli(1797338820000)
	to := time.UnixMilli(1797339720000)
	win := "SINCE 1797338820000 UNTIL 1797339720000"
	cases := []struct {
		in      string
		want    string
		faceted bool
	}{
		{"SELECT count(*) FROM Transaction", "SELECT count(*) FROM Transaction " + win, false},
		{"SELECT count(*) FROM PageView WHERE appName = 'x' SINCE 1 hour ago COMPARE WITH 1 hour ago", "SELECT count(*) FROM PageView WHERE appName = 'x' " + win, false},
		{"SELECT average(duration) FROM Transaction TIMESERIES AUTO SINCE 3 hours ago", "SELECT average(duration) FROM Transaction " + win, false},
		{"SELECT count(*) FROM Log FACET level LIMIT 5 SINCE 1 day ago UNTIL 1 hour ago", "SELECT count(*) FROM Log FACET level LIMIT MAX " + win, true},
		{"SELECT count(*) FROM Log FACET level", "SELECT count(*) FROM Log FACET level LIMIT MAX " + win, true},
		{"SELECT count(*) FROM Log TIMESERIES 5 minutes", "SELECT count(*) FROM Log " + win, false},
	}
	for _, c := range cases {
		got, faceted := windowNRQL(c.in, from, to)
		if got != c.want || faceted != c.faceted {
			t.Errorf("windowNRQL(%q)\n got  %q faceted=%v\n want %q faceted=%v", c.in, got, faceted, c.want, c.faceted)
		}
	}
}

func TestNRValue(t *testing.T) {
	if v, ok := nrValue([]map[string]any{{"count": 12.0}}); !ok || v != 12 {
		t.Fatalf("count: %v %v", v, ok)
	}
	if v, ok := nrValue([]map[string]any{{"percentile.duration": map[string]any{"95": 0.4}}}); !ok || v != 0.4 {
		t.Fatalf("percentile: %v %v", v, ok)
	}
	if _, ok := nrValue(nil); ok {
		t.Fatal("no rows must be no data")
	}
	if _, ok := nrValue([]map[string]any{{"beginTimeSeconds": 1.0, "endTimeSeconds": 2.0}}); ok {
		t.Fatal("timestamps are not values")
	}
}

func TestAggKind(t *testing.T) {
	cases := map[string]string{
		"SELECT count(*) FROM X":                      kindCount,
		"SELECT sum(a) FROM X":                        kindCount,
		"SELECT uniqueCount(a) FROM X":                kindCount,
		"SELECT rate(count(*), 1 minute) FROM X":      kindRate,
		"SELECT percentage(count(*), WHERE e) FROM X": kindPercentage,
		"SELECT average(d) FROM X":                    kindAverage,
		"SELECT percentile(d, 95) FROM X":             kindPercentile,
		"SELECT median(d) FROM X":                     kindPercentile,
		"SELECT filter(count(*), WHERE a = 1) FROM X": kindCount,
		"SELECT apdex(duration, t: 0.5) FROM X":       kindApdex,
		"SELECT average(d) / 2 FROM X":                kindAverage,
	}
	for q, want := range cases {
		if got := aggKind(q); got != want {
			t.Errorf("aggKind(%q) = %s, want %s", q, got, want)
		}
	}
}

type fakeNR struct {
	rows  []map[string]any
	err   error
	asked []string
	// byQuery, when set, answers instead of rows.
	byQuery func(q string) []map[string]any
}

func (f *fakeNR) NRQL(_ context.Context, q string) ([]map[string]any, error) {
	f.asked = append(f.asked, q)
	if f.byQuery != nil {
		return f.byQuery(q), f.err
	}
	return f.rows, f.err
}

type fakeDD struct {
	validateErr error
	series      []datadog.Series
	seriesErr   error
	scalar      *datadog.Scalar
	scalarErr   error
	queries     []string
	// scalarFn, when set, answers scalar requests instead of scalar.
	scalarFn func(queries, formulas []any) *datadog.Scalar
	// scalarCalls records the (queries, formulas) of every scalar request.
	scalarCalls [][2][]any
	from, to    time.Time
}

func (f *fakeDD) ValidateMonitor(context.Context, []byte) error { return f.validateErr }
func (f *fakeDD) QueryTimeseries(_ context.Context, _, _ time.Time, q string) ([]datadog.Series, error) {
	f.queries = append(f.queries, q)
	return f.series, f.seriesErr
}
func (f *fakeDD) QueryScalar(_ context.Context, from, to time.Time, q, fo []any) (*datadog.Scalar, error) {
	f.from, f.to = from, to
	f.scalarCalls = append(f.scalarCalls, [2][]any{q, fo})
	if f.scalarFn != nil {
		return f.scalarFn(q, fo), f.scalarErr
	}
	return f.scalar, f.scalarErr
}

func alertResult(query, nrql string) tdd.Result {
	return tdd.Result{RuleName: "r", PolicyName: "p", NRQL: nrql, Status: tdd.StatusAuto,
		Monitor: tdd.Monitor{Name: "r", Type: "query alert", Query: query}}
}

func TestAlertParityVerdicts(t *testing.T) {
	q := "sum(last_5m):sum:trace.servlet.request.hits{service:a}.as_count() > 5"
	cases := []struct {
		name  string
		nr    float64
		pts   []float64
		want  Verdict
		dd    float64
		query string
	}{
		{"match", 100, []float64{40, 40, 23}, VerdictMatch, 103, q},    // 100 vs 103: 2.9% <= 5%
		{"close", 100, []float64{40, 30, 23}, VerdictClose, 93, q},     // 7.5% <= 1.5 x 5%
		{"different", 100, []float64{10, 10}, VerdictDifferent, 20, q}, // 80%
	}
	for _, c := range cases {
		nr := &fakeNR{rows: []map[string]any{{"count": c.nr}}}
		dd := &fakeDD{series: []datadog.Series{{Points: c.pts}}}
		items, err := Run(context.Background(), []tdd.Result{alertResult(c.query, "SELECT count(*) FROM Transaction")}, nil, nr, dd, Options{})
		if err != nil || len(items) != 1 || items[0].Verdict != c.want {
			t.Fatalf("%s: items=%+v err=%v", c.name, items, err)
		}
		if got := dd.queries[0]; got != "sum:trace.servlet.request.hits{service:a}.as_count()" {
			t.Fatalf("%s: datadog query not stripped: %q", c.name, got)
		}
		if !regexp.MustCompile(`SINCE \d{13} UNTIL \d{13}$`).MatchString(nr.asked[0]) {
			t.Fatalf("%s: nrql not windowed: %q", c.name, nr.asked[0])
		}
	}
}

func TestAlertEdgeCases(t *testing.T) {
	ctx := context.Background()
	// monitor rejected by Datadog
	dd := &fakeDD{validateErr: &datadog.HTTPError{Status: 400, Body: "bad query"}}
	items, err := Run(ctx, []tdd.Result{alertResult("avg(last_5m):avg:x{*} > 1", "SELECT average(x) FROM Y")}, nil, &fakeNR{}, dd, Options{})
	if err != nil || items[0].Verdict != VerdictError || !strings.Contains(items[0].Detail, "bad query") {
		t.Fatalf("rejected monitor: %+v %v", items, err)
	}
	// anomaly monitors and log alerts are validated only
	an := alertResult("avg(last_4h):anomalies(avg:x{*}, 'basic', 3) >= 1", "SELECT average(x) FROM Y")
	lg := tdd.Result{Status: tdd.StatusAuto, Monitor: tdd.Monitor{Type: "log alert", Query: `logs("x").index("*").rollup("count").last("5m") > 1`}}
	items, _ = Run(ctx, []tdd.Result{an, lg}, nil, &fakeNR{}, &fakeDD{}, Options{})
	if items[0].Verdict != VerdictValid || items[1].Verdict != VerdictValid {
		t.Fatalf("anomaly/log: %+v", items)
	}
	// manual and ddsql items are skipped, not failures
	man := tdd.Result{RuleName: "m", Status: tdd.StatusManual}
	items, _ = Run(ctx, []tdd.Result{man}, nil, &fakeNR{}, &fakeDD{}, Options{})
	if items[0].Verdict != VerdictSkipped || Partial(items) {
		t.Fatalf("manual: %+v", items)
	}
	// Datadog silent while New Relic has data -> no_data; both silent -> match
	q := alertResult("sum(last_5m):sum:x{*}.as_count() < 1", "SELECT count(*) FROM T")
	items, _ = Run(ctx, []tdd.Result{q}, nil, &fakeNR{rows: []map[string]any{{"count": 9.0}}}, &fakeDD{}, Options{})
	if items[0].Verdict != VerdictNoData || !Partial(items) {
		t.Fatalf("no_data: %+v", items)
	}
	items, _ = Run(ctx, []tdd.Result{q}, nil, &fakeNR{rows: []map[string]any{{"count": 0.0}}}, &fakeDD{}, Options{})
	if items[0].Verdict != VerdictMatch {
		t.Fatalf("both empty: %+v", items)
	}
}

func TestAuthFailureStopsTheRun(t *testing.T) {
	dd := &fakeDD{validateErr: &datadog.HTTPError{Status: 401, Body: "Forbidden"}}
	a := alertResult("avg(last_5m):avg:x{*} > 1", "SELECT average(x) FROM Y")
	items, err := Run(context.Background(), []tdd.Result{a, a, a}, nil, &fakeNR{}, dd, Options{})
	if err == nil || !strings.Contains(err.Error(), "credentials") || len(items) != 1 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	dd = &fakeDD{validateErr: datadog.ErrBudget}
	if _, err := Run(context.Background(), []tdd.Result{a, a}, nil, &fakeNR{}, dd, Options{}); !errors.Is(err, datadog.ErrBudget) {
		t.Fatalf("budget err = %v", err)
	}
}

func widgetDash(nrql string, def map[string]any, status tdd.Status) []tdd.DashboardResult {
	return []tdd.DashboardResult{{Name: "D", Pages: []tdd.PageResult{{PageName: "P", Widgets: []tdd.WidgetResult{
		{Title: "W", Status: status, NRQL: []string{nrql}, Definition: def},
	}}}}}
}

func scalarDef() map[string]any {
	return map[string]any{"type": "query_value", "requests": []any{map[string]any{
		"queries":  []any{map[string]any{"name": "query1", "data_source": "metrics", "query": "sum:trace.x.hits{*}.as_count()"}},
		"formulas": []any{map[string]any{"formula": "query1"}},
	}}}
}

func TestWidgetParity(t *testing.T) {
	ctx := context.Background()
	sc := &datadog.Scalar{Columns: []datadog.ScalarColumn{{Name: "query1", Type: "number", Values: []any{105.0}}}}
	nr := &fakeNR{rows: []map[string]any{{"c0": 100.0}}}
	items, err := Run(ctx, nil, widgetDash("SELECT count(*) FROM PageView SINCE 1 hour ago", scalarDef(), tdd.StatusAuto), nr, &fakeDD{scalar: sc}, Options{})
	if err != nil || items[0].Verdict != VerdictMatch || items[0].Parent != "D / P" {
		t.Fatalf("scalar widget: %+v %v", items, err)
	}
	if !strings.Contains(nr.asked[0], "SINCE ") || !strings.Contains(nr.asked[0], " UNTIL ") || strings.Contains(nr.asked[0], "1 hour") {
		t.Fatalf("widget nrql not re-windowed: %q", nr.asked[0])
	}
	// faceted widgets: Datadog query must run, but numbers are not compared
	items, _ = Run(ctx, nil, widgetDash("SELECT count(*) FROM Log FACET level", scalarDef(), tdd.StatusAuto), &fakeNR{}, &fakeDD{scalar: sc}, Options{})
	if items[0].Verdict != VerdictValid || Partial(items) {
		t.Fatalf("faceted: %+v", items)
	}
	// a rejected Datadog query is an error
	items, _ = Run(ctx, nil, widgetDash("SELECT count(*) FROM X", scalarDef(), tdd.StatusAuto), &fakeNR{}, &fakeDD{scalarErr: &datadog.HTTPError{Status: 400, Body: "bad"}}, Options{})
	if items[0].Verdict != VerdictError || !Partial(items) {
		t.Fatalf("rejected: %+v", items)
	}
	// notes and manual widgets are skipped
	items, _ = Run(ctx, nil, widgetDash("", map[string]any{"type": "note"}, tdd.StatusManual), &fakeNR{}, &fakeDD{}, Options{})
	if items[0].Verdict != VerdictSkipped {
		t.Fatalf("manual widget: %+v", items)
	}
}

func TestOldStyleQueryWidget(t *testing.T) {
	def := map[string]any{"type": "timeseries", "requests": []any{map[string]any{"q": "avg:system.cpu.idle{*}"}}}
	dd := &fakeDD{series: []datadog.Series{{Points: []float64{10, 20, 30}}}}
	nr := &fakeNR{rows: []map[string]any{{"average.cpu": 21.0}}}
	items, _ := Run(context.Background(), nil, widgetDash("SELECT average(cpu) FROM S", def, tdd.StatusAuto), nr, dd, Options{})
	if items[0].Verdict != VerdictMatch || dd.queries[0] != "avg:system.cpu.idle{*}" {
		t.Fatalf("q widget: %+v queries=%v", items, dd.queries)
	}
}

func TestHTMLReport(t *testing.T) {
	v := 1.5
	items := []Item{{Kind: "alert", Name: "<b>x</b>", Verdict: VerdictMatch, NR: &v, DD: &v}, {Kind: "widget", Name: "y", Verdict: VerdictSkipped}}
	var b bytes.Buffer
	if err := WriteHTML(&b, items, Window{From: time.Unix(0, 0), To: time.Unix(1800, 0)}, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "match: 1") || strings.Contains(out, "<b>x</b>") || !strings.Contains(out, "&lt;b&gt;x") {
		t.Fatalf("report: %s", out)
	}
}

// The real translator builds definitions from Go types ([]map[string]any, not
// []any). The scalar request must still carry the queries.
func TestWidgetWithGoTypedDefinition(t *testing.T) {
	def := map[string]any{"type": "query_value", "requests": []map[string]any{{
		"queries":  []map[string]any{{"name": "query1", "data_source": "metrics", "query": "avg:x{*}"}},
		"formulas": []map[string]any{{"formula": "query1"}},
	}}}
	var gotQueries []any
	dd := &capDD{fakeDD: fakeDD{scalar: &datadog.Scalar{}}, onScalar: func(q []any) { gotQueries = q }}
	Run(context.Background(), nil, widgetDash("SELECT count(*) FROM X", def, tdd.StatusAuto), &fakeNR{}, dd, Options{})
	if len(gotQueries) != 1 {
		t.Fatalf("scalar request carried %d queries, want 1", len(gotQueries))
	}
}

type capDD struct {
	fakeDD
	onScalar func([]any)
}

func (c *capDD) QueryScalar(ctx context.Context, f, to time.Time, q, fo []any) (*datadog.Scalar, error) {
	c.onScalar(q)
	return c.fakeDD.QueryScalar(ctx, f, to, q, fo)
}

func TestNRValueApdexUsesScore(t *testing.T) {
	rows := []map[string]any{{"apdex": map[string]any{"score": 0.93, "s": 15500.0, "t": 0.5, "f": 30.0}}}
	if v, ok := nrValue(rows); !ok || v != 0.93 {
		t.Fatalf("apdex = %v %v", v, ok)
	}
}

// A 403 means this item's data source is not readable with the app key; the
// run must carry on with the next item.
func TestForbiddenIsPerItem(t *testing.T) {
	dd := &fakeDD{scalarErr: &datadog.HTTPError{Status: 403, Body: "Access denied to requested log data"}}
	dash := widgetDash("SELECT count(*) FROM X", scalarDef(), tdd.StatusAuto)
	dash[0].Pages[0].Widgets = append(dash[0].Pages[0].Widgets, dash[0].Pages[0].Widgets[0])
	items, err := Run(context.Background(), nil, dash, &fakeNR{}, dd, Options{})
	if err != nil || len(items) != 2 || items[1].Verdict != VerdictError {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
}

func TestScalarAggregator(t *testing.T) {
	cases := map[string]string{
		"sum:trace.x.hits{*} by {service}.as_count()":   "sum",
		"sum:trace.x.hits{*}.as_rate()":                 "avg",
		"sum:trace.x{*} by {service}":                   "sum",
		"sum:trace.x.hits{*} by {service}":              "sum",
		"avg:trace.x{*} by {service}":                   "avg",
		"avg:trace.x{*}":                                "avg",
		"p95:trace.x{*} by {service}":                   "percentile",
		"max:system.cpu.user{*}":                        "max",
		"min:system.cpu.user{*}":                        "min",
		"min:system.cpu.idle{*} by {host}":              "min",
		"avg:system.cpu.idle{*}.rollup(min, 300)":       "min",
		"avg:trace.x{*}.rollup(sum, 60)":                "sum",
		"sum:trace.x.hits{service IN (a,b)}.as_count()": "sum",
		"avg:system.mem.total{*} by {host}":             "avg", // both operands of total - usable
		"avg:system.mem.usable{*}.rollup(avg, 300)":     "avg",
	}
	for q, want := range cases {
		if got := scalarAggregator(q); got != want {
			t.Errorf("scalarAggregator(%q) = %s, want %s", q, got, want)
		}
	}
}

// The alert and old-style widget series are the transformed values, so a New
// Relic max()/min() is the extreme of the points, not their mean.
func TestAlertFoldsMaxAndMin(t *testing.T) {
	ctx := context.Background()
	pts := []datadog.Series{{Points: []float64{10, 96.8, 50}}}
	a := alertResult("max(last_5m):100 - min:system.cpu.idle{*} > 90", "SELECT max(cpuPercent) FROM SystemSample")
	items, _ := Run(ctx, []tdd.Result{a}, nil, &fakeNR{rows: []map[string]any{{"max": 96.8}}}, &fakeDD{series: pts}, Options{})
	if items[0].Verdict != VerdictMatch || items[0].DD == nil || *items[0].DD != 96.8 {
		t.Fatalf("max alert: %+v", items[0])
	}
	a = alertResult("min(last_5m):100 - max:system.cpu.idle{*} > 90", "SELECT min(cpuPercent) FROM SystemSample")
	items, _ = Run(ctx, []tdd.Result{a}, nil, &fakeNR{rows: []map[string]any{{"min": 10.0}}}, &fakeDD{series: pts}, Options{})
	if items[0].Verdict != VerdictMatch || items[0].DD == nil || *items[0].DD != 10 {
		t.Fatalf("min alert: %+v", items[0])
	}
	a = alertResult("avg(last_5m):100 - avg:system.cpu.idle{*} > 90", "SELECT average(cpuPercent) FROM SystemSample")
	items, _ = Run(ctx, []tdd.Result{a}, nil, &fakeNR{rows: []map[string]any{{"average": 52.0}}}, &fakeDD{series: pts}, Options{})
	if items[0].DD == nil || *items[0].DD < 52 || *items[0].DD > 52.3 {
		t.Fatalf("avg alert: %+v", items[0])
	}
}

// A memory monitor is the arithmetic of two metric queries; the comparison runs
// it as written (Datadog evaluates the arithmetic) and folds the points.
func TestAlertWithMetricArithmetic(t *testing.T) {
	pts := []datadog.Series{{Points: []float64{4.0e9, 4.4e9, 4.2e9}}}
	for _, q := range []string{
		"avg(last_5m):avg:system.mem.total{host:x} by {host} - avg:system.mem.usable{host:x} by {host} > 10000000000",
		"min(last_10m):avg:system.mem.total{*}.rollup(avg, 300) - avg:system.mem.usable{*}.rollup(avg, 300) > 10000000000",
	} {
		a := alertResult(q, "SELECT average(memoryUsedBytes) FROM SystemSample")
		dd := &fakeDD{series: pts}
		items, _ := Run(context.Background(), []tdd.Result{a}, nil, &fakeNR{rows: []map[string]any{{"average": 4.2e9}}}, dd, Options{})
		want := strings.TrimSuffix(strings.SplitN(q, ":", 2)[1], " > 10000000000")
		if items[0].Verdict != VerdictMatch || len(dd.queries) != 1 || dd.queries[0] != want {
			t.Errorf("%s: item %+v, queried %v, want %q", q, items[0], dd.queries, want)
		}
	}
}
