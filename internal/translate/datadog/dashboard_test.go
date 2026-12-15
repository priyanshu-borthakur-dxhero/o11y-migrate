package datadog

import (
	"encoding/json"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

func wdg(id, viz, title string, nrql ...string) model.Widget {
	w := model.Widget{ID: id, Title: title, Visualization: viz, Layout: model.Layout{Column: 1, Row: 1, Width: 4, Height: 3}}
	for _, q := range nrql {
		w.Queries = append(w.Queries, model.Query{AccountIDs: []int64{1}, NRQL: q})
	}
	return w
}

func oneWidget(t *testing.T, w model.Widget) WidgetResult {
	t.Helper()
	d := model.Dashboard{GUID: "G1", Name: "Dash", Pages: []model.Page{{GUID: "P1", Name: "Page", Widgets: []model.Widget{w}}}}
	r := TranslateDashboard(d, mapping.MustDefault())
	if len(r.Pages) != 1 || len(r.Pages[0].Widgets) != 1 {
		t.Fatalf("unexpected shape: %+v", r.Pages)
	}
	return r.Pages[0].Widgets[0]
}

func requestOf(t *testing.T, w WidgetResult) map[string]any {
	t.Helper()
	reqs, _ := w.Definition["requests"].([]map[string]any)
	if len(reqs) == 0 {
		// definitions may hold []any after a round trip
		b, _ := json.Marshal(w.Definition["requests"])
		var generic []map[string]any
		_ = json.Unmarshal(b, &generic)
		reqs = generic
	}
	if len(reqs) == 0 {
		t.Fatalf("no requests in %v", w.Definition)
	}
	return reqs[0]
}

const (
	qCount   = "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago"
	qFacet   = "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' FACET appName SINCE 1 hour ago"
	qLatency = "SELECT average(duration) FROM Transaction WHERE appName = 'api-gateway' TIMESERIES AUTO SINCE 1 hour ago"
)

// One row per New Relic visualization: the Datadog widget type, the status and
// a fragment of the JSON.
func TestWidgetTypes(t *testing.T) {
	cases := []struct {
		name   string
		w      model.Widget
		typ    string
		status Status
		frag   string // must appear in the JSON of the definition
	}{
		{"line", wdg("1", "viz.line", "L", qLatency), "timeseries", StatusAuto, `"display_type":"line"`},
		{"area", wdg("2", "viz.area", "A", qLatency), "timeseries", StatusAuto, `"display_type":"area"`},
		{"stacked bar", wdg("3", "viz.stacked-bar", "SB", qLatency), "timeseries", StatusAuto, `"display_type":"bars"`},
		{"bar of facets", wdg("4", "viz.bar", "B", qFacet), "toplist", StatusAuto, `"response_format":"scalar"`},
		{"billboard", wdg("5", "viz.billboard", "BB", qCount), "query_value", StatusAuto, `"response_format":"scalar"`},
		{"table", wdg("6", "viz.table", "T", qFacet), "query_table", StatusAuto, ``},
		{"pie", wdg("7", "viz.pie", "P", qFacet), "sunburst", StatusAuto, `"response_format":"scalar"`},
		{"histogram", wdg("8", "viz.histogram", "H", "SELECT histogram(duration, 10, 20) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago"), "distribution", StatusAuto, `"request_type":"histogram"`},
		{"heatmap", wdg("9", "viz.heatmap", "HM", "SELECT histogram(duration, 5, 10) FROM Transaction WHERE appName = 'api-gateway' FACET host SINCE 1 hour ago"), "heatmap", StatusAutoWarn, ``},
		{"json", wdg("10", "viz.json", "J", "SELECT * FROM TransactionError LIMIT 1"), "note", StatusManual, `NOT MIGRATED`},
		{"funnel", wdg("11", "viz.funnel", "F", "SELECT funnel(session, WHERE pageUrl LIKE '%/a%' AS 'A') FROM PageView"), "note", StatusManual, `NOT MIGRATED`},
		{"unknown viz", wdg("12", "viz.future-thing", "U", qCount), "note", StatusManual, `viz.future-thing`},
		{"no query", wdg("13", "viz.line", "NQ"), "note", StatusManual, `NOT MIGRATED`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, c.w)
			if got, _ := r.Definition["type"].(string); got != c.typ {
				t.Errorf("type = %q, want %q (status %s, reasons %v)", got, c.typ, r.Status, r.Reasons)
			}
			if r.Status != c.status {
				t.Errorf("status = %s, want %s\nreasons: %v", r.Status, c.status, r.Reasons)
			}
			b, _ := json.Marshal(r.Definition)
			if c.frag != "" && !strings.Contains(string(b), c.frag) {
				t.Errorf("definition lacks %s:\n%s", c.frag, b)
			}
			if r.Placeholder() {
				if len(r.Reasons) == 0 {
					t.Error("placeholder without reasons")
				}
				if !strings.Contains(r.Definition["content"].(string), "NOT MIGRATED") {
					t.Error("placeholder lacks the NOT MIGRATED text")
				}
			}
		})
	}
}

func TestMarkdownWidget(t *testing.T) {
	w := wdg("m", "viz.markdown", "Notes")
	w.Queries = nil
	w.Markdown = "# Hi\n\nbody"
	r := oneWidget(t, w)
	if r.Status != StatusAuto || r.Definition["type"] != "note" {
		t.Fatalf("%+v", r)
	}
	c := r.Definition["content"].(string)
	if !strings.Contains(c, "# Hi") || !strings.Contains(c, "Notes") {
		t.Errorf("content = %q", c)
	}
}

func TestQueryFeatures(t *testing.T) {
	cases := []struct {
		name  string
		viz   string
		nrql  string
		want  []string // fragments of the JSON definition
		stat  Status
		notes []string
	}{
		{"facet group by", "viz.line",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' FACET appName TIMESERIES AUTO SINCE 1 hour ago",
			[]string{`by {service}`}, StatusAuto, nil},
		{"limit becomes top-N", "viz.table",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' FACET name LIMIT 7 SINCE 1 hour ago",
			[]string{`"count":7`}, StatusAuto, nil},
		{"timeseries interval", "viz.line",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' TIMESERIES 5 minutes SINCE 3 hours ago",
			[]string{`rollup(sum, 300)`}, StatusAuto, []string{"rollup interval"}},
		{"since follows the picker", "viz.billboard",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' SINCE 2 days ago",
			nil, StatusAuto, []string{"dashboard time picker overrides them"}},
		{"percentile aggregators", "viz.line",
			"SELECT percentile(duration, 95, 99) FROM Transaction WHERE appName = 'a' TIMESERIES AUTO SINCE 1 hour ago",
			[]string{`p95:trace.servlet.request{service:a}`, `p99:trace.servlet.request{service:a}`, `"alias":"p95"`}, StatusAuto, nil},
		{"percentage formula", "viz.billboard",
			"SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = 'a' SINCE 1 hour ago",
			[]string{`(query1 / query2 * 100)`, `trace.servlet.request.errors`, `trace.servlet.request.hits`}, StatusAutoWarn, nil},
		{"filter formulas", "viz.line",
			"SELECT filter(count(*), WHERE error IS true) AS 'E', count(*) AS 'All' FROM Transaction WHERE appName = 'a' TIMESERIES AUTO SINCE 1 hour ago",
			[]string{`"alias":"E"`, `"alias":"All"`}, StatusAutoWarn, nil},
		{"compare with becomes timeshift", "viz.line",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' TIMESERIES AUTO SINCE 1 hour ago COMPARE WITH 1 day ago",
			[]string{`calendar_shift(query1, \"-1d\", \"UTC\")`}, StatusAuto, nil},
		{"compare with on a billboard", "viz.billboard",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' SINCE 1 hour ago COMPARE WITH 1 hour ago",
			[]string{`previous_timeframe`}, StatusAuto, nil},
		{"rum event query", "viz.table",
			"SELECT count(*) FROM PageView WHERE appName = 'shop' FACET pageUrl LIMIT 5 SINCE 1 hour ago",
			[]string{`"data_source":"rum"`, `@view.url`, `@application.name:shop`}, StatusAuto, nil},
		{"log event query", "viz.billboard",
			"SELECT count(*) FROM Log WHERE entity.name = 'a' AND level = 'ERROR' SINCE 1 hour ago",
			[]string{`"data_source":"logs"`, `status:error`}, StatusAuto, nil},
		{"unmapped attribute falls to DDSQL", "viz.billboard",
			"SELECT count(*) FROM Transaction WHERE appName = 'a' AND weirdAttr = 'x' SINCE 1 hour ago",
			[]string{`NOT MIGRATED`}, StatusAutoDDSQL, []string{"ddsql"}},
		{"subquery is DDSQL", "viz.billboard",
			"SELECT average(c) FROM (SELECT count(*) AS c FROM Transaction WHERE appName = 'a' FACET name LIMIT MAX) SINCE 1 hour ago",
			[]string{`NOT MIGRATED`}, StatusAutoDDSQL, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("x", c.viz, c.name, c.nrql))
			if r.Status != c.stat {
				t.Fatalf("status = %s, want %s\nreasons: %v\n%v", r.Status, c.stat, r.Reasons, r.Definition)
			}
			b, _ := json.Marshal(r.Definition)
			js := string(b)
			for _, f := range c.want {
				if !strings.Contains(js, f) {
					t.Errorf("definition lacks %s:\n%s", f, js)
				}
			}
			all := strings.Join(r.Reasons, "\n")
			for _, n := range c.notes {
				if !strings.Contains(all, n) {
					t.Errorf("reasons lack %q:\n%s", n, all)
				}
			}
		})
	}
}

// A percentile table uses the scalar "percentile" aggregator on the trace
// distribution metrics (window-wide percentile, no warning); the other scalar
// widgets keep the average of per-interval percentiles and the warning.
func TestPercentileScalarAggregator(t *testing.T) {
	const nrql = "SELECT percentile(duration, 50, 95) FROM Transaction WHERE appName = 'a' FACET appName SINCE 1 hour ago"
	aggregators := func(r WidgetResult) []string {
		var out []string
		var qs []map[string]any
		b, _ := json.Marshal(requestOf(t, r)["queries"])
		_ = json.Unmarshal(b, &qs)
		for _, q := range qs {
			a, _ := q["aggregator"].(string)
			out = append(out, a)
		}
		return out
	}
	for _, c := range []struct {
		viz  string
		agg  string
		stat Status
	}{
		{"viz.table", "percentile", StatusAuto},
		{"viz.bar", "avg", StatusAutoWarn},
		{"viz.billboard", "avg", StatusAutoWarn},
	} {
		t.Run(c.viz, func(t *testing.T) {
			q := nrql
			if c.viz == "viz.billboard" {
				q = "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'a' SINCE 1 hour ago"
			}
			r := oneWidget(t, wdg("p", c.viz, "p", q))
			if r.Status != c.stat {
				t.Errorf("status = %s, want %s\n%v", r.Status, c.stat, r.Reasons)
			}
			aggs := aggregators(r)
			if len(aggs) == 0 {
				t.Fatal("no queries")
			}
			for _, a := range aggs {
				if a != c.agg {
					t.Errorf("aggregators = %v, want all %s", aggs, c.agg)
				}
			}
			all := strings.Join(r.Reasons, "\n")
			hasWarn := strings.Contains(all, "average of Datadog's per-interval percentiles")
			if hasWarn != (c.agg == "avg") {
				t.Errorf("per-interval percentile warning present = %v for %s:\n%s", hasWarn, c.viz, all)
			}
			if c.viz == "viz.table" && !strings.Contains(all, "note: the percentile is computed over the whole window") {
				t.Errorf("table lacks the window-wide percentile note:\n%s", all)
			}
		})
	}
}

func TestBillboardThresholds(t *testing.T) {
	w := wdg("b", "viz.billboard", "p95", "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'a' SINCE 30 minutes ago")
	w.RawConfig = json.RawMessage(`{"thresholds":[{"alertSeverity":"WARNING","value":1},{"alertSeverity":"CRITICAL","value":2}]}`)
	r := oneWidget(t, w)
	req := requestOf(t, r)
	b, _ := json.Marshal(req["conditional_formats"])
	want := `[{"comparator":"\u003e=","palette":"white_on_red","value":2},{"comparator":"\u003e=","palette":"white_on_yellow","value":1},{"comparator":"\u003c","palette":"white_on_green","value":1}]`
	if string(b) != want {
		t.Errorf("conditional_formats = %s\nwant %s", b, want)
	}
}

func TestLayoutMapping(t *testing.T) {
	d := model.Dashboard{GUID: "G", Name: "D", Pages: []model.Page{{GUID: "P", Name: "p", Widgets: []model.Widget{
		withLayout(wdg("1", "viz.line", "a", qLatency), 1, 1, 6, 3),
		withLayout(wdg("2", "viz.line", "b", qLatency), 7, 1, 6, 3),
		withLayout(wdg("3", "viz.line", "c", qLatency), 10, 4, 6, 2), // overflows the grid
		withLayout(wdg("4", "viz.line", "d", qLatency), 1, 6, 0, 0),  // no size
	}}}}
	r := TranslateDashboard(d, mapping.MustDefault())
	ws := r.Pages[0].Widgets
	want := []Layout{{0, 0, 6, 3}, {6, 0, 6, 3}, {6, 3, 6, 2}, {0, 5, 4, 3}}
	for i, l := range want {
		if ws[i].Layout != l {
			t.Errorf("widget %d layout = %+v, want %+v", i, ws[i].Layout, l)
		}
		if ws[i].Layout.X+ws[i].Layout.Width > 12 {
			t.Errorf("widget %d leaves the 12-column grid", i)
		}
	}
	// page order is kept in the JSON
	doc := r.Pages[0].Definition()["widgets"].([]any)
	for i, w := range doc {
		if got := w.(map[string]any)["id"].(int64); got != ws[i].DDID {
			t.Errorf("json widget %d id = %d, want %d", i, got, ws[i].DDID)
		}
	}
}

func withLayout(w model.Widget, col, row, width, height int) model.Widget {
	w.Layout = model.Layout{Column: col, Row: row, Width: width, Height: height}
	return w
}

func TestMultiPageAndTags(t *testing.T) {
	d := model.Dashboard{GUID: "ABC-123", Name: "Shop", Description: "About", Pages: []model.Page{
		{GUID: "P1", Name: "Overview", Widgets: []model.Widget{wdg("1", "viz.line", "a", qLatency)}},
		{GUID: "P2", Name: "Errors", Widgets: []model.Widget{wdg("2", "viz.line", "b", qLatency)}},
	}}
	r := TranslateDashboard(d, mapping.MustDefault())
	if len(r.Pages) != 2 || r.Pages[0].Title != "Shop - Overview" || r.Pages[1].Title != "Shop - Errors" {
		t.Fatalf("titles: %+v", r.Pages)
	}
	if r.Pages[0].Key == r.Pages[1].Key {
		t.Error("pages share a resource key")
	}
	for _, p := range r.Pages {
		// Datadog dashboards accept only team: tags; provenance is in the description.
		if len(p.Tags) != 1 || p.Tags[0] != "team:migration-test" {
			t.Errorf("page %q tags = %v, want only team:migration-test", p.Title, p.Tags)
		}
		if !strings.Contains(p.Description, "Migrated from New Relic by o11y-migrate") || !strings.Contains(p.Description, "ABC-123") {
			t.Errorf("footer missing: %q", p.Description)
		}
	}
	joined := strings.Join(r.Reasons, "\n")
	if !strings.Contains(joined, "2 pages") {
		t.Errorf("dashboard reasons should explain the page split: %q", joined)
	}

	one := TranslateDashboard(model.Dashboard{GUID: "G", Name: "Solo", Pages: d.Pages[:1]}, mapping.MustDefault())
	if one.Pages[0].Title != "Solo" || len(one.Reasons) != 0 {
		t.Errorf("single page keeps the dashboard title: %q %v", one.Pages[0].Title, one.Reasons)
	}
}

func TestRollup(t *testing.T) {
	cases := []struct {
		in   []Status
		want Status
	}{
		{nil, StatusAuto},
		{[]Status{StatusAuto, StatusAuto}, StatusAuto},
		{[]Status{StatusAuto, StatusAutoWarn}, StatusAutoWarn},
		{[]Status{StatusAutoWarn, StatusAutoDDSQL, StatusAuto}, StatusAutoDDSQL},
		{[]Status{StatusAutoDDSQL, StatusManual, StatusAuto}, StatusManual},
	}
	for _, c := range cases {
		if got := Rollup(c.in...); got != c.want {
			t.Errorf("Rollup(%v) = %s, want %s", c.in, got, c.want)
		}
	}
	d := model.Dashboard{GUID: "G", Name: "D", Pages: []model.Page{{GUID: "P", Name: "p", Widgets: []model.Widget{
		wdg("1", "viz.line", "ok", qLatency), wdg("2", "viz.json", "bad", "SELECT * FROM Transaction"),
	}}}}
	r := TranslateDashboard(d, mapping.MustDefault())
	if r.Status != StatusManual || r.Pages[0].Status != StatusManual {
		t.Errorf("roll-up = %s / %s", r.Status, r.Pages[0].Status)
	}
	s := SummarizeDashboards([]DashboardResult{r})
	if s.Widgets != 2 || s.WidgetCnt[StatusAuto] != 1 || s.WidgetCnt[StatusManual] != 1 || s.Roll[StatusManual] != 1 {
		t.Errorf("%+v", s)
	}
}

func TestVariables(t *testing.T) {
	appVar := model.Variable{Name: "app", Type: "NRQL", NRQL: "FROM Transaction SELECT uniques(appName)", Default: []string{"a"}, MultiSelect: true}
	envVar := model.Variable{Name: "host", Type: "ENUM", Options: []string{"h1", "h2"}, Default: []string{"h1"}}
	strVar := model.Variable{Name: "free", Type: "STRING", Default: []string{"x"}}
	d := model.Dashboard{GUID: "G", Name: "D", Variables: []model.Variable{appVar, envVar, strVar}, Pages: []model.Page{{GUID: "P", Name: "p", Widgets: []model.Widget{
		wdg("1", "viz.line", "app", "SELECT average(duration) FROM Transaction WHERE appName IN ({{app}}) TIMESERIES AUTO SINCE 1 hour ago"),
		wdg("2", "viz.line", "host", "SELECT average(cpuPercent) FROM SystemSample WHERE hostname = {{host}} TIMESERIES AUTO SINCE 1 hour ago"),
		wdg("3", "viz.line", "free", "SELECT average(duration) FROM Transaction WHERE appName = {{free}} TIMESERIES AUTO SINCE 1 hour ago"),
		wdg("4", "viz.line", "none", qLatency),
	}}}}
	r := TranslateDashboard(d, mapping.MustDefault())
	byName := map[string]VariableResult{}
	for _, v := range r.Variables {
		byName[v.Name] = v
	}
	if v := byName["app"]; v.Variable == nil || v.Status == StatusManual || v.Variable.Prefix != "service" || len(v.Variable.Defaults) != 1 {
		t.Errorf("app: %+v", v)
	}
	if v := byName["host"]; v.Variable == nil || v.Status == StatusManual || v.Variable.Prefix != "host" || strings.Join(v.Variable.AvailableValues, ",") != "h1,h2" {
		t.Errorf("host: %+v", v)
	}
	if v := byName["free"]; v.Status != StatusManual {
		t.Errorf("free-text variable must be manual: %+v", v)
	}
	ws := r.Pages[0].Widgets
	js := func(i int) string { b, _ := json.Marshal(ws[i].Definition); return string(b) }
	if !strings.Contains(js(0), `{$app}`) || strings.Contains(js(0), "{{app}}") {
		t.Errorf("app widget: %s", js(0))
	}
	if !strings.Contains(js(1), `{$host}`) {
		t.Errorf("host widget: %s", js(1))
	}
	if ws[2].Status != StatusManual {
		t.Errorf("widget using an unsupported variable must be manual, got %s", ws[2].Status)
	}
	if ws[3].Status != StatusAuto {
		t.Errorf("unrelated widget: %s", ws[3].Status)
	}
	// only variables a page uses become template variables of that page
	doc := r.Pages[0].Definition()
	tv, _ := doc["template_variables"].([]any)
	names := map[string]bool{}
	for _, x := range tv {
		names[x.(map[string]any)["name"].(string)] = true
	}
	if !names["app"] || !names["host"] || names["free"] {
		t.Errorf("template_variables = %v", names)
	}
}

func TestDashboardDeterministic(t *testing.T) {
	d := model.Dashboard{GUID: "G", Name: "D", Pages: []model.Page{{GUID: "P", Name: "p", Widgets: []model.Widget{
		wdg("1", "viz.line", "a", qLatency), wdg("1", "viz.line", "a", qLatency), wdg("2", "viz.table", "b", qFacet),
	}}}}
	var first string
	for i := 0; i < 5; i++ {
		r := TranslateDashboard(d, mapping.MustDefault())
		b, err := r.Pages[0].JSON()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = string(b)
		} else if string(b) != first {
			t.Fatal("JSON differs between runs")
		}
	}
	r := TranslateDashboard(d, mapping.MustDefault())
	seen := map[int64]bool{}
	for _, w := range r.Pages[0].Widgets {
		if w.DDID <= 0 || seen[w.DDID] {
			t.Errorf("bad or duplicate widget id %d", w.DDID)
		}
		seen[w.DDID] = true
	}
}

func TestTranslateDashboardsInventory(t *testing.T) {
	inv := &model.Inventory{Dashboards: []model.Dashboard{
		{GUID: "B", Name: "Zeta", Pages: []model.Page{{GUID: "p", Name: "x", Widgets: []model.Widget{wdg("1", "viz.line", "a", qLatency)}}}},
		{GUID: "A", Name: "Alpha", Pages: []model.Page{{GUID: "q", Name: "x", Widgets: []model.Widget{wdg("1", "viz.line", "a", qLatency)}}}},
	}}
	out := TranslateDashboards(inv, mapping.MustDefault())
	if len(out) != 2 {
		t.Fatalf("%d results", len(out))
	}
	if TranslateDashboards(&model.Inventory{}, mapping.MustDefault()) != nil && len(TranslateDashboards(&model.Inventory{}, mapping.MustDefault())) != 0 {
		t.Error("empty inventory should give no dashboards")
	}
}

// The New Relic time picker overrides a widget's SINCE unless the widget ignores
// the picker (platformOptions.ignoreTimeRange). Only then is a Datadog "time" written.
func TestWidgetTimeFollowsPickerUnlessIgnored(t *testing.T) {
	q := "SELECT count(*) FROM Transaction WHERE appName = 'a' SINCE 2 days ago"
	w := wdg("x", "viz.billboard", "picker", q)
	if _, has := oneWidget(t, w).Definition["time"]; has {
		t.Error("a widget that follows the picker must not carry a time")
	}
	w.RawConfig = json.RawMessage(`{"platformOptions":{"ignoreTimeRange":true}}`)
	r := oneWidget(t, w)
	b, _ := json.Marshal(r.Definition["time"])
	if string(b) != `{"type":"live","unit":"day","value":2}` {
		t.Errorf("ignoreTimeRange widget time = %s", b)
	}
}

// Visualizations without a Datadog twin are rebuilt as the closest widget, marked
// auto_warn and titled "(approximated)" instead of being left manual.
func TestClosestWidgetSubstitution(t *testing.T) {
	for viz, wantType := range map[string]string{"viz.bullet": "query_value", "viz.stacked-bar-percent": "timeseries"} {
		r := oneWidget(t, wdg("x", viz, "Orders", "SELECT count(*) FROM Transaction WHERE appName = 'a' SINCE 1 hour ago"))
		if r.Status != StatusAutoWarn || r.Definition["type"] != wantType {
			t.Fatalf("%s: status=%s type=%v reasons=%v", viz, r.Status, r.Definition["type"], r.Reasons)
		}
		if title, _ := r.Definition["title"].(string); title != "Orders (approximated)" {
			t.Errorf("%s: title = %q", viz, title)
		}
	}
	if r := oneWidget(t, wdg("y", "viz.scatter", "S", "SELECT count(*) FROM Transaction")); r.Status != StatusManual {
		t.Errorf("scatter must stay manual, got %s", r.Status)
	}
}
