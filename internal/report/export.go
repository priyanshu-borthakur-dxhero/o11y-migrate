package report

import (
	"strings"

	"o11y-migrate/internal/model"
)

// This file exports the small helpers other renderers (internal/assess) share
// with the basic report, so the entity kinds, tag text and condition wording
// can never drift apart.

// EntityKind returns the display kind of an entity: "Service", "Host",
// "Browser app", "Workload", "Dashboard" or "Other (<domain>)".
func EntityKind(e model.Entity) string {
	k := entityKind(e)
	if k == kindDashboard {
		return "Dashboard"
	}
	return kindLabel(k, e)
}

// IsDashboardEntity reports whether e is a dashboard found by entity search.
// Dashboards are listed from Inventory.Dashboards, not from the entity list.
func IsDashboardEntity(e model.Entity) bool { return entityKind(e) == kindDashboard }

// FormatTags renders tags as "key=a|b, key2=c", keys sorted.
func FormatTags(tags map[string][]string) string { return formatTags(tags) }

// FormatThreshold renders one alert term, for example
// "critical: above 5 for 5m, all of the time".
func FormatThreshold(t model.Threshold) string { return formatThreshold(t) }

// FormatSeconds renders 300 as "5m", 90 as "1m30s", 3600 as "1h".
func FormatSeconds(s int) string { return formatSeconds(s) }

// Signal summarises the signal settings of a condition (window, aggregation
// method, delay, loss of signal...) in one line; empty when all are defaults.
func Signal(r model.AlertRule) string { return conditionRow(r).Signal }

// Thresholds renders every term of a condition.
func Thresholds(r model.AlertRule) []string { return conditionRow(r).Thresholds }

// JoinNames resolves ids to names (falling back to the id), sorted, comma
// separated.
func JoinNames(ids []string, names map[string]string) string {
	return joinNames(ids, names)
}

// DescribeFilter renders a workflow filter as "attribute operator v1, v2".
func DescribeFilter(f model.WorkflowFilter) string {
	s := f.Attribute
	if f.Operator != "" {
		s += " " + strings.ToLower(strings.ReplaceAll(f.Operator, "_", " "))
	}
	if len(f.Values) > 0 {
		s += " " + strings.Join(f.Values, ", ")
	}
	return s
}
