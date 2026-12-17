package datadog

import (
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

func hasBlocker(bs []Blocker, kind, name string) bool {
	for _, b := range bs {
		if b.Kind == kind && b.Name == name {
			return true
		}
	}
	return false
}

func TestWidgetBlockers(t *testing.T) {
	cases := []struct {
		name       string
		w          model.Widget
		kind, item string
	}{
		{"unknown event type", wdg("1", "viz.billboard", "t", "SELECT count(*) FROM Foo SINCE 1 hour ago"), BlockerEventType, "Foo"},
		{"unmapped attribute", wdg("2", "viz.billboard", "t", "SELECT rate(count(*), 1 minute) FROM Transaction WHERE appName = 'a' AND transactionType = 'Web' SINCE 30 minutes ago"), BlockerAttribute, "Transaction.transactionType"},
		{"scatter", wdg("3", "viz.scatter", "t", qCount), BlockerVisualization, "viz.scatter"},
		{"unknown viz", wdg("4", "viz.hologram", "t", qCount), BlockerVisualization, "viz.hologram"},
		{"no query", wdg("5", "viz.line", "t"), BlockerNoQuery, ""},
		{"unmodelled NRQL", wdg("6", "viz.billboard", "t", "SELECT count(*) FROM Transaction LOOKUP t ON a SINCE 1 hour ago"), BlockerNRQLUnmodeled, "LOOKUP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := oneWidget(t, tc.w)
			if r.Status != StatusManual {
				t.Fatalf("status = %s, reasons %v", r.Status, r.Reasons)
			}
			if !hasBlocker(r.Blockers, tc.kind, tc.item) {
				t.Errorf("blockers = %+v, want {%s %s}; reasons %v", r.Blockers, tc.kind, tc.item, r.Reasons)
			}
		})
	}
}

func TestWidgetBlockersOnlyForManual(t *testing.T) {
	r := oneWidget(t, wdg("1", "viz.billboard", "t", qCount))
	if r.Status == StatusManual || len(r.Blockers) != 0 {
		t.Fatalf("status %s, blockers %+v", r.Status, r.Blockers)
	}
}

func TestConditionBlockers(t *testing.T) {
	cat := mapping.MustDefault()
	pol := model.AlertPolicy{ID: "1", Name: "P"}
	mk := func(typ, nrql string) model.AlertRule {
		return model.AlertRule{ID: "r", PolicyID: "1", Name: "c", Enabled: true, Type: typ, NRQL: nrql,
			Terms: []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: 1, ThresholdDuration: 300}}}
	}
	cases := []struct {
		name       string
		rule       model.AlertRule
		kind, item string
	}{
		{"outlier", mk("OUTLIER", qCount), BlockerConditionType, "OUTLIER"},
		{"unknown type", mk("MAGIC", qCount), BlockerConditionType, "MAGIC"},
		{"unknown event type", mk("STATIC", "SELECT count(*) FROM Foo"), BlockerEventType, "Foo"},
		{"unmodelled NRQL", mk("STATIC", "SELECT count(*) FROM Transaction LOOKUP t ON a"), BlockerNRQLUnmodeled, "LOOKUP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := TranslateRule(tc.rule, pol, nil, cat)
			if r.Status != StatusManual {
				t.Fatalf("status = %s, reasons %v", r.Status, r.Reasons)
			}
			if !hasBlocker(r.Blockers, tc.kind, tc.item) {
				t.Errorf("blockers = %+v, want {%s %s}; reasons %v", r.Blockers, tc.kind, tc.item, r.Reasons)
			}
		})
	}
}
