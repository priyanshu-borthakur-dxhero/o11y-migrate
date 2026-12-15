package datadog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

// dashboardFixtures translates the hand-built edge-case dashboard and the four
// testbed dashboards (testbed/golden/dashboards).
func dashboardFixtures(t testing.TB) map[string][]tdd.DashboardResult {
	t.Helper()
	root := filepath.Join("..", "..", "..", "testbed", "golden", "dashboards")
	files := []string{filepath.Join(root, "edge-cases.nr.json")}
	more, _ := filepath.Glob(filepath.Join(root, "fixtures", "*.dashboard.json"))
	sort.Strings(more)
	files = append(files, more...)
	out := map[string][]tdd.DashboardResult{}
	cat := mapping.MustDefault()
	var all []tdd.DashboardResult
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d model.Dashboard
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		r := tdd.TranslateDashboard(d, cat)
		out[strings.SplitN(filepath.Base(f), ".", 2)[0]] = []tdd.DashboardResult{r}
		all = append(all, r)
	}
	out["all"] = all
	return out
}

func TestRenderDashboardsShape(t *testing.T) {
	sets := dashboardFixtures(t)
	r, err := RenderDashboards(sets["edge-cases"], Options{})
	if err != nil {
		t.Fatal(err)
	}
	// edge-cases has 3 pages -> 3 resources
	if len(r.Resources) != 3 {
		t.Fatalf("resources = %v", r.Resources)
	}
	if n := strings.Count(r.DashboardsTF, `resource "datadog_dashboard_json"`); n != 3 {
		t.Errorf("%d datadog_dashboard_json resources in dashboards.tf", n)
	}
	for _, want := range []string{"migrated-by:o11y-migrate", "guid NR-EDGE-1", "team:migration-test", "NOT MIGRATED"} {
		if !strings.Contains(r.DashboardsTF, want) {
			t.Errorf("dashboards.tf lacks %q", want)
		}
	}
	// 3 manual + 3 auto_ddsql placeholders on the edge-case dashboard
	if len(r.Drafts) == 0 {
		t.Fatal("no widget drafts")
	}
	for rel, data := range r.Drafts {
		if !strings.HasPrefix(rel, "drafts/dashboard--") || !strings.HasSuffix(rel, ".json") {
			t.Errorf("draft path %q", rel)
		}
		var d map[string]any
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		for _, k := range []string{"reasons", "nrql", "status", "placeholderWidget", "terraformResource"} {
			if _, ok := d[k]; !ok {
				t.Errorf("%s lacks %q", rel, k)
			}
		}
	}
}

func TestRenderDashboardsDeterministic(t *testing.T) {
	a, err := RenderDashboards(dashboardFixtures(t)["all"], Options{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := RenderDashboards(dashboardFixtures(t)["all"], Options{})
	if err != nil {
		t.Fatal(err)
	}
	if a.DashboardsTF != b.DashboardsTF {
		t.Error("dashboards.tf differs between two renders")
	}
	if len(a.Drafts) != len(b.Drafts) {
		t.Fatal("draft count differs")
	}
	for k, v := range a.Drafts {
		if string(b.Drafts[k]) != string(v) {
			t.Errorf("draft %s differs", k)
		}
	}
}

func TestRenderDashboardsEmpty(t *testing.T) {
	r, err := RenderDashboards(nil, Options{})
	if err != nil || len(r.Resources) != 0 || !strings.Contains(r.DashboardsTF, "0 dashboard(s)") {
		t.Errorf("%v %+v", err, r)
	}
}

func TestWriteAllKeepsMonitorsAndRemovesStaleDrafts(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "drafts", "dashboard--old--w01.json")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	ds := dashboardFixtures(t)["edge-cases"]
	out, err := WriteAll(dir, testbedResults(t), ds, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Resources != 11 || out.Dashboards != 3 || out.DashboardDrafts == 0 {
		t.Errorf("%+v", out)
	}
	for _, f := range []string{"versions.tf", "monitors.tf", "dashboards.tf"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale dashboard draft was not removed")
	}
	// Second run into the same directory gives byte-identical output.
	before, _ := os.ReadFile(filepath.Join(dir, "dashboards.tf"))
	if _, err := WriteAll(dir, testbedResults(t), ds, Options{}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "dashboards.tf"))
	if string(before) != string(after) {
		t.Error("dashboards.tf changed on a re-run")
	}
}

// Every datadog_dashboard_json payload is valid JSON with the keys the API needs.
func TestDashboardJSONShape(t *testing.T) {
	for _, d := range dashboardFixtures(t)["all"] {
		for _, p := range d.Pages {
			js, err := p.JSON()
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Title      string `json:"title"`
				LayoutType string `json:"layout_type"`
				Widgets    []struct {
					ID         int64          `json:"id"`
					Definition map[string]any `json:"definition"`
					Layout     map[string]int `json:"layout"`
				} `json:"widgets"`
			}
			if err := json.Unmarshal(js, &doc); err != nil {
				t.Fatalf("%s: %v", p.Title, err)
			}
			if doc.Title == "" || doc.LayoutType != "ordered" {
				t.Errorf("%s: title %q layout_type %q", p.Title, doc.Title, doc.LayoutType)
			}
			seen := map[int64]bool{}
			for _, w := range doc.Widgets {
				if seen[w.ID] {
					t.Errorf("%s: duplicate widget id %d", p.Title, w.ID)
				}
				seen[w.ID] = true
				if w.Definition["type"] == nil {
					t.Errorf("%s: widget %d has no type", p.Title, w.ID)
				}
				if w.Layout["x"]+w.Layout["width"] > 12 {
					t.Errorf("%s: widget %d overflows the 12-column grid: %v", p.Title, w.ID, w.Layout)
				}
			}
		}
	}
}

func TestDashboardsTerraformFmt(t *testing.T) {
	tf := terraformBin(t)
	for name, ds := range dashboardFixtures(t) {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := WriteAll(dir, nil, ds, Options{}); err != nil {
				t.Fatal(err)
			}
			if out, err := run(t, dir, nil, tf, "fmt", "-check", "-diff", "-recursive"); err != nil {
				t.Fatalf("terraform fmt -check failed: %v\n%s", err, out)
			}
		})
	}
}

// TestDashboardsTerraformValidate runs init + validate with the real datadog
// provider on monitors plus dashboards. Fake keys travel only through the
// process environment. Skipped with -short, without terraform, or when the
// registry is unreachable.
func TestDashboardsTerraformValidate(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	tf := terraformBin(t)
	cache := filepath.Join(os.TempDir(), "o11y-migrate-tf-plugin-cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1",
		"TF_PLUGIN_CACHE_DIR=" + cache,
		"DD_API_KEY=fake-api-key-not-real", "DD_APP_KEY=fake-app-key-not-real",
	}
	dir, err := os.MkdirTemp("", "o11y-migrate-tfdash-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sets := dashboardFixtures(t)
	names := make([]string, 0, len(sets))
	for n := range sets {
		names = append(names, n)
	}
	sort.Strings(names)
	for i, name := range names {
		if _, err := WriteAll(dir, testbedResults(t), sets[name], Options{}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			out, err := run(t, dir, env, tf, "init", "-backend=false", "-input=false", "-no-color")
			if err != nil {
				low := strings.ToLower(out)
				for _, netErr := range []string{"failed to query available provider packages", "could not connect", "no such host", "dial tcp", "tls handshake", "timeout"} {
					if strings.Contains(low, netErr) {
						t.Skipf("terraform init could not reach the registry: %s", out)
					}
				}
				t.Fatalf("terraform init failed: %v\n%s", err, out)
			}
		}
		out, err := run(t, dir, env, tf, "validate", "-no-color")
		if err != nil {
			t.Fatalf("terraform validate failed for %s: %v\n%s", name, err, out)
		}
		t.Logf("%s: terraform validate: %s", name, strings.TrimSpace(out))
	}
}
