// Package report renders the migration report: a single self-contained HTML
// file (inline CSS, no scripts, no external requests). Every value is escaped
// by html/template, and notification addresses are masked before they reach
// the template.
package report

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"o11y-migrate/internal/model"
)

type card struct {
	Label string
	Value int
}

type entityRow struct {
	Name, Kind, Type, GUID, Tags string
}

type dashRow struct {
	Name, GUID, Description   string
	Pages, Widgets, Variables int
	Types                     string
}

type condRow struct {
	ID, Name, Type, NRQL string
	Enabled              bool
	Thresholds           []string
	Signal               string
}

type policyView struct {
	ID, Name, Preference string
	Workflows            string
	Conditions           []condRow
}

type workflowRow struct {
	Name     string
	Enabled  bool
	Policies string
	Targets  string
}

type destRow struct {
	Name, Kind, Address string
}

type view struct {
	Source, Region, Captured string
	AccountID                int64
	Summary                  string
	Cards                    []card
	Entities                 []entityRow
	Dashboards               []dashRow
	Policies                 []policyView
	Workflows                []workflowRow
	Destinations             []destRow
}

var tmpl = template.Must(template.New("report").Parse(pageTemplate))

// Render writes the HTML report for inv to w. A nil inventory is an error; an
// empty one renders every section with an empty-state message.
func Render(inv *model.Inventory, w io.Writer) error {
	if inv == nil {
		return errors.New("report: nil inventory")
	}
	if err := tmpl.Execute(w, buildView(inv)); err != nil {
		return fmt.Errorf("report: render: %w", err)
	}
	return nil
}

func buildView(inv *model.Inventory) view {
	c := Count(inv)
	v := view{
		Source:    inv.Source,
		Region:    inv.Region,
		AccountID: inv.AccountID,
		Summary:   Summary(inv),
	}
	if !inv.CapturedAt.IsZero() {
		v.Captured = inv.CapturedAt.UTC().Format(time.RFC3339)
	}
	v.Cards = []card{
		{"Services", c.Services}, {"Hosts", c.Hosts}, {"Browser apps", c.BrowserApps},
		{"Dashboards", c.Dashboards}, {"Widgets", c.Widgets},
		{"Policies", c.Policies}, {"Conditions", c.Conditions},
		{"Workflows", c.Workflows}, {"Destinations", c.Destinations},
	}
	if c.Workloads > 0 {
		v.Cards = append(v.Cards, card{"Workloads", c.Workloads})
	}

	// Entities (dashboards are listed in their own section).
	for _, e := range inv.Entities {
		k := entityKind(e)
		if k == kindDashboard {
			continue
		}
		v.Entities = append(v.Entities, entityRow{
			Name: e.Name, Kind: kindLabel(k, e), Type: e.Type, GUID: e.GUID, Tags: formatTags(e.Tags),
		})
	}
	sort.SliceStable(v.Entities, func(i, j int) bool {
		a, b := v.Entities[i], v.Entities[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.GUID < b.GUID
	})

	// Dashboards.
	for _, d := range inv.Dashboards {
		row := dashRow{Name: d.Name, GUID: d.GUID, Description: d.Description, Pages: len(d.Pages), Variables: len(d.Variables)}
		types := map[string]int{}
		for _, p := range d.Pages {
			row.Widgets += len(p.Widgets)
			for _, wg := range p.Widgets {
				t := wg.Visualization
				if t == "" {
					t = "(unknown)"
				}
				types[t]++
			}
		}
		row.Types = formatCounts(types)
		v.Dashboards = append(v.Dashboards, row)
	}
	sort.SliceStable(v.Dashboards, func(i, j int) bool { return v.Dashboards[i].Name < v.Dashboards[j].Name })

	// Workflows per policy, and policies with their conditions.
	policyName := map[string]string{}
	for _, p := range inv.Policies {
		policyName[p.ID] = p.Name
	}
	targetName := map[string]string{}
	for _, t := range inv.Destinations {
		targetName[t.ID] = t.Name
	}
	wfByPolicy := map[string][]string{}
	for _, wf := range inv.Workflows {
		for _, pid := range wf.PolicyIDs {
			wfByPolicy[pid] = append(wfByPolicy[pid], wf.Name)
		}
		v.Workflows = append(v.Workflows, workflowRow{
			Name: wf.Name, Enabled: wf.Enabled,
			Policies: joinNames(wf.PolicyIDs, policyName),
			Targets:  joinNames(wf.TargetIDs, targetName),
		})
	}
	sort.SliceStable(v.Workflows, func(i, j int) bool { return v.Workflows[i].Name < v.Workflows[j].Name })

	rulesByPolicy := map[string][]condRow{}
	for _, r := range inv.Rules {
		rulesByPolicy[r.PolicyID] = append(rulesByPolicy[r.PolicyID], conditionRow(r))
	}
	for _, p := range inv.Policies {
		v.Policies = append(v.Policies, policyView{
			ID: p.ID, Name: p.Name, Preference: p.IncidentPreference,
			Workflows:  strings.Join(sortedCopy(wfByPolicy[p.ID]), ", "),
			Conditions: sortedConds(rulesByPolicy[p.ID]),
		})
		delete(rulesByPolicy, p.ID)
	}
	sort.SliceStable(v.Policies, func(i, j int) bool { return v.Policies[i].Name < v.Policies[j].Name })
	// Conditions whose policy was not discovered must not disappear.
	var orphanIDs []string
	for id := range rulesByPolicy {
		orphanIDs = append(orphanIDs, id)
	}
	sort.Strings(orphanIDs)
	for _, id := range orphanIDs {
		name := "Unknown policy"
		if id != "" {
			name += " " + id
		}
		v.Policies = append(v.Policies, policyView{ID: id, Name: name, Conditions: sortedConds(rulesByPolicy[id])})
	}

	// Destinations: addresses are masked here, never in the template.
	for _, t := range inv.Destinations {
		v.Destinations = append(v.Destinations, destRow{Name: t.Name, Kind: t.Kind, Address: MaskAddress(t.Address)})
	}
	sort.SliceStable(v.Destinations, func(i, j int) bool {
		a, b := v.Destinations[i], v.Destinations[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	return v
}

func kindLabel(k kind, e model.Entity) string {
	switch k {
	case kindService:
		return "Service"
	case kindHost:
		return "Host"
	case kindBrowser:
		return "Browser app"
	case kindWorkload:
		return "Workload"
	}
	if e.Domain != "" {
		return "Other (" + e.Domain + ")"
	}
	return "Other"
}

func formatTags(tags map[string][]string) string {
	if len(tags) == 0 {
		return ""
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+strings.Join(tags[k], "|"))
	}
	return strings.Join(parts, ", ")
}

// formatCounts renders {"viz.line":3,"viz.billboard":1} as
// "viz.line x3, viz.billboard x1", most frequent first.
func formatCounts(m map[string]int) string {
	type kv struct {
		k string
		n int
	}
	list := make([]kv, 0, len(m))
	for k, n := range m {
		list = append(list, kv{k, n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].k < list[j].k
	})
	parts := make([]string, len(list))
	for i, e := range list {
		parts[i] = fmt.Sprintf("%s ×%d", e.k, e.n)
	}
	return strings.Join(parts, ", ")
}

// joinNames resolves ids to names (falling back to the id), sorted.
func joinNames(ids []string, names map[string]string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if n, ok := names[id]; ok && n != "" {
			out = append(out, n)
		} else {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return c
}

func sortedConds(c []condRow) []condRow {
	sort.SliceStable(c, func(i, j int) bool { return c[i].Name < c[j].Name })
	return c
}

func conditionRow(r model.AlertRule) condRow {
	row := condRow{ID: r.ID, Name: r.Name, Type: r.Type, NRQL: r.NRQL, Enabled: r.Enabled}
	for _, t := range r.Terms {
		row.Thresholds = append(row.Thresholds, formatThreshold(t))
	}
	var sig []string
	if r.AggregationWindow > 0 {
		sig = append(sig, "window "+formatSeconds(r.AggregationWindow))
	}
	if r.AggregationMethod != "" {
		sig = append(sig, r.AggregationMethod)
	}
	if r.AggregationDelay > 0 {
		sig = append(sig, "delay "+formatSeconds(r.AggregationDelay))
	}
	if r.AggregationTimer > 0 {
		sig = append(sig, "timer "+formatSeconds(r.AggregationTimer))
	}
	if r.SlideBy > 0 {
		sig = append(sig, "slide by "+formatSeconds(r.SlideBy))
	}
	if r.BaselineDirection != "" {
		sig = append(sig, "direction "+r.BaselineDirection)
	}
	if r.ExpirationDuration > 0 {
		s := "loss of signal after " + formatSeconds(r.ExpirationDuration)
		switch {
		case r.OpenViolationOnExpiration:
			s += " (open violation)"
		case r.CloseViolationsOnExpiration:
			s += " (close violations)"
		}
		sig = append(sig, s)
	}
	row.Signal = strings.Join(sig, " · ")
	return row
}

var operatorText = map[string]string{
	"ABOVE": "above", "BELOW": "below", "EQUALS": "equals", "NOT_EQUALS": "not equal to",
	"ABOVE_OR_EQUALS": "at or above", "BELOW_OR_EQUALS": "at or below",
}

func formatThreshold(t model.Threshold) string {
	op := operatorText[t.Operator]
	if op == "" {
		op = strings.ToLower(t.Operator)
	}
	s := fmt.Sprintf("%s: %s %s for %s", strings.ToLower(t.Priority), op,
		strconv.FormatFloat(t.Value, 'g', -1, 64), formatSeconds(t.ThresholdDuration))
	switch t.ThresholdOccurrences {
	case "ALL":
		s += ", all of the time"
	case "AT_LEAST_ONCE":
		s += ", at least once"
	case "":
	default:
		s += ", " + strings.ToLower(t.ThresholdOccurrences)
	}
	return s
}

// formatSeconds renders 300 as "5m", 90 as "1m30s", 3600 as "1h".
func formatSeconds(s int) string {
	if s <= 0 {
		return "0s"
	}
	var b strings.Builder
	if h := s / 3600; h > 0 {
		fmt.Fprintf(&b, "%dh", h)
		s %= 3600
	}
	if m := s / 60; m > 0 {
		fmt.Fprintf(&b, "%dm", m)
		s %= 60
	}
	if s > 0 {
		fmt.Fprintf(&b, "%ds", s)
	}
	return b.String()
}
