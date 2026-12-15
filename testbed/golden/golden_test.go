// Package golden holds hand-authored New Relic -> Datadog translation pairs.
//
//	alerts/<name>.nr.json  a model.AlertRule (strictly decoded)
//	alerts/<name>.dd.json  the monitor a DxHero engineer would build by hand,
//	                       in Datadog monitor API shape, plus optional keys:
//	                         _status            expected translation status
//	                         _reasons_contain   substrings that must appear in Reasons
//	                         _ddsql_contains    substrings that must appear in the DDSQL draft
//
// The test compares on meaning, not text: monitor type, query (whitespace
// normalised), evaluation window, thresholds, no-data settings, evaluation
// delay and a tag subset. The translator is run against the default mapping
// catalog with no notification targets and a policy named "Golden Policy".
//
// Update a pair only after reading Datadog's monitor semantics for the
// change; the .dd.json files are the oracle, not the translator output.
package golden

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

type expectedMonitor struct {
	Status         string   `json:"_status"`
	ReasonsContain []string `json:"_reasons_contain"`
	DDSQLContains  []string `json:"_ddsql_contains"`
	Name           string   `json:"name"`
	Type           string   `json:"type"`
	Query          string   `json:"query"`
	Tags           []string `json:"tags"`
	Options        struct {
		Thresholds struct {
			Critical         *float64 `json:"critical"`
			Warning          *float64 `json:"warning"`
			CriticalRecovery *float64 `json:"critical_recovery"`
		} `json:"thresholds"`
		ThresholdWindows *struct {
			TriggerWindow  string `json:"trigger_window"`
			RecoveryWindow string `json:"recovery_window"`
		} `json:"threshold_windows"`
		NotifyNoData      bool  `json:"notify_no_data"`
		NoDataTimeframe   int   `json:"no_data_timeframe"`
		EvaluationDelay   *int  `json:"evaluation_delay"`
		RequireFullWindow *bool `json:"require_full_window"`
	} `json:"options"`
}

var (
	wsRe        = regexp.MustCompile(`\s+`)
	metricWinRe = regexp.MustCompile(`^[a-z_]+\((last_\d+[mhdw])\):`)
	searchWinRe = regexp.MustCompile(`\.last\("(\d+[mhdw])"\)`)
)

func normalize(q string) string { return strings.TrimSpace(wsRe.ReplaceAllString(q, " ")) }

// windowOf extracts the evaluation window text ("5m") from a query.
func windowOf(q string) string {
	if m := metricWinRe.FindStringSubmatch(q); m != nil {
		return strings.TrimPrefix(m[1], "last_")
	}
	if m := searchWinRe.FindStringSubmatch(q); m != nil {
		return m[1]
	}
	return ""
}

func strictDecode(t *testing.T, path string, out any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func feq(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func fstr(p *float64) string {
	if p == nil {
		return "<unset>"
	}
	b, _ := json.Marshal(*p)
	return string(b)
}

func TestGoldenAlertPairs(t *testing.T) {
	nrFiles, err := filepath.Glob(filepath.Join("alerts", "*.nr.json"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(nrFiles)
	if len(nrFiles) < 6 {
		t.Fatalf("need at least 6 golden pairs, found %d", len(nrFiles))
	}
	ddFiles, _ := filepath.Glob(filepath.Join("alerts", "*.dd.json"))
	if len(ddFiles) != len(nrFiles) {
		t.Fatalf("%d .nr.json files but %d .dd.json files; every pair needs both", len(nrFiles), len(ddFiles))
	}
	cat := mapping.MustDefault()
	policy := model.AlertPolicy{ID: "100", Name: "Golden Policy"}

	for _, nrPath := range nrFiles {
		name := strings.TrimSuffix(filepath.Base(nrPath), ".nr.json")
		t.Run(name, func(t *testing.T) {
			var rule model.AlertRule
			strictDecode(t, nrPath, &rule)
			var want expectedMonitor
			strictDecode(t, filepath.Join("alerts", name+".dd.json"), &want)

			got := tdd.TranslateRule(rule, policy, nil, cat)
			m := got.Monitor

			if want.Status != "" && string(got.Status) != want.Status {
				t.Errorf("status = %s, want %s\nreasons: %v", got.Status, want.Status, got.Reasons)
			}
			if m.Name != want.Name {
				t.Errorf("name = %q, want %q", m.Name, want.Name)
			}
			if m.Type != want.Type {
				t.Errorf("type = %q, want %q", m.Type, want.Type)
			}
			if normalize(m.Query) != normalize(want.Query) {
				t.Errorf("query:\n got  %s\n want %s", m.Query, want.Query)
			}
			if gw, ww := windowOf(m.Query), windowOf(want.Query); gw != ww {
				t.Errorf("evaluation window = %q, want %q", gw, ww)
			}
			th, wt := m.Options.Thresholds, want.Options.Thresholds
			if !feq(th.Critical, wt.Critical) {
				t.Errorf("critical = %s, want %s", fstr(th.Critical), fstr(wt.Critical))
			}
			if !feq(th.Warning, wt.Warning) {
				t.Errorf("warning = %s, want %s", fstr(th.Warning), fstr(wt.Warning))
			}
			if !feq(th.CriticalRecovery, wt.CriticalRecovery) {
				t.Errorf("critical_recovery = %s, want %s", fstr(th.CriticalRecovery), fstr(wt.CriticalRecovery))
			}
			if want.Options.ThresholdWindows != nil {
				gw := m.Options.ThresholdWindows
				if gw == nil || gw.TriggerWindow != want.Options.ThresholdWindows.TriggerWindow || gw.RecoveryWindow != want.Options.ThresholdWindows.RecoveryWindow {
					t.Errorf("threshold_windows = %+v, want %+v", gw, want.Options.ThresholdWindows)
				}
			} else if m.Options.ThresholdWindows != nil {
				t.Errorf("unexpected threshold_windows %+v", m.Options.ThresholdWindows)
			}
			if m.Options.NotifyNoData != want.Options.NotifyNoData {
				t.Errorf("notify_no_data = %v, want %v", m.Options.NotifyNoData, want.Options.NotifyNoData)
			}
			if want.Options.NotifyNoData && m.Options.NoDataTimeframe != want.Options.NoDataTimeframe {
				t.Errorf("no_data_timeframe = %d, want %d", m.Options.NoDataTimeframe, want.Options.NoDataTimeframe)
			}
			if want.Options.EvaluationDelay != nil && m.Options.EvaluationDelay != *want.Options.EvaluationDelay {
				t.Errorf("evaluation_delay = %d, want %d", m.Options.EvaluationDelay, *want.Options.EvaluationDelay)
			}
			if want.Options.RequireFullWindow != nil && m.Options.RequireFullWindow != *want.Options.RequireFullWindow {
				t.Errorf("require_full_window = %v, want %v", m.Options.RequireFullWindow, *want.Options.RequireFullWindow)
			}
			for _, tag := range want.Tags {
				found := false
				for _, g := range m.Tags {
					if g == tag {
						found = true
					}
				}
				if !found {
					t.Errorf("tag %q missing from %v", tag, m.Tags)
				}
			}
			for _, s := range want.ReasonsContain {
				found := false
				for _, r := range got.Reasons {
					if strings.Contains(r, s) {
						found = true
					}
				}
				if !found {
					t.Errorf("no reason contains %q: %v", s, got.Reasons)
				}
			}
			for _, s := range want.DDSQLContains {
				if !strings.Contains(got.DDSQL, s) {
					t.Errorf("DDSQL lacks %q:\n%s", s, got.DDSQL)
				}
			}
			if len(want.DDSQLContains) == 0 && got.DDSQL != "" {
				t.Errorf("unexpected DDSQL draft:\n%s", got.DDSQL)
			}
		})
	}
}
