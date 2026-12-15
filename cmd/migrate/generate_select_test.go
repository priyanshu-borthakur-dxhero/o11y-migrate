package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func countIn(t *testing.T, dir, file, what string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), what)
}

// --dashboard writes only the selection and skips the monitors; --monitors adds them back.
func TestGenerateDashboardSelection(t *testing.T) {
	h := newHarness(t, nil)
	dir := snapshotWithDashboards(t)

	// By GUID: all three pages, no monitors, and the folder is self-contained.
	tf := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--dashboard", "NR-EDGE-1", "--out", tf); code != exitPartial {
		t.Fatalf("generate = %d\n%s", code, h.stderr.String())
	}
	if n := countIn(t, tf, "monitors.tf", `resource "datadog_monitor"`); n != 0 {
		t.Errorf("monitors written for a dashboard selection: %d", n)
	}
	if n := countIn(t, tf, "dashboards.tf", `resource "datadog_dashboard_json"`); n != 3 {
		t.Errorf("dashboards = %d, want 3", n)
	}
	for _, want := range []string{`required_providers`, `provider "datadog"`, `variable "datadog_api_url"`} {
		if countIn(t, tf, "versions.tf", want) == 0 {
			t.Errorf("versions.tf lacks %q", want)
		}
	}
	if n := countIn(t, tf, "dashboards.tf", `output "dashboards"`); n != 1 {
		t.Errorf("output dashboards = %d, want 1", n)
	}
	if out := h.stdout.String(); !strings.Contains(out, "monitors skipped") || strings.Contains(out, "alert conditions") ||
		!strings.Contains(out, "migrate apply --dir "+tf) {
		t.Errorf("stdout:\n%s", out)
	}

	// --monitors puts them back.
	h.stdout.Reset()
	tf2 := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--dashboard", "NR-EDGE-1", "--monitors", "--out", tf2); code != exitPartial {
		t.Fatalf("generate --monitors = %d", code)
	}
	if n := countIn(t, tf2, "monitors.tf", `resource "datadog_monitor"`); n != 11 {
		t.Errorf("--monitors wrote %d monitors, want 11", n)
	}

	// One page by its Datadog title, and the whole dashboard by name in another case.
	_, ds, _ := translateSnapshot("t", dir, "", h.env)
	if len(ds) != 1 || len(ds[0].Pages) != 3 {
		t.Fatalf("fixture: %d dashboards", len(ds))
	}
	tf3 := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--dashboard", ds[0].Pages[1].Title, "--out", tf3); code != exitPartial && code != exitOK {
		t.Fatalf("generate by page title = %d\n%s", code, h.stderr.String())
	}
	if n := countIn(t, tf3, "dashboards.tf", `resource "datadog_dashboard_json"`); n != 1 {
		t.Errorf("page selection wrote %d dashboards, want 1", n)
	}
	tf4 := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--dashboard", strings.ToUpper(ds[0].Name), "--out", tf4); code != exitPartial {
		t.Fatalf("generate by name = %d", code)
	}
	if n := countIn(t, tf4, "dashboards.tf", `resource "datadog_dashboard_json"`); n != 3 {
		t.Errorf("name selection wrote %d dashboards, want 3", n)
	}
}

func TestGenerateDashboardUnmatchedIsUsageError(t *testing.T) {
	h := newHarness(t, nil)
	dir := snapshotWithDashboards(t)
	tf := filepath.Join(t.TempDir(), "tf")
	code := h.run("generate", "--snapshot", dir, "--dashboard", "NR-EDGE-1,nope", "--dashboard", "also-nope", "--out", tf)
	if code != exitUsage {
		t.Fatalf("generate = %d, want %d", code, exitUsage)
	}
	msg := h.stderr.String()
	if !strings.Contains(msg, "nope, also-nope") || !strings.Contains(msg, "NR-EDGE-1") {
		t.Errorf("message should list the unmatched values and the available dashboards:\n%s", msg)
	}
	if _, err := os.Stat(tf); err == nil {
		t.Error("nothing may be written on a usage error")
	}
}
