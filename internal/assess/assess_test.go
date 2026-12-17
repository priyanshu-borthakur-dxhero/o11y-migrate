package assess

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

const secretToken = "SECRETTOKEN0123456789abcdef"

func widget(id, viz, title string, nrql ...string) model.Widget {
	w := model.Widget{ID: id, Title: title, Visualization: viz, Layout: model.Layout{Column: 1, Row: 1, Width: 4, Height: 3}}
	for _, q := range nrql {
		w.Queries = append(w.Queries, model.Query{AccountIDs: []int64{1}, NRQL: q})
	}
	return w
}

func term(v float64) []model.Threshold {
	return []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: v, ThresholdDuration: 300}}
}

// fixture is a small account: 5 widgets in 2 dashboards, 3 conditions, a
// workflow and two destinations. Expected readiness:
//
//	widgets: 2 auto (billboard, markdown), 4 manual (scatter, Foo x2, Bar)
//	conditions: static on Transaction (converts), OUTLIER (manual), static on Foo (manual)
func fixture() *model.Inventory {
	const good = "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago"
	md := widget("w5", "viz.markdown", "Notes")
	md.Markdown = "hello"
	return &model.Inventory{
		Source: "newrelic", Region: "US", AccountID: 42,
		CapturedAt: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
		Entities: []model.Entity{
			{GUID: "g1", Name: "api-gateway", Type: "APM_APPLICATION_ENTITY", Domain: "APM", Permalink: "https://one.newrelic.com/redirect/entity/g1",
				Tags: map[string][]string{"language": {"java"}, "agentVersion": {"9.6.0"}, "env": {"demo"}, "version": {"1.0"}, "noise": {"x"}}},
			{GUID: "g2", Name: "crusader", Type: "INFRASTRUCTURE_HOST_ENTITY", Domain: "INFRA", Tags: map[string][]string{"operatingSystem": {"windows"}}},
			{GUID: "g3", Name: "web", Type: "BROWSER_APPLICATION_ENTITY", Domain: "BROWSER"},
			{GUID: "g4", Name: "Dash A", Type: "DASHBOARD_ENTITY", Domain: "VIZ"},
		},
		Dashboards: []model.Dashboard{
			{GUID: "dA", Name: "Dash A", Permalink: "https://one.newrelic.com/redirect/entity/dA", Pages: []model.Page{{GUID: "pA", Name: "Main", Widgets: []model.Widget{
				widget("w1", "viz.billboard", "Requests", good),
				widget("w2", "viz.scatter", "Scatter", good),
				widget("w3", "viz.billboard", "Foo count", "SELECT count(*) FROM Foo SINCE 1 hour ago"),
				widget("w4", "viz.line", "Foo trend", "SELECT count(*) FROM Foo TIMESERIES SINCE 1 hour ago"),
				md,
			}}}, Variables: []model.Variable{{Name: "v", Type: "STRING"}}},
			{GUID: "dB", Name: "Dash B", Pages: []model.Page{{GUID: "pB", Name: "", Widgets: []model.Widget{
				widget("w6", "viz.billboard", "Bar count", "SELECT count(*) FROM Bar SINCE 1 hour ago"),
			}}}},
		},
		Policies: []model.AlertPolicy{{ID: "p1", Name: "Prod", IncidentPreference: "PER_POLICY"}},
		Rules: []model.AlertRule{
			{ID: "c1", PolicyID: "p1", Name: "Throughput", Enabled: true, Type: "STATIC", NRQL: "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway'", Terms: term(10)},
			{ID: "c2", PolicyID: "p1", Name: "Outlier", Enabled: false, Type: "OUTLIER", NRQL: "SELECT count(*) FROM Transaction FACET appName", Terms: term(1)},
			{ID: "c3", PolicyID: "p1", Name: "Foo errors", Enabled: true, Type: "STATIC", NRQL: "SELECT count(*) FROM Foo", Terms: term(1)},
		},
		Workflows: []model.Workflow{{ID: "wf1", Name: "Route prod", Enabled: true, PolicyIDs: []string{"p1"}, TargetIDs: []string{"d1", "d2"},
			Filters: []model.WorkflowFilter{{Attribute: "priority", Operator: "EQUAL", Values: []string{"CRITICAL"}}}}},
		Destinations: []model.NotifyTarget{
			{ID: "d1", Name: "QA mail", Kind: "EMAIL", Address: "qa@example.invalid"},
			{ID: "d2", Name: "Hook", Kind: "WEBHOOK", Address: "https://hooks.example.com/services/" + secretToken + "?token=abc"},
		},
	}
}

func build(t *testing.T, inv *model.Inventory, cat *mapping.Catalog) *Assessment {
	t.Helper()
	if cat == nil {
		cat = mapping.MustDefault()
	}
	return Build(Input{
		Inventory: inv, Results: tdd.TranslateAll(inv, cat), Dashboards: tdd.TranslateDashboards(inv, cat),
		Catalog: cat, CatalogSource: "default", ToolVersion: "test", GeneratedAt: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC),
	})
}

func readiness(a *Assessment, cat string) Readiness {
	for _, r := range a.Readiness {
		if r.Category == cat {
			return r
		}
	}
	return Readiness{}
}

func TestCountsAndReadiness(t *testing.T) {
	a := build(t, fixture(), nil)
	if a.Account.ID != 42 || a.Account.Region != "US" || a.Account.CatalogSource != "default" || a.Account.ToolVersion != "test" {
		t.Errorf("account = %+v", a.Account)
	}
	c := a.Counts
	if c.Services != 1 || c.Hosts != 1 || c.BrowserApps != 1 || c.Dashboards != 2 || c.Widgets != 6 || c.Conditions != 3 || c.Policies != 1 || c.Workflows != 1 || c.Destinations != 2 {
		t.Errorf("counts = %+v", c)
	}
	if len(a.Entities) != 3 {
		t.Errorf("entities = %d, want 3 (the dashboard entity is listed under Dashboards)", len(a.Entities))
	}
	if len(a.Dashboards) != 2 || len(a.Widgets) != 6 || len(a.Conditions) != 3 {
		t.Fatalf("rows: %d dashboards, %d widgets, %d conditions", len(a.Dashboards), len(a.Widgets), len(a.Conditions))
	}
	w := readiness(a, "Dashboard widgets")
	if w.Total != 6 || w.Auto != 2 || w.Manual != 4 || w.Review != 0 {
		t.Errorf("widget readiness = %+v", w)
	}
	cond := readiness(a, "Alert conditions")
	if cond.Total != 3 || cond.Manual != 2 || cond.Auto+cond.Review != 1 {
		t.Errorf("condition readiness = %+v", cond)
	}
	d := readiness(a, "Dashboards")
	if d.Total != 2 || d.Manual != 2 {
		t.Errorf("dashboard readiness = %+v (both dashboards have a manual widget)", d)
	}
	if p := w.Pct(w.Manual); p < 66.6 || p > 66.7 {
		t.Errorf("Pct = %v", p)
	}
	if (Readiness{}).Pct(0) != 0 {
		t.Error("Pct of an empty category must be 0")
	}
	// per dashboard counts
	var da Dashboard
	for _, x := range a.Dashboards {
		if x.Name == "Dash A" {
			da = x
		}
	}
	if da.Widgets != 5 || da.Auto != 2 || da.Manual != 3 || da.Variables != 1 || da.Pages != 1 || da.Link == "" {
		t.Errorf("Dash A = %+v", da)
	}
	// entity details
	var svc Entity
	for _, e := range a.Entities {
		if e.Kind == "Service" {
			svc = e
		}
	}
	if svc.Language != "java" || svc.AgentVersion != "9.6.0" || svc.Env != "demo" || !strings.Contains(svc.KeyTags, "version=1.0") || strings.Contains(svc.KeyTags, "noise") {
		t.Errorf("service = %+v", svc)
	}
}

func TestWidgetAndConditionRows(t *testing.T) {
	a := build(t, fixture(), nil)
	var foo Widget
	for _, w := range a.Widgets {
		if w.Title == "Foo count" {
			foo = w
		}
	}
	if foo.Dashboard != "Dash A" || foo.Page != "Main" || foo.Viz != "viz.billboard" || foo.Status != tdd.StatusManual ||
		strings.Join(foo.EventTypes, ",") != "Foo" || len(foo.Reasons) == 0 {
		t.Errorf("widget = %+v", foo)
	}
	for _, w := range a.Widgets {
		if w.Dashboard == "Dash B" && w.Page != "page 1" {
			t.Errorf("an unnamed page is shown as %q, want \"page 1\"", w.Page)
		}
	}
	var out Condition
	for _, c := range a.Conditions {
		if c.Name == "Outlier" {
			out = c
		}
	}
	if out.Policy != "Prod" || out.Type != "OUTLIER" || out.Enabled || out.Status != tdd.StatusManual ||
		len(out.Workflows) != 1 || out.Workflows[0] != "Route prod" || len(out.Thresholds) != 1 || !strings.Contains(out.Thresholds[0], "above") {
		t.Errorf("condition = %+v", out)
	}
	if len(a.Policies) != 1 || a.Policies[0].Conditions != 3 || a.Policies[0].Manual != 2 {
		t.Errorf("policies = %+v", a.Policies)
	}
	if len(a.Workflows) != 1 || len(a.Workflows[0].Destinations) != 2 || len(a.Workflows[0].Filters) != 1 {
		t.Errorf("workflows = %+v", a.Workflows)
	}
}

func TestEventTypes(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"SELECT count(*) FROM Transaction"}, "Transaction"},
		{[]string{"SELECT count(*) FROM Transaction, TransactionError"}, "Transaction,TransactionError"},
		{[]string{"SELECT count(*) FROM (SELECT * FROM Span WHERE a = 1)"}, "Span"},
		{[]string{"SELECT count(*) FROM Log", "SELECT count(*) FROM Log", "FROM PageView SELECT count(*)"}, "Log,PageView"},
		{[]string{"SELECT count(*) FROM Metric WHERE appName IN ({{app}})"}, "Metric"},
		{[]string{"SELEKT oops FROM Broken"}, "Broken"},
		{nil, ""},
		{[]string{""}, ""},
	}
	for _, tc := range cases {
		if got := strings.Join(EventTypes(tc.in...), ","); got != tc.want {
			t.Errorf("EventTypes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBlockerRanking(t *testing.T) {
	a := build(t, fixture(), nil)
	if len(a.Blockers) != 4 {
		for _, b := range a.Blockers {
			t.Logf("%+v", b)
		}
		t.Fatalf("blockers = %d, want 4", len(a.Blockers))
	}
	top := a.Blockers[0]
	if top.Kind != tdd.BlockerEventType || top.Name != "Foo" || top.Widgets != 2 || top.Conditions != 1 || top.Total() != 3 {
		t.Errorf("top blocker = %+v, want event type Foo blocking 2 widgets and 1 condition", top)
	}
	if !strings.Contains(top.Label, "Foo") || top.Remedy == "" {
		t.Errorf("label/remedy = %q / %q", top.Label, top.Remedy)
	}
	if len(top.Examples) != 3 || !strings.Contains(strings.Join(top.Examples, ";"), "Prod / Foo errors") || !strings.Contains(strings.Join(top.Examples, ";"), "Dash A / Foo count") {
		t.Errorf("examples = %v", top.Examples)
	}
	// ties (1 each) are ordered by label
	var rest []string
	for _, b := range a.Blockers[1:] {
		if b.Total() != 1 {
			t.Errorf("blocker %q blocks %d, want 1", b.Label, b.Total())
		}
		rest = append(rest, b.Label)
	}
	want := []string{"Alert condition type not supported: OUTLIER", "Event type not in the mapping catalog: Bar", "Widget type has no Datadog widget: viz.scatter"}
	if strings.Join(rest, "|") != strings.Join(want, "|") {
		t.Errorf("tail = %v, want %v", rest, want)
	}
	if got := a.TopBlockers(2); len(got) != 2 || got[0].Name != "Foo" {
		t.Errorf("TopBlockers(2) = %+v", got)
	}
	if got := a.TopBlockers(10); len(got) != 4 {
		t.Errorf("TopBlockers(10) = %d", len(got))
	}
}

func TestBlockerFallbackGroupsByNormalisedReason(t *testing.T) {
	a := &Assessment{
		Widgets: []Widget{
			{Dashboard: "D", Title: "a", Status: tdd.StatusManual, Reasons: []string{`manual: attribute "x1" of Foo is odd (NRQL: SELECT 1)`, "note: ignored"}},
			{Dashboard: "D", Title: "b", Status: tdd.StatusManual, Reasons: []string{`manual: attribute "y2" of Foo is odd (NRQL: SELECT 22)`}},
			{Dashboard: "D", Title: "c", Status: tdd.StatusManual},
			{Dashboard: "D", Title: "ok", Status: tdd.StatusAuto, Reasons: []string{`manual: never counted`}},
		},
	}
	a.buildBlockers()
	if len(a.Blockers) != 2 {
		t.Fatalf("blockers = %+v", a.Blockers)
	}
	if b := a.Blockers[0]; b.Kind != "text" || b.Widgets != 2 || b.Label != `attribute … of Foo is odd` {
		t.Errorf("first = %+v", b)
	}
	if b := a.Blockers[1]; b.Name != "unclassified" || b.Widgets != 1 {
		t.Errorf("second = %+v", b)
	}
}

func TestNormalizeReason(t *testing.T) {
	cases := map[string]string{
		`manual: visualization "viz.x" has no Datadog widget mapping`:                                                        `visualization … has no Datadog widget mapping`,
		`manual: percentile 99.9 is not available (NRQL: SELECT percentile(duration, 99.9) FROM Transaction)`:                `percentile N is not available`,
		`manual: no standard Datadog widget form (histogram() ceiling is not a number) and no DDSQL draft either (whatever)`: `histogram() ceiling is not a number`,
		`manual: the query uses variable {{app}}, which is not defined`:                                                      `the query uses variable {{…}}, which is not defined`,
	}
	for in, want := range cases {
		if got := NormalizeReason(in); got != want {
			t.Errorf("NormalizeReason(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEffortMaths(t *testing.T) {
	cat := mapping.MustDefault()
	cat.Defaults.Assessment.Minutes = mapping.AssessmentMinutes{Auto: 1, AutoWarn: 5, AutoDDSQL: 7, Manual: 30}
	a := build(t, fixture(), cat)

	// Independent count from the translation results.
	var ws, cs = map[tdd.Status]int{}, map[tdd.Status]int{}
	for _, d := range tdd.TranslateDashboards(fixture(), cat) {
		for _, w := range d.Widgets() {
			ws[w.Status]++
		}
	}
	for _, r := range tdd.TranslateAll(fixture(), cat) {
		cs[r.Status]++
	}
	w := Weights{Auto: 1, AutoWarn: 5, AutoDDSQL: 7, Manual: 30}
	wantW := float64(ws[tdd.StatusAuto])*w.Auto + float64(ws[tdd.StatusAutoWarn])*w.AutoWarn + float64(ws[tdd.StatusAutoDDSQL])*w.AutoDDSQL + float64(ws[tdd.StatusManual])*w.Manual
	wantC := float64(cs[tdd.StatusAuto])*w.Auto + float64(cs[tdd.StatusAutoWarn])*w.AutoWarn + float64(cs[tdd.StatusAutoDDSQL])*w.AutoDDSQL + float64(cs[tdd.StatusManual])*w.Manual
	if wantW != 2*1+4*30 {
		t.Fatalf("fixture drifted: widget minutes = %v, want 122", wantW)
	}
	if a.Effort.Weights != w {
		t.Errorf("weights = %+v", a.Effort.Weights)
	}
	if len(a.Effort.Lines) != 2 || a.Effort.Lines[0].Category != "Dashboard widgets" || a.Effort.Lines[1].Category != "Alert conditions" {
		t.Fatalf("lines = %+v", a.Effort.Lines)
	}
	if a.Effort.Lines[0].Minutes != wantW || a.Effort.Lines[1].Minutes != wantC {
		t.Errorf("minutes = %v / %v, want %v / %v", a.Effort.Lines[0].Minutes, a.Effort.Lines[1].Minutes, wantW, wantC)
	}
	if a.Effort.Minutes != wantW+wantC || a.Effort.Hours() != (wantW+wantC)/60 {
		t.Errorf("total = %v minutes, %v hours", a.Effort.Minutes, a.Effort.Hours())
	}
	if l := a.Effort.Lines[0]; l.Items != 6 || l.Manual != 4 || l.Auto != 2 || l.Hours() != wantW/60 {
		t.Errorf("widget line = %+v", l)
	}
	// Weights come from the catalog: the default catalog gives different minutes.
	d := build(t, fixture(), nil)
	if d.Effort.Weights != mapping.MustDefault().Defaults.Assessment.Minutes || d.Effort.Minutes == a.Effort.Minutes {
		t.Errorf("default effort = %+v", d.Effort)
	}
}

func TestDefaultWeightsAreSet(t *testing.T) {
	m := mapping.MustDefault().Defaults.Assessment.Minutes
	if m.Auto != 2 || m.AutoWarn != 10 || m.AutoDDSQL != 20 || m.Manual != 45 {
		t.Errorf("default weights = %+v, want 2/10/20/45", m)
	}
}

func TestAssessmentMinutesOverride(t *testing.T) {
	cat, err := mapping.LoadWithOverride(strings.NewReader("defaults:\n  assessment:\n    minutes:\n      manual: 60\n"))
	if err != nil {
		t.Fatal(err)
	}
	m := cat.Defaults.Assessment.Minutes
	if m.Manual != 60 || m.Auto != 2 || m.AutoWarn != 10 {
		t.Errorf("override merged = %+v (only manual should change)", m)
	}
}

func TestBucketOf(t *testing.T) {
	for s, want := range map[tdd.Status]Bucket{
		tdd.StatusAuto: BucketAuto, tdd.StatusAutoWarn: BucketReview, tdd.StatusAutoDDSQL: BucketReview, tdd.StatusManual: BucketManual,
	} {
		if got := BucketOf(s); got != want {
			t.Errorf("BucketOf(%s) = %s, want %s", s, got, want)
		}
	}
}

func TestEmptyInventory(t *testing.T) {
	a := Build(Input{})
	if len(a.Readiness) != 3 || a.Effort.Minutes != 0 || len(a.Blockers) != 0 || len(a.NotAssessed) == 0 {
		t.Errorf("%+v", a)
	}
	if _, err := a.XLSX(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := a.HTML(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "No dashboards discovered") {
		t.Error("empty state missing")
	}
}

func TestNotAssessedList(t *testing.T) {
	var all []string
	for _, n := range NotAssessedItems() {
		all = append(all, strings.ToLower(n.Item))
	}
	joined := strings.Join(all, "|")
	for _, want := range []string{"slos", "synthetic", "ingest", "mobile", "cloud integrations", "kubernetes clusters", "log parsing", "users and teams"} {
		if !strings.Contains(joined, want) {
			t.Errorf("not-assessed list lacks %q", want)
		}
	}
}

// ---- HTML -------------------------------------------------------------------

func renderHTML(t *testing.T, a *Assessment) string {
	t.Helper()
	var buf bytes.Buffer
	if err := a.HTML(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestHTMLEscapesAndMasks(t *testing.T) {
	inv := fixture()
	inv.Dashboards[0].Name = `Dash <script>alert("x")</script>`
	inv.Dashboards[0].Pages[0].Widgets[0].Title = `"><img src=x onerror=alert(1)>`
	inv.Dashboards[0].Pages[0].Widgets[0].Queries[0].NRQL += " /* <b>bold</b> */"
	inv.Rules[0].Name = `<svg onload=alert(2)>`
	inv.Entities[0].Name = `<i>svc</i>`
	inv.Destinations[0].Name = `<u>mail</u>`
	a := build(t, inv, nil)
	out := renderHTML(t, a)

	for _, bad := range []string{"<script", "<img src=x", "<svg onload", "<i>svc", "<u>mail", "<b>bold", "onerror=alert(1)>"} {
		if strings.Contains(out, bad) {
			t.Errorf("HTML contains unescaped %q", bad)
		}
	}
	for _, want := range []string{"&lt;script&gt;alert(", "&lt;svg onload=alert(2)&gt;", "&lt;i&gt;svc&lt;/i&gt;"} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML lacks escaped %q", want)
		}
	}
	if strings.Contains(out, secretToken) || strings.Contains(out, "token=abc") {
		t.Error("destination address is not masked")
	}
	if !strings.Contains(out, "https://hooks.example.com/services/***") && !strings.Contains(out, "hooks.example.com/***") {
		t.Errorf("masked address missing:\n%s", grepLines(out, "hooks.example.com"))
	}
	if !strings.Contains(out, "qa@example.invalid") {
		t.Error("e-mail address should be shown (the existing mask keeps it)")
	}
	if strings.Count(strings.ToLower(out), "<script") != 0 || strings.Contains(out, "http://") && strings.Contains(out, "src=") {
		t.Error("the page must have no script and load nothing")
	}
	if !strings.Contains(out, "default-src 'none'") {
		t.Error("CSP missing")
	}
	if !strings.Contains(out, "@page") || !strings.Contains(out, "landscape") || !strings.Contains(out, "break-inside: avoid") {
		t.Error("print CSS missing")
	}
}

func grepLines(s, sub string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func TestHTMLContent(t *testing.T) {
	a := build(t, fixture(), nil)
	out := renderHTML(t, a)
	for _, want := range []string{
		"Migration assessment", "account 42", "region US", "Mapping catalog: default",
		"Dashboard widgets", "Alert conditions", "Effort estimate", "Weights", "Minutes per item",
		"Event type not in the mapping catalog: Foo", "Not assessed", "SLOs / service levels",
		"st-manual", "Dash A", "Route prod",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	// effort total shown
	if !strings.Contains(out, "<b>"+formatOne(a.Effort.Hours())+"</b>") {
		t.Errorf("total hours %s not shown", formatOne(a.Effort.Hours()))
	}
	// the bars carry real percentages
	if !strings.Contains(out, `style="width:66.7%"`) {
		t.Errorf("readiness bar lacks the widget manual share:\n%s", grepLines(out, "class=\"bar\""))
	}
}

func formatOne(f float64) string { return fmt.Sprintf("%.1f", f) }

// ---- Excel ------------------------------------------------------------------

type sheetData struct {
	names []string
	rows  map[string][][]string
	raw   map[string]string
}

func readXLSX(t *testing.T, data []byte) sheetData {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a valid zip: %v", err)
	}
	parts := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		parts[f.Name] = string(b)
		d := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := d.Token(); err != nil {
				if err != io.EOF {
					t.Fatalf("%s does not parse as XML: %v", f.Name, err)
				}
				break
			}
		}
	}
	var wb struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal([]byte(parts["xl/workbook.xml"]), &wb); err != nil {
		t.Fatal(err)
	}
	sd := sheetData{rows: map[string][][]string{}, raw: map[string]string{}}
	for i, s := range wb.Sheets {
		sd.names = append(sd.names, s.Name)
		name := "xl/worksheets/sheet" + string(rune('1'+i)) + ".xml"
		sd.raw[s.Name] = parts[name]
		var ws struct {
			Rows []struct {
				Cells []struct {
					Ref  string `xml:"r,attr"`
					Type string `xml:"t,attr"`
					V    string `xml:"v"`
					T    string `xml:"is>t"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.Unmarshal([]byte(parts[name]), &ws); err != nil {
			t.Fatal(err)
		}
		for _, r := range ws.Rows {
			var row []string
			for _, c := range r.Cells {
				if c.Type == "inlineStr" {
					row = append(row, c.T)
				} else {
					row = append(row, c.V)
				}
			}
			sd.rows[s.Name] = append(sd.rows[s.Name], row)
		}
	}
	return sd
}

func TestXLSXStructure(t *testing.T) {
	inv := fixture()
	inv.Rules[0].Name = `=HYPERLINK("http://evil.example","x")`
	inv.Dashboards[0].Pages[0].Widgets[0].Title = "+SUM(1)\x01"
	a := build(t, inv, nil)
	data, err := a.XLSX()
	if err != nil {
		t.Fatal(err)
	}
	sd := readXLSX(t, data)
	wantNames := []string{"Summary", "Entities", "Dashboards", "Widgets", "Alert conditions", "Policies & workflows", "Destinations", "Blockers"}
	if strings.Join(sd.names, "|") != strings.Join(wantNames, "|") {
		t.Fatalf("sheets = %v", sd.names)
	}
	for _, n := range sd.names {
		if len([]rune(n)) > 31 || strings.ContainsAny(n, `[]:*?/\`) {
			t.Errorf("bad sheet name %q", n)
		}
	}
	// Widgets: header, notes column last and empty, a known row.
	wr := sd.rows["Widgets"]
	if len(wr) != 1+6 {
		t.Fatalf("widgets rows = %d", len(wr))
	}
	hdr := wr[0]
	if hdr[0] != "Dashboard" || hdr[len(hdr)-1] != NotesHeader {
		t.Errorf("widgets header = %v", hdr)
	}
	found := false
	for _, r := range wr[1:] {
		if r[2] == "Foo count" {
			found = true
			if r[0] != "Dash A" || r[3] != "viz.billboard" || r[5] != "Foo" || r[6] != "manual" || !strings.Contains(r[8], "Foo") {
				t.Errorf("row = %q", r)
			}
		}
	}
	if !found {
		t.Error("known widget row missing")
	}
	cr := sd.rows["Alert conditions"]
	if cr[0][0] != "Policy" || cr[0][len(cr[0])-1] != NotesHeader || len(cr) != 4 {
		t.Errorf("conditions = %v", cr)
	}
	// Formula-looking text is an inline string, never a formula.
	raw := sd.raw["Alert conditions"]
	if !strings.Contains(raw, `t="inlineStr"><is><t xml:space="preserve">=HYPERLINK(`) {
		t.Error("a name starting with = must be stored as an inline string")
	}
	if strings.Contains(raw, "<f>") || strings.Contains(sd.raw["Widgets"], "<f>") {
		t.Error("formula element found")
	}
	if strings.Contains(sd.raw["Widgets"], "\x01") || !strings.Contains(sd.raw["Widgets"], "+SUM(1)") {
		t.Error("control characters must be stripped and the text kept")
	}
	// Filters and frozen headers on table sheets.
	for _, n := range []string{"Entities", "Dashboards", "Widgets", "Alert conditions", "Destinations", "Blockers"} {
		if !strings.Contains(sd.raw[n], "<autoFilter ref=\"A1:") || !strings.Contains(sd.raw[n], `state="frozen"`) {
			t.Errorf("%s lacks autoFilter or frozen header", n)
		}
	}
	// Status cells are coloured by style (green / amber / red).
	if !strings.Contains(sd.raw["Widgets"], ` s="2" t="inlineStr"><is><t xml:space="preserve">auto<`) ||
		!strings.Contains(sd.raw["Widgets"], ` s="4" t="inlineStr"><is><t xml:space="preserve">manual<`) {
		t.Error("status cells are not coloured")
	}
	// Summary content.
	sum := sd.rows["Summary"]
	flat := ""
	for _, r := range sum {
		flat += strings.Join(r, "\t") + "\n"
	}
	for _, want := range []string{"Account id\t42", "Dashboard widgets\t6\t2\t0\t4", "Event type not in the mapping catalog: Foo", "SLOs / service levels", "Weight (minutes per item)"} {
		if !strings.Contains(flat, want) {
			t.Errorf("summary lacks %q\n%s", want, flat)
		}
	}
	// Destinations are masked.
	for _, r := range sd.rows["Destinations"] {
		if strings.Contains(strings.Join(r, " "), secretToken) {
			t.Error("destination address not masked in Excel")
		}
	}
	// Policies & workflows has both tables.
	pw := ""
	for _, r := range sd.rows["Policies & workflows"] {
		pw += strings.Join(r, "\t") + "\n"
	}
	if !strings.Contains(pw, "Prod\tPER_POLICY\t3") || !strings.Contains(pw, "Route prod\tyes") {
		t.Errorf("policies and workflows sheet:\n%s", pw)
	}
}
