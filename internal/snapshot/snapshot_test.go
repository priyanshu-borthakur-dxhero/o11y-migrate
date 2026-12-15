package snapshot

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"o11y-migrate/internal/model"
)

func TestRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "snap")
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	w, err := NewWriter(dir, "newrelic", "US", 1234, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRaw("entitySearch/APM 001", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteRaw("policies-001", []byte(`{"b":2}`)); err != nil {
		t.Fatal(err)
	}
	inv := &model.Inventory{
		Source: "newrelic", Region: "US", AccountID: 1234, CapturedAt: at,
		Entities:   []model.Entity{{GUID: "g1", Name: "svc", Type: "APM_APPLICATION_ENTITY", Domain: "APM", Tags: map[string][]string{"env": {"prod"}}}},
		Dashboards: []model.Dashboard{{GUID: "d1", Name: "D", Pages: []model.Page{{GUID: "p1", Name: "P", Widgets: []model.Widget{{ID: "w1", Title: "T", Queries: []model.Query{{AccountIDs: []int64{1234}, NRQL: "SELECT 1"}}}}}}}},
		Rules:      []model.AlertRule{{ID: "r1", Terms: []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: 5}}}},
	}
	if err := w.WriteInventory(inv); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}

	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Manifest.Source != "newrelic" || s.Manifest.Region != "US" || s.Manifest.AccountID != 1234 || !s.Manifest.CapturedAt.Equal(at) {
		t.Fatalf("manifest: %+v", s.Manifest)
	}
	if len(s.Manifest.Raw) != 2 || s.Manifest.Raw[0].Name != "entitySearch_APM_001.json" || s.Manifest.Raw[0].Bytes != 7 {
		t.Fatalf("raw list: %+v", s.Manifest.Raw)
	}
	if !reflect.DeepEqual(s.Inventory, inv) {
		t.Fatalf("inventory mismatch:\n%+v\n%+v", s.Inventory, inv)
	}
	b, err := s.ReadRaw("policies-001.json")
	if err != nil || string(b) != `{"b":2}` {
		t.Fatalf("%q %v", b, err)
	}
	if err := s.Verify(); err != nil {
		t.Fatal(err)
	}

	// Tamper: hash check must fail.
	if err := os.WriteFile(filepath.Join(dir, RawDir, "policies-001.json"), []byte(`{"b":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(); err == nil {
		t.Fatal("expected hash mismatch")
	}
	if _, err := s.ReadRaw("../manifest.json"); err == nil {
		t.Fatal("expected not-in-manifest error")
	}
}

func TestReadMissing(t *testing.T) {
	if _, err := Read(t.TempDir()); err == nil {
		t.Fatal("expected error")
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{"a/b\\c": "a_b_c", "../x": "_x", "": "unnamed", "ok-1.2": "ok-1.2"} {
		if got := SafeName(in); got != want {
			t.Errorf("SafeName(%q)=%q want %q", in, got, want)
		}
	}
}
