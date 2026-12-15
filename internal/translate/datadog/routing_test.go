package datadog

import (
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

func routedInv(filters []model.WorkflowFilter, ruleName string) *model.Inventory {
	return &model.Inventory{
		Policies: []model.AlertPolicy{{ID: "P1", Name: "Policy"}},
		Rules: []model.AlertRule{{ID: "R1", PolicyID: "P1", Name: ruleName, Enabled: true, Type: "STATIC",
			NRQL:              "SELECT count(*) FROM Transaction WHERE appName = 'a'",
			AggregationWindow: 60, Terms: []model.Threshold{{Priority: "CRITICAL", Operator: "ABOVE", Value: 5, ThresholdDuration: 60}}}},
		Destinations: []model.NotifyTarget{{ID: "D1", Name: "oncall", Kind: "EMAIL", Address: "oncall@example.com"}},
		Workflows:    []model.Workflow{{ID: "W1", Name: "wf", Enabled: true, PolicyIDs: []string{"P1"}, TargetIDs: []string{"D1"}, Filters: filters}},
	}
}

func TestPriorityFilterGatesHandleByState(t *testing.T) {
	inv := routedInv([]model.WorkflowFilter{{Attribute: "priority", Operator: "EXACTLY_MATCHES", Values: []string{"CRITICAL"}}}, "r")
	r := TranslateAll(inv, mapping.MustDefault())[0]
	if !strings.Contains(r.Monitor.Message, "{{#is_alert}}@oncall@example.com{{/is_alert}}") {
		t.Fatalf("handle not gated to alert state:\n%s", r.Monitor.Message)
	}
}

func TestConditionNameFilterExcludesOtherRules(t *testing.T) {
	f := []model.WorkflowFilter{{Attribute: "labels.conditionName", Operator: "CONTAINS", Values: []string{"checkout"}}}
	hit := TranslateAll(routedInv(f, "checkout latency"), mapping.MustDefault())[0]
	if len(hit.Handles) != 1 {
		t.Fatalf("matching rule must be routed: %v", hit.Handles)
	}
	miss := TranslateAll(routedInv(f, "search latency"), mapping.MustDefault())[0]
	if len(miss.Handles) != 0 || miss.Status != StatusAutoWarn || !strings.Contains(strings.Join(miss.Reasons, "\n"), "fire silently") {
		t.Fatalf("excluded rule must warn about silence: status=%s handles=%v reasons=%v", miss.Status, miss.Handles, miss.Reasons)
	}
}

func TestUnknownFilterWarnsInsteadOfDropping(t *testing.T) {
	f := []model.WorkflowFilter{{Attribute: "accumulations.tag.team", Operator: "EQUAL", Values: []string{"payments"}}}
	r := TranslateAll(routedInv(f, "r"), mapping.MustDefault())[0]
	if r.Status != StatusAutoWarn || !strings.Contains(strings.Join(r.Reasons, "\n"), "accumulations.tag.team") {
		t.Fatalf("status=%s reasons=%v", r.Status, r.Reasons)
	}
}

func TestConditionFieldsFillRunbookViolationLimit(t *testing.T) {
	inv := routedInv(nil, "r")
	zero := 0.0
	inv.Rules[0].FillOption, inv.Rules[0].FillValue = "STATIC", &zero
	inv.Rules[0].RunbookURL = "https://wiki.example.com/runbook"
	inv.Rules[0].ViolationTimeLimitSeconds = 86400
	r := TranslateAll(inv, mapping.MustDefault())[0]
	all := strings.Join(r.Reasons, "\n")
	if r.Status != StatusAutoWarn || !strings.Contains(all, "gap filling is STATIC") || !strings.Contains(all, "violation_time_limit=86400s") {
		t.Fatalf("status=%s reasons=%s", r.Status, all)
	}
	if !strings.Contains(r.Monitor.Message, "Runbook: https://wiki.example.com/runbook") {
		t.Fatalf("runbook missing:\n%s", r.Monitor.Message)
	}
}

func TestCloseOnExpirationResolvesOnMissingData(t *testing.T) {
	inv := routedInv(nil, "r")
	inv.Rules[0].ExpirationDuration = 600
	inv.Rules[0].CloseViolationsOnExpiration = true
	r := TranslateAll(inv, mapping.MustDefault())[0]
	if r.Monitor.Options.OnMissingData != "resolve" {
		t.Fatalf("on_missing_data = %q", r.Monitor.Options.OnMissingData)
	}
}

func TestPriorityMapsCriticalToP2AndWarningToP3(t *testing.T) {
	r := TranslateAll(routedInv(nil, "r"), mapping.MustDefault())[0]
	if r.Monitor.Priority != 2 {
		t.Fatalf("priority = %d, want 2", r.Monitor.Priority)
	}
	if r.Monitor.Options.Thresholds.Warning != nil && !strings.Contains(r.Monitor.Message, "override_priority 'P3'") {
		t.Errorf("warning block lacks override_priority: %s", r.Monitor.Message)
	}
}

func TestPerConditionGroupedMonitorNotifiesOnce(t *testing.T) {
	r := rule("SELECT average(duration) FROM Transaction WHERE appName = 'a' FACET host")
	for pref, want := range map[string]bool{"PER_CONDITION": true, "PER_POLICY": false} {
		res := TranslateRule(r, model.AlertPolicy{ID: "1001", Name: "p", IncidentPreference: pref}, nil, cat(t))
		if got := len(res.Monitor.Options.NotifyBy) == 1; got != want {
			t.Errorf("%s: notify_by=%v (query %q)", pref, res.Monitor.Options.NotifyBy, res.Monitor.Query)
		}
	}
}

func TestDescriptionTagVariablesAreRewritten(t *testing.T) {
	r := rule("SELECT average(duration) FROM Transaction WHERE appName = 'a' FACET host")
	r.Description = "Slow on {{tags.host}} in {{tags.region}}"
	res := TranslateRule(r, model.AlertPolicy{ID: "1001", Name: "p", IncidentPreference: "PER_CONDITION"}, nil, cat(t))
	if !strings.Contains(res.Monitor.Message, "Slow on {{host.name}} in ") || strings.Contains(res.Monitor.Message, "tags.") {
		t.Errorf("message = %q", res.Monitor.Message)
	}
	if !hasReason(res, "{{tags.region}} was removed") {
		t.Errorf("no warning: %v", res.Reasons)
	}
}
