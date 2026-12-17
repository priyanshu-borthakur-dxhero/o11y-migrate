package datadog

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

// Slug lower-cases s and collapses every run of non-alphanumerics to "-".
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// cannotMap means "valid NRQL, but no standard Datadog form": the caller may
// try DDSQL before giving up.
type cannotMap struct {
	why string
	// blocker, when set, is the structured cause (see Blocker).
	blocker *Blocker
}

func (e *cannotMap) Error() string { return e.why }

func cannot(format string, a ...any) error { return &cannotMap{why: fmt.Sprintf(format, a...)} }

// cannotFor is cannot with a structured cause for reports.
func cannotFor(kind, name, format string, a ...any) error {
	return &cannotMap{why: fmt.Sprintf(format, a...), blocker: &Blocker{Kind: kind, Name: name}}
}

// builder accumulates reasons and the status while one rule is translated.
type builder struct {
	cat    *mapping.Catalog
	rule   model.AlertRule
	policy model.AlertPolicy
	res    Result

	warned bool

	// condHandles maps a handle to the monitor states it is notified in, when a
	// workflow's priority filter gates it.
	condHandles map[string][]string
}

// addReason appends a reason unless the identical one is already present.
func (b *builder) addReason(s string) {
	for _, r := range b.res.Reasons {
		if r == s {
			return
		}
	}
	b.res.Reasons = append(b.res.Reasons, s)
}

func (b *builder) note(format string, a ...any) {
	b.addReason(PrefixNote + fmt.Sprintf(format, a...))
}

func (b *builder) warn(format string, a ...any) {
	b.warned = true
	b.addReason(PrefixWarn + fmt.Sprintf(format, a...))
}

func (b *builder) manual(format string, a ...any) {
	b.res.Status = StatusManual
	b.res.Reasons = append(b.res.Reasons, PrefixManual+fmt.Sprintf(format, a...))
}

// block records a structured cause for the manual status of the item (once per
// distinct cause).
func (b *builder) block(kind, name string) {
	bl := Blocker{Kind: kind, Name: name}
	for _, x := range b.res.Blockers {
		if x == bl {
			return
		}
	}
	b.res.Blockers = append(b.res.Blockers, bl)
}

// blockErr records the structured cause carried by a cannotMap error, if any.
func (b *builder) blockErr(err error) {
	var cm *cannotMap
	if errors.As(err, &cm) && cm.blocker != nil {
		b.block(cm.blocker.Kind, cm.blocker.Name)
	}
}

// roundNum trims float noise (95*0.01 = 0.9500000000000001).
func roundNum(v float64) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 12, 64), 64)
	if err != nil || math.IsNaN(r) {
		return v
	}
	return r
}

// fmtNum renders a number for a query without exponent notation.
func fmtNum(v float64) string {
	return strconv.FormatFloat(roundNum(v), 'f', -1, 64)
}

func fptr(v float64) *float64 { r := roundNum(v); return &r }

// comparator maps an NR operator to the Datadog query comparator.
func comparator(op string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(op)) {
	case "ABOVE":
		return ">", true
	case "ABOVE_OR_EQUALS":
		return ">=", true
	case "BELOW":
		return "<", true
	case "BELOW_OR_EQUALS":
		return "<=", true
	case "EQUALS":
		return "==", true
	case "NOT_EQUALS":
		return "!=", true
	}
	return "", false
}

func isBelow(cmp string) bool { return cmp == "<" || cmp == "<=" }

// window converts seconds to a Datadog evaluation window.
type window struct {
	Minutes int
	Adjust  string // non-empty explains a rounding
}

// pickWindow rounds secs up to an allowed window (minutes).
func pickWindow(secs int, allowed []int) window {
	mins := (secs + 59) / 60
	if mins < 1 {
		mins = 1
	}
	var w window
	for _, a := range allowed {
		if a >= mins {
			w.Minutes = a
			break
		}
	}
	if w.Minutes == 0 {
		w.Minutes = allowed[len(allowed)-1]
	}
	if secs%60 != 0 || w.Minutes != mins {
		w.Adjust = fmt.Sprintf("evaluation window %ds rounded to %s", secs, w.Metric())
	}
	return w
}

func (w window) unit() (int, string) {
	m := w.Minutes
	switch {
	case m%10080 == 0:
		return m / 10080, "w"
	case m%1440 == 0:
		return m / 1440, "d"
	case m%60 == 0:
		return m / 60, "h"
	}
	return m, "m"
}

// Metric is the metric-monitor form: last_5m.
func (w window) Metric() string { n, u := w.unit(); return fmt.Sprintf("last_%d%s", n, u) }

// Search is the log/RUM-monitor form: 5m.
func (w window) Search() string { n, u := w.unit(); return fmt.Sprintf("%d%s", n, u) }

// pickTerms finds the single CRITICAL and optional WARNING term.
func pickTerms(terms []model.Threshold) (crit, warn *model.Threshold, err error) {
	for i := range terms {
		t := &terms[i]
		switch strings.ToUpper(strings.TrimSpace(t.Priority)) {
		case "CRITICAL":
			if crit != nil {
				return nil, nil, fmt.Errorf("more than one CRITICAL term")
			}
			crit = t
		case "WARNING":
			if warn != nil {
				return nil, nil, fmt.Errorf("more than one WARNING term")
			}
			warn = t
		default:
			return nil, nil, fmt.Errorf("unknown term priority %q", t.Priority)
		}
	}
	if crit == nil {
		return nil, nil, fmt.Errorf("no CRITICAL term")
	}
	return crit, warn, nil
}

// tags builds the standard tag set.
func (b *builder) tags() []string {
	pslug := Slug(b.policy.Name)
	if pslug == "" {
		pslug = Slug(b.rule.PolicyID)
	}
	if pslug == "" {
		pslug = "unknown"
	}
	b.res.PolicySlug = pslug
	t := []string{
		"migrated-by:o11y-migrate",
		"source:newrelic",
		"nr-guid:" + strings.ToLower(b.rule.ID),
		"team:" + Slug(b.cat.Defaults.Team),
		"nr-policy:" + pslug,
	}
	if !b.rule.Enabled {
		t = append(t, "nr-enabled:false")
	}
	return t
}

// Handle maps a notification target to an @handle. reason is non-empty when
// a human has to finish the wiring; the handle may then be empty.
func Handle(t model.NotifyTarget) (handle, reason string) {
	switch strings.ToUpper(t.Kind) {
	case "EMAIL":
		if strings.TrimSpace(t.Address) == "" {
			return "", PrefixWarn + fmt.Sprintf("email target %q has no address in the inventory; add its @address by hand", t.Name)
		}
		return "@" + strings.TrimSpace(t.Address), ""
	case "WEBHOOK":
		h := "@webhook-" + Slug(t.Name)
		return h, PrefixNote + fmt.Sprintf("webhook target %q needs a Datadog webhook integration named %q (not created by this tool); the NR payload template is not carried over", t.Name, strings.TrimPrefix(h, "@webhook-"))
	case "SLACK":
		return "", PrefixWarn + fmt.Sprintf("Slack target %q needs an @slack-<workspace>-<channel> handle added by hand (channel is not in the inventory)", t.Name)
	case "PAGERDUTY":
		return "", PrefixWarn + fmt.Sprintf("PagerDuty target %q needs an @pagerduty-<service> handle added by hand (service mapping is not in the inventory)", t.Name)
	}
	return "", PrefixWarn + fmt.Sprintf("notification target %q (kind %s) has no automatic Datadog handle; add one by hand", t.Name, t.Kind)
}
