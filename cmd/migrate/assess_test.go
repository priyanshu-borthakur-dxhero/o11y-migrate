package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/model"
	"o11y-migrate/internal/snapshot"
	tdd "o11y-migrate/internal/translate/datadog"
)

// assessSnapshot is a verified snapshot of the 12 testbed conditions plus two
// dashboards (one converts, one has manual widgets) and entities.
func assessSnapshot(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testbed", "golden", "testbed_inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv model.Inventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatal(err)
	}
	inv.Region = "US"
	inv.CapturedAt = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	inv.Entities = []model.Entity{
		{GUID: "e1", Name: "api-gateway", Type: "APM_APPLICATION_ENTITY", Domain: "APM", Tags: map[string][]string{"language": {"java"}}},
		{GUID: "e2", Name: "Overview", Type: "DASHBOARD_ENTITY", Domain: "VIZ"},
	}
	w := func(id, viz, title, q string) model.Widget {
		return model.Widget{ID: id, Title: title, Visualization: viz, Layout: model.Layout{Column: 1, Row: 1, Width: 4, Height: 3},
			Queries: []model.Query{{AccountIDs: []int64{1}, NRQL: q}}}
	}
	good := "SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' SINCE 1 hour ago"
	inv.Dashboards = []model.Dashboard{
		{GUID: "dA", Name: "Good", Pages: []model.Page{{GUID: "pA", Name: "Main", Widgets: []model.Widget{w("1", "viz.billboard", "Requests", good)}}}},
		{GUID: "dB", Name: "Mixed", Pages: []model.Page{{GUID: "pB", Name: "Main", Widgets: []model.Widget{
			w("2", "viz.billboard", "Requests", good),
			w("3", "viz.scatter", "Scatter", good),
			w("4", "viz.billboard", "Mystery", "SELECT count(*) FROM Mystery SINCE 1 hour ago"),
		}}}},
	}
	dir := filepath.Join(t.TempDir(), "snap")
	sw, err := snapshot.NewWriter(dir, "newrelic", "US", 1, inv.CapturedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.WriteRaw("seed", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := sw.WriteInventory(&inv); err != nil {
		t.Fatal(err)
	}
	if err := sw.Finalize(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// xlsxRows returns the rows of the named sheet of an .xlsx file as text.
func xlsxRows(t *testing.T, path, sheet string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("%s is not a zip: %v", path, err)
	}
	parts := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		parts[f.Name] = b
	}
	var wb struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(parts["xl/workbook.xml"], &wb); err != nil {
		t.Fatal(err)
	}
	for i, s := range wb.Sheets {
		if s.Name != sheet {
			continue
		}
		var ws struct {
			Rows []struct {
				Cells []struct {
					Type string `xml:"t,attr"`
					V    string `xml:"v"`
					T    string `xml:"is>t"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.Unmarshal(parts["xl/worksheets/sheet"+string(rune('1'+i))+".xml"], &ws); err != nil {
			t.Fatal(err)
		}
		var rows [][]string
		for _, r := range ws.Rows {
			var row []string
			for _, c := range r.Cells {
				if c.Type == "inlineStr" {
					row = append(row, c.T)
				} else {
					row = append(row, c.V)
				}
			}
			rows = append(rows, row)
		}
		return rows
	}
	t.Fatalf("sheet %q not found", sheet)
	return nil
}

func TestAssessWritesBothFiles(t *testing.T) {
	h := newHarness(t, nil)
	dir := assessSnapshot(t)
	if code := h.run("assess", "--snapshot", dir); code != exitOK {
		t.Fatalf("assess = %d (manual items must not change the exit code)\nstderr: %s", code, h.stderr)
	}
	xlsxPath := filepath.Join(dir, "assessment.xlsx")
	htmlPath := filepath.Join(dir, "assessment.html")
	for _, p := range []string{xlsxPath, htmlPath} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Fatalf("%s missing or empty: %v", p, err)
		}
		if !strings.Contains(h.stdout.String(), p) {
			t.Errorf("stdout does not print %s:\n%s", p, h.stdout)
		}
	}
	out := h.stdout.String()
	for _, want := range []string{"Dashboards", "Dashboard widgets", "Alert conditions", "effort:", "blockers:"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	html, _ := os.ReadFile(htmlPath)
	for _, want := range []string{"Migration assessment", "Mystery", "Mapping catalog: default", "migrate " + version} {
		if !strings.Contains(string(html), want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	// plan's own files are not written by assess
	if _, err := os.Stat(filepath.Join(dir, planFile)); err == nil {
		t.Error("assess must not write plan.json")
	}
	if rows := xlsxRows(t, xlsxPath, "Widgets"); len(rows) != 1+4 {
		t.Errorf("widgets sheet has %d rows, want header + 4", len(rows))
	}
}

func TestAssessOutDir(t *testing.T) {
	h := newHarness(t, nil)
	dir := assessSnapshot(t)
	out := filepath.Join(t.TempDir(), "a", "b")
	if code := h.run("assess", "--snapshot", dir, "--out", out); code != exitOK {
		t.Fatalf("assess = %d: %s", code, h.stderr)
	}
	for _, f := range []string{"assessment.xlsx", "assessment.html"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Errorf("%s not in --out: %v", f, err)
		}
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s was also written into the snapshot", f)
		}
	}
}

func TestAssessErrors(t *testing.T) {
	dir := assessSnapshot(t)
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("defaults:\n  nonsense: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want int
		msg  string
	}{
		{"no snapshot flag", []string{"assess"}, exitUsage, "--snapshot is required"},
		{"bad flag", []string{"assess", "--nope"}, exitUsage, "flag provided but not defined"},
		{"stray argument", []string{"assess", "--snapshot", dir, "x"}, exitUsage, "unexpected argument"},
		{"missing snapshot", []string{"assess", "--snapshot", filepath.Join(t.TempDir(), "nope")}, exitRuntime, "migrate assess:"},
		{"bad mapping", []string{"assess", "--snapshot", dir, "--mapping", bad}, exitUsage, "mapping"},
		{"missing mapping file", []string{"assess", "--snapshot", dir, "--mapping", filepath.Join(t.TempDir(), "nope.yaml")}, exitUsage, "mapping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			if got := h.run(tt.args...); got != tt.want {
				t.Fatalf("exit = %d, want %d\nstderr: %s", got, tt.want, h.stderr)
			}
			if !strings.Contains(h.stderr.String(), tt.msg) {
				t.Errorf("stderr %q lacks %q", h.stderr, tt.msg)
			}
		})
	}
	// a tampered snapshot fails verification
	h := newHarness(t, nil)
	if err := os.WriteFile(filepath.Join(dir, "raw", "seed.json"), []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.run("assess", "--snapshot", dir); code != exitRuntime {
		t.Errorf("tampered snapshot: exit = %d, want %d", code, exitRuntime)
	}
}

func TestAssessMappingSetsEffortWeights(t *testing.T) {
	dir := assessSnapshot(t)
	hours := func(args ...string) string {
		h := newHarness(t, nil)
		out := filepath.Join(t.TempDir(), "o")
		if code := h.run(append([]string{"assess", "--snapshot", dir, "--out", out}, args...)...); code != exitOK {
			t.Fatalf("assess = %d: %s", code, h.stderr)
		}
		for _, l := range strings.Split(h.stdout.String(), "\n") {
			if strings.HasPrefix(l, "effort:") {
				return l
			}
		}
		t.Fatal("no effort line")
		return ""
	}
	def := hours()
	m := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(m, []byte("defaults:\n  assessment:\n    minutes:\n      manual: 600\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	custom := hours("--mapping", m)
	if def == custom || !strings.Contains(custom, "manual 600") || !strings.Contains(def, "manual 45") {
		t.Errorf("default %q\ncustom  %q", def, custom)
	}
	h := newHarness(t, nil)
	out := filepath.Join(t.TempDir(), "o2")
	h.run("assess", "--snapshot", dir, "--out", out, "--mapping", m)
	html, _ := os.ReadFile(filepath.Join(out, "assessment.html"))
	if !strings.Contains(string(html), "Mapping catalog: "+m) {
		t.Error("the --mapping path is not shown as the catalog source")
	}
}

// assess and plan translate through the same code: every status in the
// assessment equals the one in plan.json / plan-dashboards.json and
// translateSnapshot.
func TestAssessAgreesWithPlan(t *testing.T) {
	h := newHarness(t, nil)
	dir := assessSnapshot(t)
	if code := h.run("plan", "--snapshot", dir); code != exitPartial {
		t.Fatalf("plan = %d", code)
	}
	if code := h.run("assess", "--snapshot", dir); code != exitOK {
		t.Fatalf("assess = %d: %s", code, h.stderr)
	}
	results, dashboards, code := translateSnapshot("test", dir, "", h.env)
	if code != exitOK {
		t.Fatal(code)
	}

	// plan.json statuses
	var planned []tdd.Result
	b, _ := os.ReadFile(filepath.Join(dir, planFile))
	if err := json.Unmarshal(b, &planned); err != nil {
		t.Fatal(err)
	}
	wantCond := map[string]string{}
	for _, r := range planned {
		wantCond[r.PolicyName+"|"+r.RuleName] = string(r.Status)
	}
	for _, r := range results {
		if wantCond[r.PolicyName+"|"+r.RuleName] != string(r.Status) {
			t.Fatalf("plan.json and translateSnapshot disagree on %s", r.RuleName)
		}
	}
	rows := xlsxRows(t, filepath.Join(dir, "assessment.xlsx"), "Alert conditions")
	hdr := rows[0]
	col := func(name string) int {
		for i, c := range hdr {
			if c == name {
				return i
			}
		}
		t.Fatalf("no column %q in %v", name, hdr)
		return -1
	}
	if len(rows)-1 != len(wantCond) || len(wantCond) != 12 {
		t.Fatalf("assessment has %d conditions, plan %d", len(rows)-1, len(wantCond))
	}
	for _, r := range rows[1:] {
		key := r[col("Policy")] + "|" + r[col("Condition")]
		if got := r[col("Status")]; got != wantCond[key] {
			t.Errorf("condition %s: assessment %q, plan %q", key, got, wantCond[key])
		}
	}

	// plan-dashboards.json statuses
	var planDash []tdd.DashboardResult
	b, _ = os.ReadFile(filepath.Join(dir, planDashboardFile))
	if err := json.Unmarshal(b, &planDash); err != nil {
		t.Fatal(err)
	}
	wantW := map[string]string{}
	for _, d := range planDash {
		for _, w := range d.Widgets() {
			wantW[d.Name+"|"+w.Title] = string(w.Status)
		}
	}
	for _, d := range dashboards {
		for _, w := range d.Widgets() {
			if wantW[d.Name+"|"+w.Title] != string(w.Status) {
				t.Fatalf("plan-dashboards.json and translateSnapshot disagree on %s", w.Title)
			}
		}
	}
	rows = xlsxRows(t, filepath.Join(dir, "assessment.xlsx"), "Widgets")
	hdr = rows[0]
	if len(rows)-1 != 4 {
		t.Fatalf("assessment has %d widgets, want 4", len(rows)-1)
	}
	for _, r := range rows[1:] {
		key := r[col("Dashboard")] + "|" + r[col("Widget")]
		if _, ok := wantW[key]; !ok {
			t.Fatalf("widget %s is not in plan-dashboards.json", key)
		}
		if got := r[col("Status")]; got != wantW[key] {
			t.Errorf("widget %s: assessment %q, plan %q", key, got, wantW[key])
		}
	}
	// a manual widget is classified: the unknown event type shows as a blocker
	var blockers []string
	for _, r := range xlsxRows(t, filepath.Join(dir, "assessment.xlsx"), "Blockers")[1:] {
		blockers = append(blockers, r[1])
	}
	if !strings.Contains(strings.Join(blockers, "|"), "Event type not in the mapping catalog: Mystery") {
		t.Errorf("blockers = %v", blockers)
	}
}

func TestUsageListsAssess(t *testing.T) {
	h := newHarness(t, nil)
	h.run("help")
	if !strings.Contains(h.stdout.String(), "assess") {
		t.Error("usage lacks assess")
	}
	if _, ok := commands["assess"]; !ok {
		t.Error("assess is not in the dispatch table")
	}
}
