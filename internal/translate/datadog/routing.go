package datadog

import (
	"fmt"
	"strings"

	"o11y-migrate/internal/model"
)

// A New Relic workflow notifies only for issues that match its issuesFilter.
// Besides "policy is X" the filter may test the issue's priority, the condition
// name, tags and more. This file decides, per rule and target, whether the
// target is reached and under which Datadog monitor states.
//
// The attribute names ("priority", "...conditionName") follow the NerdGraph
// workflow docs and have not been verified against a live account that uses
// them (the test bed has no filtered workflow yet), so anything not recognised
// is reported, never silently dropped.

type route struct {
	skip   bool     // the filter excludes this rule
	states []string // Datadog states to notify on ("alert", "warning"); empty = all
	warns  []string // filters that could not be translated
}

func isPositive(op string) bool {
	switch strings.ToUpper(op) {
	case "", "EQUAL", "EXACTLY_MATCHES", "IS", "CONTAINS", "STARTS_WITH", "ENDS_WITH":
		return true
	}
	return false
}

// matchString applies a New Relic string operator; ok is false for unknown ones.
func matchString(op string, values []string, s string) (match, ok bool) {
	op = strings.ToUpper(op)
	test := func(f func(v string) bool) bool {
		for _, v := range values {
			if f(v) {
				return true
			}
		}
		return false
	}
	switch op {
	case "", "EQUAL", "EXACTLY_MATCHES", "IS":
		return test(func(v string) bool { return v == s }), true
	case "DOES_NOT_EQUAL", "DOES_NOT_EXACTLY_MATCH", "IS_NOT":
		return !test(func(v string) bool { return v == s }), true
	case "CONTAINS":
		return test(func(v string) bool { return strings.Contains(s, v) }), true
	case "DOES_NOT_CONTAIN":
		return !test(func(v string) bool { return strings.Contains(s, v) }), true
	case "STARTS_WITH":
		return test(func(v string) bool { return strings.HasPrefix(s, v) }), true
	case "ENDS_WITH":
		return test(func(v string) bool { return strings.HasSuffix(s, v) }), true
	}
	return false, false
}

func evalFilters(filters []model.WorkflowFilter, rule model.AlertRule) route {
	var r route
	for _, f := range filters {
		attr := strings.ToLower(f.Attribute)
		label := fmt.Sprintf("%s %s %v", f.Attribute, strings.ToLower(f.Operator), f.Values)
		switch {
		case strings.Contains(attr, "priority"):
			if !isPositive(f.Operator) || strings.EqualFold(f.Operator, "CONTAINS") {
				r.warns = append(r.warns, label)
				continue
			}
			for _, v := range f.Values {
				// New Relic issue priority: CRITICAL comes from a critical threshold,
				// HIGH from a warning one (MEDIUM and LOW only from manual severity).
				if strings.EqualFold(v, "CRITICAL") {
					r.states = appendOnce(r.states, "alert")
				} else {
					r.states = appendOnce(r.states, "warning")
				}
			}
		case strings.Contains(attr, "conditionname"):
			match, ok := matchString(f.Operator, f.Values, rule.Name)
			if !ok {
				r.warns = append(r.warns, label)
				continue
			}
			if !match {
				r.skip = true
			}
		default:
			r.warns = append(r.warns, label)
		}
	}
	return r
}

func appendOnce(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// stateBlocks wraps a handle so it is notified only in the given states.
func stateBlocks(handle string, states []string) string {
	var sb strings.Builder
	for _, st := range states {
		tag := "is_alert"
		if st == "warning" {
			tag = "is_warning"
		}
		fmt.Fprintf(&sb, "{{#%s}}%s{{/%s}}", tag, handle, tag)
	}
	return sb.String()
}
