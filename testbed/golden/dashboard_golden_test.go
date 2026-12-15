package golden

// Dashboard goldens.
//
//	dashboards/<name>.nr.json  a model.Widget (one widget) or a model.Dashboard
//	                           (has a "pages" key); strictly decoded
//	dashboards/<name>.dd.json  what a DxHero engineer would build by hand in
//	                           Datadog, as a SUBSET: every key present here must
//	                           be present in the translation with the same
//	                           value (arrays must have the same length). Keys
//	                           that start with "_" are directives:
//	                             _status            expected status
//	                             _reasons_contain   substrings in the reasons
//	                             _ddsql_contains    substrings in the DDSQL draft
//
// Widget form: the .dd.json is compared with the widget definition (type,
// time, requests: queries, formulas, group by, conditional formats, sort).
// Dashboard form: the .dd.json is compared with the whole Datadog dashboard
// JSON of each page ("pages": [ {...} ] in page order), with "widgets" entries
// {"definition":..., "layout":..., "_status":...}.
//
// edge-cases.nr.json is the full run over the hand-built edge-case dashboard
// (testbed/newrelic/dashboard_edge_cases.tf); edge-cases.expect.json lists the
// expected status of every widget and variable by title.
//
// As with the alert goldens, the .dd.json files are the oracle. Update one
// only after reading Datadog's widget semantics for the change.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

// subset reports every difference where want is not contained in got.
func subset(want, got any, path string) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: want an object, got %v", path, brief(got))}
		}
		var diffs []string
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, "_") {
				continue
			}
			gv, present := g[k]
			if !present {
				diffs = append(diffs, fmt.Sprintf("%s.%s: missing (want %v)", path, k, brief(w[k])))
				continue
			}
			diffs = append(diffs, subset(w[k], gv, path+"."+k)...)
		}
		return diffs
	case []any:
		g, ok := got.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s: want an array, got %v", path, brief(got))}
		}
		if len(w) != len(g) {
			return []string{fmt.Sprintf("%s: want %d element(s), got %d: %v", path, len(w), len(g), brief(got))}
		}
		var diffs []string
		for i := range w {
			diffs = append(diffs, subset(w[i], g[i], fmt.Sprintf("%s[%d]", path, i))...)
		}
		return diffs
	case string:
		if g, ok := got.(string); ok && normalize(g) == normalize(w) {
			return nil
		}
		return []string{fmt.Sprintf("%s:\n   got  %v\n   want %v", path, brief(got), brief(want))}
	default:
		if fmt.Sprint(got) == fmt.Sprint(want) {
			return nil
		}
		return []string{fmt.Sprintf("%s: got %v, want %v", path, brief(got), brief(want))}
	}
}

func brief(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 400 {
		s = s[:400] + "..."
	}
	return s
}

// roundTrip turns any value into generic JSON (what a Datadog consumer sees).
func roundTrip(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readGeneric(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func strs(v any) []string {
	var out []string
	if a, ok := v.([]any); ok {
		for _, x := range a {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// checkDirectives applies _status, _reasons_contain and _ddsql_contains.
func checkDirectives(t *testing.T, want map[string]any, status tdd.Status, reasons []string, ddsql string) {
	t.Helper()
	if s, ok := want["_status"].(string); ok && string(status) != s {
		t.Errorf("status = %s, want %s\nreasons: %v", status, s, reasons)
	}
	joined := strings.Join(reasons, "\n")
	for _, sub := range strs(want["_reasons_contain"]) {
		if !strings.Contains(joined, sub) {
			t.Errorf("no reason contains %q; reasons:\n%s", sub, joined)
		}
	}
	for _, sub := range strs(want["_ddsql_contains"]) {
		if !strings.Contains(ddsql, sub) {
			t.Errorf("DDSQL draft lacks %q:\n%s", sub, ddsql)
		}
	}
}

func isDashboardJSON(m map[string]any) bool { _, ok := m["pages"]; return ok }

func TestGoldenDashboardPairs(t *testing.T) {
	nrFiles, err := filepath.Glob(filepath.Join("dashboards", "*.nr.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pairs []string
	for _, f := range nrFiles {
		if strings.HasSuffix(f, "edge-cases.nr.json") {
			continue // covered by TestEdgeCasesDashboard
		}
		pairs = append(pairs, f)
	}
	sort.Strings(pairs)
	if len(pairs) < 8 {
		t.Fatalf("need at least 8 golden dashboard pairs, found %d", len(pairs))
	}
	ddFiles, _ := filepath.Glob(filepath.Join("dashboards", "*.dd.json"))
	if len(ddFiles) != len(pairs) {
		t.Fatalf("%d .nr.json pairs but %d .dd.json files; every pair needs both", len(pairs), len(ddFiles))
	}
	cat := mapping.MustDefault()

	for _, nrPath := range pairs {
		name := strings.TrimSuffix(filepath.Base(nrPath), ".nr.json")
		t.Run(name, func(t *testing.T) {
			want := readGeneric(t, filepath.Join("dashboards", name+".dd.json"))
			if isDashboardJSON(readGeneric(t, nrPath)) {
				var d model.Dashboard
				strictDecode(t, nrPath, &d)
				goldenDashboard(t, tdd.TranslateDashboard(d, cat), want)
				return
			}
			var w model.Widget
			strictDecode(t, nrPath, &w)
			d := model.Dashboard{GUID: "GOLDEN-" + name, Name: "Golden", Pages: []model.Page{{GUID: "GOLDEN-" + name + "-p1", Name: "Page", Widgets: []model.Widget{w}}}}
			r := tdd.TranslateDashboard(d, cat)
			if len(r.Pages) != 1 || len(r.Pages[0].Widgets) != 1 {
				t.Fatalf("expected one widget, got %+v", r.Pages)
			}
			wr := r.Pages[0].Widgets[0]
			checkDirectives(t, want, wr.Status, wr.Reasons, wr.DDSQL)
			for _, diff := range subset(want, roundTrip(t, wr.Definition), "widget") {
				t.Error(diff)
			}
			// The widget the page JSON embeds is the same definition.
			doc := roundTrip(t, r.Pages[0].Definition()).(map[string]any)
			ws := doc["widgets"].([]any)
			if len(ws) != 1 {
				t.Fatalf("page JSON has %d widgets", len(ws))
			}
			if diffs := subset(roundTrip(t, wr.Definition), ws[0].(map[string]any)["definition"], "page.widgets[0].definition"); len(diffs) > 0 {
				t.Errorf("page JSON widget differs from the widget result: %v", diffs)
			}
		})
	}
}

// goldenDashboard compares a dashboard-form pair.
func goldenDashboard(t *testing.T, r tdd.DashboardResult, want map[string]any) {
	t.Helper()
	checkDirectives(t, want, r.Status, r.Reasons, "")
	pages, _ := want["pages"].([]any)
	if len(pages) != len(r.Pages) {
		t.Fatalf("want %d page(s), got %d", len(pages), len(r.Pages))
	}
	for i, wp := range pages {
		wpm := wp.(map[string]any)
		p := r.Pages[i]
		checkDirectives(t, wpm, p.Status, p.Reasons, "")
		doc := roundTrip(t, p.Definition())
		for _, diff := range subset(wpm, doc, fmt.Sprintf("pages[%d]", i)) {
			t.Error(diff)
		}
		ws, _ := wpm["widgets"].([]any)
		for j, ww := range ws {
			if j >= len(p.Widgets) {
				break
			}
			wm := ww.(map[string]any)
			checkDirectives(t, wm, p.Widgets[j].Status, p.Widgets[j].Reasons, p.Widgets[j].DDSQL)
		}
		if vs, ok := wpm["_variable_status"].(map[string]any); ok {
			for _, v := range p.Variables {
				if s, ok := vs[v.Name].(string); ok && string(v.Status) != s {
					t.Errorf("variable %s status = %s, want %s (%v)", v.Name, v.Status, s, v.Reasons)
				}
			}
		}
	}
}

// edgeCaseExpect is edge-cases.expect.json.
type edgeCaseExpect struct {
	Status    string            `json:"status"`
	Pages     int               `json:"pages"`
	Variables map[string]string `json:"variables"`
	Widgets   map[string]string `json:"widgets"` // widget title -> status
	Counts    map[string]int    `json:"widgetCounts"`
}

func TestEdgeCasesDashboard(t *testing.T) {
	var d model.Dashboard
	strictDecode(t, filepath.Join("dashboards", "edge-cases.nr.json"), &d)
	var want edgeCaseExpect
	strictDecode(t, filepath.Join("dashboards", "edge-cases.expect.json"), &want)

	r := tdd.TranslateDashboard(d, mapping.MustDefault())
	if string(r.Status) != want.Status {
		t.Errorf("roll-up = %s, want %s", r.Status, want.Status)
	}
	if len(r.Pages) != want.Pages {
		t.Errorf("pages = %d, want %d", len(r.Pages), want.Pages)
	}
	for _, v := range r.Variables {
		if w, ok := want.Variables[v.Name]; !ok {
			t.Errorf("variable %s is not in the expectation file", v.Name)
		} else if string(v.Status) != w {
			t.Errorf("variable %s = %s, want %s\n%v", v.Name, v.Status, w, v.Reasons)
		}
	}
	got := map[string]int{}
	seen := map[string]bool{}
	for _, w := range r.Widgets() {
		got[string(w.Status)]++
		seen[w.Title] = true
		wantSt, ok := want.Widgets[w.Title]
		if !ok {
			t.Errorf("widget %q is not in the expectation file (status %s)", w.Title, w.Status)
			continue
		}
		if string(w.Status) != wantSt {
			t.Errorf("widget %q = %s, want %s\n  %s", w.Title, w.Status, wantSt, strings.Join(w.Reasons, "\n  "))
		}
		// Nothing is dropped silently: a placeholder carries the reason and the NRQL.
		if w.Placeholder() {
			content, _ := w.Definition["content"].(string)
			if !strings.Contains(content, "NOT MIGRATED") {
				t.Errorf("widget %q: placeholder has no NOT MIGRATED text", w.Title)
			}
			for _, q := range w.NRQL {
				if !strings.Contains(content, q) {
					t.Errorf("widget %q: placeholder does not show the original NRQL %q", w.Title, q)
				}
			}
			if len(w.Reasons) == 0 {
				t.Errorf("widget %q: placeholder without a reason", w.Title)
			}
		}
	}
	for title := range want.Widgets {
		if !seen[title] {
			t.Errorf("expected widget %q was not translated", title)
		}
	}
	for st, n := range want.Counts {
		if got[st] != n {
			t.Errorf("%d widget(s) with status %s, want %d (got %v)", got[st], st, n, got)
		}
	}
	total := 0
	for _, p := range d.Pages {
		total += len(p.Widgets)
	}
	if len(r.Widgets()) != total {
		t.Errorf("%d widget results for %d source widgets", len(r.Widgets()), total)
	}
}

// The fixtures of the four testbed dashboards translate without losing a widget
// and with stable output.
func TestTestbedDashboardFixtures(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("dashboards", "fixtures", "*.dashboard.json"))
	if len(files) != 4 {
		t.Fatalf("want 4 testbed dashboard fixtures, found %v", files)
	}
	cat := mapping.MustDefault()
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			var d model.Dashboard
			strictDecode(t, f, &d)
			a := tdd.TranslateDashboard(d, cat)
			b := tdd.TranslateDashboard(d, cat)
			total := 0
			for _, p := range d.Pages {
				total += len(p.Widgets)
			}
			if len(a.Widgets()) != total {
				t.Errorf("%d widget results for %d source widgets", len(a.Widgets()), total)
			}
			for i, p := range a.Pages {
				ja, _ := p.JSON()
				jb, _ := b.Pages[i].JSON()
				if string(ja) != string(jb) {
					t.Errorf("page %q: JSON differs between two runs", p.Title)
				}
			}
			t.Logf("%s: %s", d.Name, tdd.SummarizeDashboards([]tdd.DashboardResult{a}))
		})
	}
}
