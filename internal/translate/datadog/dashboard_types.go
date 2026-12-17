package datadog

// Dashboard translation: vendor-neutral New Relic dashboards (model.Dashboard)
// become Datadog dashboards. It follows the same conventions as the alert path:
//
//   - every widget carries a Status and Reasons (auto, auto_ddsql, auto_warn,
//     manual) using the same reason prefixes ("note: ", "warn: ", "ddsql: ",
//     "manual: ");
//   - nothing is dropped silently: a widget that cannot be translated still
//     appears in the Datadog dashboard as a markdown note that says
//     "NOT MIGRATED: <reason>" and carries the original NRQL;
//   - queries are built by the SAME code as the alert path (builder.standard for
//     metric/log/RUM queries, sqlGen for DDSQL drafts), so a widget and a
//     monitor over the same NRQL always agree.
//
// Multi-page New Relic dashboards: one Datadog dashboard per New Relic page,
// titled "<dashboard> - <page>". The alternative, one dashboard with a group
// widget per page, was rejected because (1) group widgets only hold "ordered"
// children and cannot nest, so the New Relic grid positions would be lost,
// (2) a collapsed group hides widgets, which is the opposite of "nothing
// dropped silently", and (3) one resource per page makes drift and cleanup
// (terraform destroy, tag search) page-granular. A single-page dashboard keeps
// its plain name.
//
// Layout: Datadog "ordered" dashboards with reflow_type "fixed" use a
// 12-column grid and honour each widget's x, y, width, height, which maps 1:1
// onto the New Relic 12-column grid (x = column-1, y = row-1). Datadog's
// "free" layout is pixel-based and would not match the grid.

import (
	"fmt"
	"sort"
	"strings"

	"o11y-migrate/internal/model"
)

// Layout is a widget position on the 12-column Datadog grid.
type Layout struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// WidgetResult is the translation of one New Relic widget.
type WidgetResult struct {
	Page          int      `json:"page"`  // page index in the source dashboard
	Index         int      `json:"index"` // widget index in the page
	ID            string   `json:"id"`    // New Relic widget id
	Title         string   `json:"title"`
	Visualization string   `json:"visualization"`
	NRQL          []string `json:"nrql,omitempty"`

	Status  Status   `json:"status"`
	Reasons []string `json:"reasons"`
	// Blockers are the structured causes of a manual status (see Blocker).
	Blockers []Blocker `json:"blockers,omitempty"`

	// DDID is the stable Datadog widget id (derived from the New Relic ids).
	DDID   int64  `json:"ddId"`
	Layout Layout `json:"layout"`

	// Definition is the Datadog widget definition. It is always filled: for
	// auto_ddsql and manual items it is the markdown note that stands in for
	// the widget.
	Definition map[string]any `json:"definition"`

	// DDSQL is the draft (status auto_ddsql); Placement says where it goes.
	DDSQL          string `json:"ddsql,omitempty"`
	DDSQLPlacement string `json:"ddsqlPlacement,omitempty"`

	// Source is the original widget, kept so drafts carry it.
	Source model.Widget `json:"source"`
}

// Placeholder reports whether the widget is a note standing in for something a
// human must finish (auto_ddsql, manual).
func (w WidgetResult) Placeholder() bool {
	return w.Status == StatusManual || w.Status == StatusAutoDDSQL
}

// TemplateVariable is a Datadog dashboard template variable.
type TemplateVariable struct {
	Name            string   `json:"name"`
	Prefix          string   `json:"prefix,omitempty"`
	AvailableValues []string `json:"available_values,omitempty"`
	Defaults        []string `json:"defaults,omitempty"`
}

// VariableResult is the translation of one New Relic dashboard variable.
type VariableResult struct {
	Name     string            `json:"name"`
	Title    string            `json:"title,omitempty"`
	Type     string            `json:"type"`
	Status   Status            `json:"status"`
	Reasons  []string          `json:"reasons"`
	Variable *TemplateVariable `json:"variable,omitempty"` // nil when manual
	Source   model.Variable    `json:"source"`
}

// PageResult is one New Relic page and the Datadog dashboard it becomes.
type PageResult struct {
	PageGUID  string `json:"pageGuid"`
	PageName  string `json:"pageName"`
	PageIndex int    `json:"pageIndex"`

	// Title is the Datadog dashboard title; Key is a stable resource key.
	Title       string   `json:"title"`
	Key         string   `json:"key"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`

	Status  Status   `json:"status"`
	Reasons []string `json:"reasons"`

	Variables []VariableResult `json:"variables,omitempty"` // variables this page uses
	Widgets   []WidgetResult   `json:"widgets"`
}

// DashboardResult is the translation of one New Relic dashboard: one
// PageResult per page, a roll-up and the dashboard-level reasons.
type DashboardResult struct {
	GUID        string `json:"guid"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`

	// Status is the roll-up: the least automatic status of any widget or
	// variable (manual > auto_ddsql > auto_warn > auto).
	Status  Status   `json:"status"`
	Reasons []string `json:"reasons"`

	Pages     []PageResult     `json:"pages"`
	Variables []VariableResult `json:"variables,omitempty"`

	Source model.Dashboard `json:"source"`
}

// Widgets returns every widget result of every page, in page order.
func (d DashboardResult) Widgets() []WidgetResult {
	var out []WidgetResult
	for _, p := range d.Pages {
		out = append(out, p.Widgets...)
	}
	return out
}

func statusRank(s Status) int {
	switch s {
	case StatusManual:
		return 3
	case StatusAutoDDSQL:
		return 2
	case StatusAutoWarn:
		return 1
	}
	return 0
}

// Rollup returns the least automatic of the statuses (auto when empty).
func Rollup(ss ...Status) Status {
	worst := StatusAuto
	for _, s := range ss {
		if statusRank(s) > statusRank(worst) {
			worst = s
		}
	}
	return worst
}

// DashboardSummary counts dashboards (by roll-up) and widgets per status.
type DashboardSummary struct {
	Dashboards int            `json:"dashboards"`
	Pages      int            `json:"pages"`
	Widgets    int            `json:"widgets"`
	Variables  int            `json:"variables"`
	Roll       map[Status]int `json:"dashboardStatus"`
	WidgetCnt  map[Status]int `json:"widgetStatus"`
	VarCnt     map[Status]int `json:"variableStatus"`
}

func zeroCounts() map[Status]int {
	m := map[Status]int{}
	for _, st := range Statuses {
		m[st] = 0
	}
	return m
}

// SummarizeDashboards counts roll-ups, widgets and variables per status.
func SummarizeDashboards(ds []DashboardResult) DashboardSummary {
	s := DashboardSummary{Roll: zeroCounts(), WidgetCnt: zeroCounts(), VarCnt: zeroCounts()}
	for _, d := range ds {
		s.Dashboards++
		s.Roll[d.Status]++
		s.Pages += len(d.Pages)
		for _, v := range d.Variables {
			s.Variables++
			s.VarCnt[v.Status]++
		}
		for _, w := range d.Widgets() {
			s.Widgets++
			s.WidgetCnt[w.Status]++
		}
	}
	return s
}

func countString(m map[Status]int) string {
	parts := make([]string, 0, len(Statuses))
	for _, st := range Statuses {
		parts = append(parts, fmt.Sprintf("%s %d", st, m[st]))
	}
	return strings.Join(parts, " · ")
}

// String renders "2 dashboards (5 pages): auto 1 · ...; 40 widgets: auto 30 · ...".
func (s DashboardSummary) String() string {
	return fmt.Sprintf("%d dashboards (%d pages): %s; %d widgets: %s",
		s.Dashboards, s.Pages, countString(s.Roll), s.Widgets, countString(s.WidgetCnt))
}

// dashboardTags returns the tag set of a Datadog dashboard. Datadog accepts only
// "team:<name>" tags on dashboards (any other key is rejected at apply time), so
// the provenance (New Relic guid, tool name) lives in the description instead.
func dashboardTags(team string) []string {
	return []string{"team:" + Slug(team)}
}

// sortedKeys returns the keys of a string-keyed map in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
