package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/model"
	"o11y-migrate/internal/snapshot"
	tdd "o11y-migrate/internal/translate/datadog"
)

// testbedSnapshot builds a verified snapshot from the 12 testbed conditions.
func testbedSnapshot(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testbed", "golden", "testbed_inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv model.Inventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "snap")
	w, err := snapshot.NewWriter(dir, "newrelic", "US", 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRaw("seed", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteInventory(&inv); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPlanAndGenerate(t *testing.T) {
	h := newHarness(t, nil)
	dir := testbedSnapshot(t)

	if code := h.run("plan"); code != exitUsage {
		t.Fatalf("plan without --snapshot = %d, want %d", code, exitUsage)
	}
	if code := h.run("plan", "--snapshot", dir); code != exitPartial {
		t.Fatalf("plan = %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, planFile)); err != nil {
		t.Fatalf("plan.json missing: %v", err)
	}

	tf := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--out", tf); code != exitPartial {
		t.Fatalf("generate = %d", code)
	}
	mon, err := os.ReadFile(filepath.Join(tf, "monitors.tf"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(mon), `resource "datadog_monitor"`); n != 11 {
		t.Errorf("datadog_monitor resources = %d, want 11 (12 conditions, 1 manual)", n)
	}
	for _, tag := range []string{"migrated-by:o11y-migrate", "source:newrelic", "team:migration-test"} {
		if !strings.Contains(string(mon), tag) {
			t.Errorf("monitors.tf lacks tag %q", tag)
		}
	}
	if _, err := os.Stat(filepath.Join(tf, "drafts")); err != nil {
		t.Errorf("drafts dir missing: %v", err)
	}
}

func TestPlanBadSnapshot(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("plan", "--snapshot", filepath.Join(t.TempDir(), "nope")); code != exitRuntime {
		t.Errorf("missing snapshot = %d, want %d", code, exitRuntime)
	}
}

// snapshotWithDashboards is the testbed snapshot plus the hand-built edge-case dashboard.
func snapshotWithDashboards(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testbed", "golden", "testbed_inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv model.Inventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatal(err)
	}
	draw, err := os.ReadFile(filepath.Join("..", "..", "testbed", "golden", "dashboards", "edge-cases.nr.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d model.Dashboard
	if err := json.Unmarshal(draw, &d); err != nil {
		t.Fatal(err)
	}
	inv.Dashboards = []model.Dashboard{d}
	dir := filepath.Join(t.TempDir(), "snap")
	w, err := snapshot.NewWriter(dir, "newrelic", "US", 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRaw("seed", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteInventory(&inv); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPlanAndGenerateDashboards(t *testing.T) {
	h := newHarness(t, nil)
	dir := snapshotWithDashboards(t)

	if code := h.run("plan", "--snapshot", dir); code != exitPartial {
		t.Fatalf("plan = %d\n%s", code, h.stderr.String())
	}
	out := h.stdout.String()
	if !strings.Contains(out, "1 dashboards (3 pages)") || !strings.Contains(out, "21 widgets") {
		t.Errorf("plan output lacks the dashboard summary line:\n%s", out)
	}
	if !strings.Contains(out, "12 alert conditions") {
		t.Errorf("alert summary line missing:\n%s", out)
	}
	// plan.json keeps its shape (a list of alert results); dashboards have their own file.
	b, err := os.ReadFile(filepath.Join(dir, planFile))
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(b)), "[") {
		t.Errorf("plan.json: %v %.20s", err, b)
	}
	if _, err := os.Stat(filepath.Join(dir, planDashboardFile)); err != nil {
		t.Errorf("%s missing: %v", planDashboardFile, err)
	}

	h.stdout.Reset()
	tf := filepath.Join(t.TempDir(), "tf")
	if code := h.run("generate", "--snapshot", dir, "--out", tf); code != exitPartial {
		t.Fatalf("generate = %d\n%s", code, h.stderr.String())
	}
	dash, err := os.ReadFile(filepath.Join(tf, "dashboards.tf"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(dash), `resource "datadog_dashboard_json"`); n != 3 {
		t.Errorf("datadog_dashboard_json resources = %d, want 3 (one per page)", n)
	}
	for _, want := range []string{"NOT MIGRATED", "guid NR-EDGE-1", "migrated-by:o11y-migrate"} {
		if !strings.Contains(string(dash), want) {
			t.Errorf("dashboards.tf lacks %q", want)
		}
	}
	mon, _ := os.ReadFile(filepath.Join(tf, "monitors.tf"))
	if n := strings.Count(string(mon), `resource "datadog_monitor"`); n != 11 {
		t.Errorf("monitors changed: %d", n)
	}
	drafts, _ := filepath.Glob(filepath.Join(tf, "drafts", "dashboard--*.json"))
	if len(drafts) != 8 { // 5 manual + 3 auto_ddsql widgets
		t.Errorf("%d dashboard drafts, want 8", len(drafts))
	}
	if !strings.Contains(h.stdout.String(), "dashboards (dashboards.tf)") {
		t.Errorf("generate output:\n%s", h.stdout.String())
	}
}

// Snapshots without dashboards behave as before: no dashboard lines.
func TestPlanWithoutDashboardsIsUnchanged(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("plan", "--snapshot", testbedSnapshot(t)); code != exitPartial {
		t.Fatal(code)
	}
	if strings.Contains(h.stdout.String(), "dashboards (") {
		t.Errorf("unexpected dashboard summary:\n%s", h.stdout.String())
	}
}

// A run with nothing left to do by hand exits 0, not 3.
func TestAnyManual(t *testing.T) {
	if anyManual(nil, nil) {
		t.Fatal("empty input must not be partial")
	}
	if !anyManual([]tdd.Result{{Status: tdd.StatusManual}}, nil) {
		t.Fatal("a manual alert must make the run partial")
	}
	if anyManual([]tdd.Result{{Status: tdd.StatusAuto}, {Status: tdd.StatusAutoWarn}}, nil) {
		t.Fatal("auto and auto_warn alone must not make the run partial")
	}
}
