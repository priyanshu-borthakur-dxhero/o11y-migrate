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

// The New Relic Terraform provider writes empty default rawConfiguration values.
// They must not produce a threshold warning or a "settings not carried over" note; real
// thresholds and real settings still do.
func TestRawConfigurationDefaults(t *testing.T) {
	const tfDefault = `{"facet": {}, "legend": {"enabled": true}, "nrqlQueries": [{"accountIds": [1], "query": "SELECT 1"}], "platformOptions": {}, "refreshRate": {"frequency": ""}, "thresholds": {"isLabelVisible": false}, "yAxisLeft": {"zero": false}}`
	cases := []struct {
		name       string
		viz        string
		raw        string
		status     Status
		wantReason []string // substrings that must appear in the reasons
		noReason   []string // substrings that must not appear
	}{
		{"terraform defaults on a line", "viz.line", tfDefault, StatusAuto, nil,
			[]string{"thresholds are not", "settings not carried over", "refreshRate", "facet"}},
		{"terraform defaults on a billboard", "viz.billboard", tfDefault, StatusAuto, nil,
			[]string{"thresholds are not", "settings not carried over"}},
		{"null thresholds, empty list, empty strings and objects", "viz.line",
			`{"thresholds": null, "facet": null, "refreshRate": {}, "other": "", "more": [], "nested": {"a": {"b": ""}}}`,
			StatusAuto, nil, []string{"thresholds are not", "settings not carried over"}},
		{"empty thresholds list", "viz.line", `{"thresholds": []}`, StatusAuto, nil, []string{"thresholds are not", "settings not carried over"}},
		{"line thresholds object with an empty list", "viz.line", `{"thresholds": {"isLabelVisible": true, "thresholds": []}}`,
			StatusAuto, nil, []string{"thresholds are not", "settings not carried over"}},
		{"facet showOtherSeries false", "viz.line", `{"facet": {"showOtherSeries": false}}`, StatusAuto, nil,
			[]string{"settings not carried over"}},
		{"facet showOtherSeries true", "viz.line", `{"facet": {"showOtherSeries": true}}`, StatusAuto,
			[]string{"settings not carried over: facet"}, nil},
		{"line thresholds with a real entry", "viz.line",
			`{"thresholds": {"isLabelVisible": false, "thresholds": [{"from": 100, "to": 200, "name": "slow", "severity": "warning"}]}}`,
			StatusAutoWarn, []string{"warn: rawConfiguration thresholds are not in the alertSeverity/value form"}, []string{"settings not carried over"}},
		{"unconvertible threshold list", "viz.billboard", `{"thresholds": [{"alertSeverity": "CRITICAL", "value": "high"}]}`,
			StatusAutoWarn, []string{"warn: rawConfiguration thresholds are not in the alertSeverity/value form"}, nil},
		{"non-empty refreshRate", "viz.line", `{"facet": {}, "refreshRate": {"frequency": 60000}, "thresholds": {"isLabelVisible": false}}`,
			StatusAuto, []string{"note: rawConfiguration settings not carried over: refreshRate"}, []string{"facet", "thresholds are not"}},
		{"several real settings are all listed", "viz.line", `{"facet": {"showOtherSeries": true}, "refreshRate": {"frequency": 60000}, "legend": {"enabled": true}, "yAxisLeft": {"zero": false}, "platformOptions": {}}`,
			StatusAuto, []string{"settings not carried over: facet, refreshRate"}, []string{"legend", "yAxisLeft", "platformOptions"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := qLatency
			if c.viz == "viz.billboard" {
				q = qCount
			}
			w := wdg("r", c.viz, "W", q)
			w.RawConfig = json.RawMessage(c.raw)
			r := oneWidget(t, w)
			all := strings.Join(r.Reasons, "\n")
			if r.Status != c.status {
				t.Errorf("status = %s, want %s\nreasons: %v", r.Status, c.status, r.Reasons)
			}
			for _, s := range c.wantReason {
				if !strings.Contains(all, s) {
					t.Errorf("reasons lack %q:\n%s", s, all)
				}
			}
			for _, s := range c.noReason {
				if strings.Contains(all, s) {
					t.Errorf("reasons contain %q:\n%s", s, all)
				}
			}
		})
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

// max/min of an attribute whose expr is decreasing (cpuPercent = 100 - idle)
// swap on the Datadog metric: the New Relic maximum is the metric's minimum.
func TestDecreasingTransformSwapsExtremes(t *testing.T) {
	cases := []struct {
		name, viz, nrql string
		query           string
		aggregator      string // "" = no scalar aggregator expected
		formula         string
	}{
		{"toplist max", "viz.bar", "SELECT max(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago",
			"min:system.cpu.idle{*} by {host}", "min", "(100 - query1)"},
		{"billboard min", "viz.billboard", "SELECT min(cpuPercent) FROM SystemSample SINCE 1 hour ago",
			"max:system.cpu.idle{*}", "max", "(100 - query1)"},
		{"timeseries max", "viz.line", "SELECT max(cpuPercent) FROM SystemSample TIMESERIES 5 minutes SINCE 1 hour ago",
			"min:system.cpu.idle{*}.rollup(min, 300)", "", "(100 - query1)"},
		{"timeseries min memory", "viz.line", "SELECT min(memoryUsedPercent) FROM SystemSample TIMESERIES 5 minutes SINCE 1 hour ago",
			"max:system.mem.pct_usable{*}.rollup(max, 300)", "", "(100 - query1 * 100)"},
		{"average is unchanged", "viz.bar", "SELECT average(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago",
			"avg:system.cpu.idle{*} by {host}", "avg", "(100 - query1)"},
		{"increasing disk is unchanged", "viz.bar", "SELECT max(diskUsedPercent) FROM SystemSample FACET hostname SINCE 1 hour ago",
			"max:system.disk.in_use{*} by {host}", "max", "(query1 * 100)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("1", c.viz, "W", c.nrql))
			req := requestOf(t, r)
			qs, _ := json.Marshal(req["queries"])
			var queries []map[string]any
			_ = json.Unmarshal(qs, &queries)
			if len(queries) != 1 || queries[0]["query"] != c.query {
				t.Fatalf("queries = %s, want query %q", qs, c.query)
			}
			agg, _ := queries[0]["aggregator"].(string)
			if agg != c.aggregator {
				t.Errorf("aggregator = %q, want %q", agg, c.aggregator)
			}
			fs, _ := json.Marshal(req["formulas"])
			if !strings.Contains(string(fs), `"formula":"`+c.formula+`"`) {
				t.Errorf("formulas = %s, want %s", fs, c.formula)
			}
		})
	}
}

// max/min of an infrastructure gauge carry the sample-interval warning, in
// dashboards and alerts; average, latest, percentiles and APM data do not.
func TestSampledPeakWarning(t *testing.T) {
	const marker = "peaks of a sampled gauge depend on"
	has := func(reasons []string) bool {
		for _, r := range reasons {
			if strings.HasPrefix(r, PrefixWarn) && strings.Contains(r, marker) {
				return true
			}
		}
		return false
	}
	cases := []struct {
		nrql string
		warn bool
	}{
		{"SELECT max(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago", true},
		{"SELECT min(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago", true},
		{"SELECT max(diskUsedPercent) FROM StorageSample FACET hostname SINCE 1 hour ago", true},
		{"SELECT min(diskUsedPercent) FROM StorageSample FACET hostname SINCE 1 hour ago", true},
		{"SELECT max(cpuPercent) FROM SystemSample TIMESERIES 5 minutes SINCE 1 hour ago", true},
		{"SELECT average(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago", false},
		{"SELECT sum(diskUsedBytes) FROM StorageSample FACET hostname SINCE 1 hour ago", false},
		{"SELECT latest(cpuPercent) FROM SystemSample FACET hostname SINCE 1 hour ago", false},
		{"SELECT max(duration) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago", false},
		{"SELECT min(duration) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago", false},
	}
	for _, c := range cases {
		r := oneWidget(t, wdg("1", "viz.bar", "W", c.nrql))
		if got := has(r.Reasons); got != c.warn {
			t.Errorf("%s: warning = %v, want %v (%v)", c.nrql, got, c.warn, r.Reasons)
		}
		if c.warn && r.Status != StatusAutoWarn {
			t.Errorf("%s: status = %s, want %s", c.nrql, r.Status, StatusAutoWarn)
		}
	}
	// alerts
	for _, q := range []string{"max(cpuPercent) FROM SystemSample", "min(cpuPercent) FROM SystemSample", "max(diskUsedPercent) FROM StorageSample", "min(diskUsedPercent) FROM StorageSample"} {
		r := tr(t, rule("SELECT "+q))
		if !has(r.Reasons) || r.Status != StatusAutoWarn {
			t.Errorf("alert %s: status %s, reasons %v", q, r.Status, r.Reasons)
		}
	}
	for _, q := range []string{"average(cpuPercent) FROM SystemSample", "max(duration) FROM Transaction WHERE appName = 'api-gateway'"} {
		if r := tr(t, rule("SELECT "+q)); has(r.Reasons) {
			t.Errorf("alert %s: unexpected warning %v", q, r.Reasons)
		}
	}
}

func TestDashboardMountPointWarn(t *testing.T) {
	r := oneWidget(t, wdg("1", "viz.table", "T", "SELECT latest(diskUsedPercent) FROM StorageSample FACET hostname, mountPoint SINCE 1 hour ago"))
	all := strings.Join(r.Reasons, "\n")
	if r.Status != StatusAutoWarn || !strings.Contains(all, "warn: mountPoint maps to Datadog's device tag") {
		t.Errorf("status = %s, reasons %v", r.Status, r.Reasons)
	}
	r = oneWidget(t, wdg("2", "viz.table", "T", "SELECT latest(diskUsedPercent) FROM StorageSample FACET hostname SINCE 1 hour ago"))
	if strings.Contains(strings.Join(r.Reasons, "\n"), "use_mount") {
		t.Errorf("unexpected warning without mountPoint: %v", r.Reasons)
	}
}

// memoryUsedBytes is an arithmetic of two metrics (total - usable): every
// operand becomes its own query with the same aggregator, scope and group-by,
// and the formula composes with the NRQL arithmetic around it.
func TestMultiMetricAttributeDashboard(t *testing.T) {
	type q struct{ name, query, aggregator string }
	cases := []struct {
		name, viz, nrql string
		queries         []q
		formulas        []string
	}{
		{"timeseries with outer arithmetic", "viz.line",
			"SELECT average(memoryUsedBytes) / 1e9 AS 'used GB' FROM SystemSample WHERE hostname IN ('Crusader','docker-desktop') FACET hostname TIMESERIES AUTO",
			[]q{{"query1", "avg:system.mem.total{host IN (Crusader,docker-desktop)} by {host}", ""},
				{"query2", "avg:system.mem.usable{host IN (Crusader,docker-desktop)} by {host}", ""}},
			[]string{"((query1 - query2) / 1000000000)"}},
		{"timeseries rollup applies to each operand", "viz.line",
			"SELECT average(memoryUsedBytes) FROM SystemSample TIMESERIES 5 minutes SINCE 1 hour ago",
			[]q{{"query1", "avg:system.mem.total{*}.rollup(avg, 300)", ""}, {"query2", "avg:system.mem.usable{*}.rollup(avg, 300)", ""}},
			[]string{"(query1 - query2)"}},
		{"billboard latest reads both with last", "viz.billboard",
			"SELECT latest(memoryUsedBytes) FROM SystemSample WHERE hostname = 'Crusader' SINCE 1 hour ago",
			[]q{{"query1", "avg:system.mem.total{host:Crusader}", "last"}, {"query2", "avg:system.mem.usable{host:Crusader}", "last"}},
			[]string{"(query1 - query2)"}},
		{"billboard average", "viz.billboard",
			"SELECT average(memoryUsedBytes) FROM SystemSample SINCE 1 hour ago",
			[]q{{"query1", "avg:system.mem.total{*}", "avg"}, {"query2", "avg:system.mem.usable{*}", "avg"}},
			[]string{"(query1 - query2)"}},
		{"sum distributes", "viz.billboard",
			"SELECT sum(memoryUsedBytes) FROM SystemSample SINCE 1 hour ago",
			[]q{{"query1", "sum:system.mem.total{*}", "sum"}, {"query2", "sum:system.mem.usable{*}", "sum"}},
			[]string{"(query1 - query2)"}},
		// numbering stays right when several SELECT items add queries
		{"two select items", "viz.line",
			"SELECT average(memoryUsedBytes) / 1e9 AS 'GB', average(cpuPercent), average(memoryTotalBytes) FROM SystemSample FACET hostname TIMESERIES AUTO",
			[]q{{"query1", "avg:system.mem.total{*} by {host}", ""}, {"query2", "avg:system.mem.usable{*} by {host}", ""},
				{"query3", "avg:system.cpu.idle{*} by {host}", ""}, {"query4", "avg:system.mem.total{*} by {host}", ""}},
			[]string{"((query1 - query2) / 1000000000)", "(100 - query3)", "query4"}},
		{"cpu before memory", "viz.line",
			"SELECT average(cpuPercent), average(memoryUsedBytes) FROM SystemSample FACET hostname TIMESERIES AUTO",
			[]q{{"query1", "avg:system.cpu.idle{*} by {host}", ""}, {"query2", "avg:system.mem.total{*} by {host}", ""}, {"query3", "avg:system.mem.usable{*} by {host}", ""}},
			[]string{"(100 - query1)", "(query2 - query3)"}},
		{"used as a share of total", "viz.line",
			"SELECT average(memoryUsedBytes) / average(memoryTotalBytes) * 100 FROM SystemSample TIMESERIES AUTO",
			[]q{{"query1", "avg:system.mem.total{*}", ""}, {"query2", "avg:system.mem.usable{*}", ""}, {"query3", "avg:system.mem.total{*}", ""}},
			[]string{"(((query1 - query2) / query3) * 100)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("1", c.viz, "W", c.nrql))
			if r.Status != StatusAuto && r.Status != StatusAutoWarn {
				t.Fatalf("status = %s: %v", r.Status, r.Reasons)
			}
			req := requestOf(t, r)
			qb, _ := json.Marshal(req["queries"])
			var queries []map[string]any
			_ = json.Unmarshal(qb, &queries)
			if len(queries) != len(c.queries) {
				t.Fatalf("queries = %s, want %d", qb, len(c.queries))
			}
			for i, want := range c.queries {
				got := queries[i]
				agg, _ := got["aggregator"].(string)
				if got["name"] != want.name || got["query"] != want.query || agg != want.aggregator {
					t.Errorf("query %d = %v, want %+v", i+1, got, want)
				}
			}
			fb, _ := json.Marshal(req["formulas"])
			var formulas []map[string]any
			_ = json.Unmarshal(fb, &formulas)
			if len(formulas) != len(c.formulas) {
				t.Fatalf("formulas = %s, want %v", fb, c.formulas)
			}
			for i, want := range c.formulas {
				if formulas[i]["formula"] != want {
					t.Errorf("formula %d = %v, want %s", i+1, formulas[i]["formula"], want)
				}
			}
		})
	}
}

// max/min of an arithmetic of metrics is not the arithmetic of the max/min, so
// it is refused instead of translated into a plausible wrong number.
func TestMultiMetricAttributeExtremesAreManual(t *testing.T) {
	for _, fn := range []string{"max", "min"} {
		r := oneWidget(t, wdg("1", "viz.billboard", "W", "SELECT "+fn+"(memoryUsedBytes) FROM SystemSample SINCE 1 hour ago"))
		all := strings.Join(r.Reasons, "\n")
		if r.Status != StatusManual || !strings.Contains(all, "several metrics") || !strings.Contains(all, "system.mem.total, system.mem.usable") {
			t.Errorf("%s: status = %s, reasons %v", fn, r.Status, r.Reasons)
		}
	}
}
