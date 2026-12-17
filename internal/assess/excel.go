package assess

import (
	"fmt"
	"strings"
	"time"

	tdd "o11y-migrate/internal/translate/datadog"
	"o11y-migrate/internal/xlsx"
)

// Sheet names of the workbook.
const (
	SheetSummary    = "Summary"
	SheetEntities   = "Entities"
	SheetDashboards = "Dashboards"
	SheetWidgets    = "Widgets"
	SheetConditions = "Alert conditions"
	SheetPolicies   = "Policies & workflows"
	SheetDest       = "Destinations"
	SheetBlockers   = "Blockers"
)

// NotesHeader is the empty last column of the Widgets and Alert conditions
// sheets, left for the consultant.
const NotesHeader = "Consultant notes"

// XLSX renders the assessment as an Excel workbook.
func (a *Assessment) XLSX() ([]byte, error) { return a.Workbook().Bytes() }

// StatusStyle picks the fill of a status cell: auto green, auto_warn and
// auto_ddsql amber, manual red.
func StatusStyle(s tdd.Status) xlsx.Style {
	switch BucketOf(s) {
	case BucketAuto:
		return xlsx.StyleAuto
	case BucketManual:
		return xlsx.StyleManual
	}
	return xlsx.StyleReview
}

func statusCell(s tdd.Status) xlsx.Cell { return xlsx.Styled(string(s), StatusStyle(s)) }

func headerRow(names ...string) []xlsx.Cell {
	row := make([]xlsx.Cell, len(names))
	for i, n := range names {
		row[i] = xlsx.Styled(n, xlsx.StyleHeader)
	}
	return row
}

func wrap(s string) xlsx.Cell { return xlsx.Styled(s, xlsx.StyleWrap) }

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func hours(h float64) xlsx.Cell { return xlsx.Float(h) }

// table sets the header freeze and the autoFilter of a one-table sheet.
func table(s *xlsx.Sheet, header []xlsx.Cell, nrows int, widths ...float64) {
	s.Rows = append([][]xlsx.Cell{header}, s.Rows...)
	s.Widths = widths
	s.FreezeRows = 1
	s.AutoFilter = &xlsx.Range{Row1: 1, Col1: 1, Row2: 1 + nrows, Col2: len(header)}
}

// Workbook builds the workbook (see the Sheet* constants for the sheets).
func (a *Assessment) Workbook() *xlsx.Workbook {
	wb := &xlsx.Workbook{}
	a.summarySheet(wb.AddSheet(SheetSummary))
	a.entitiesSheet(wb.AddSheet(SheetEntities))
	a.dashboardsSheet(wb.AddSheet(SheetDashboards))
	a.widgetsSheet(wb.AddSheet(SheetWidgets))
	a.conditionsSheet(wb.AddSheet(SheetConditions))
	a.policiesSheet(wb.AddSheet(SheetPolicies))
	a.destinationsSheet(wb.AddSheet(SheetDest))
	a.blockersSheet(wb.AddSheet(SheetBlockers))
	return wb
}

func (a *Assessment) summarySheet(s *xlsx.Sheet) {
	s.Widths = []float64{46, 16, 16, 16, 16, 16, 16, 16}
	blank := func() { s.AddRow() }
	section := func(title string) {
		blank()
		s.AddRow(xlsx.Styled(title, xlsx.StyleBold))
	}
	kv := func(k, v string) { s.AddRow(xlsx.Text(k), xlsx.Text(v)) }

	s.AddRow(xlsx.Styled("New Relic migration assessment", xlsx.StyleTitle))
	s.AddRow(xlsx.Styled("Stage 1: scope, readiness and effort before a migration to Datadog. Statuses come from the same translation as `migrate plan`.", xlsx.StyleMuted))

	section("Account")
	kv("Source", a.Account.Source)
	kv("Account id", fmt.Sprint(a.Account.ID))
	kv("Region", a.Account.Region)
	kv("Captured", timeText(a.Account.CapturedAt))
	kv("Tool version", a.Account.ToolVersion)
	kv("Mapping catalog", a.Account.CatalogSource)
	kv("Assessment generated", timeText(a.Account.GeneratedAt))

	c := a.Counts
	section("Inventory")
	s.AddRow(xlsx.Styled("Item", xlsx.StyleHeader), xlsx.Styled("Count", xlsx.StyleHeader))
	for _, r := range []struct {
		n string
		v int
	}{
		{"APM services", c.Services}, {"Hosts", c.Hosts}, {"Browser apps", c.BrowserApps},
		{"Workloads", c.Workloads}, {"Other entities", c.OtherEntities},
		{"Dashboards", c.Dashboards}, {"Dashboard pages", c.Pages}, {"Dashboard widgets", c.Widgets},
		{"Dashboard variables", c.Variables}, {"Alert policies", c.Policies},
		{"Alert conditions", c.Conditions}, {"Workflows", c.Workflows}, {"Destinations", c.Destinations},
	} {
		s.AddRow(xlsx.Text(r.n), xlsx.Int(r.v))
	}

	section("Readiness (what the tool converts)")
	s.AddRow(headerRow("Category", "Total", "Auto", "Review", "Manual", "Auto %")...)
	for _, r := range a.Readiness {
		s.AddRow(xlsx.Text(r.Category), xlsx.Int(r.Total),
			xlsx.IntStyled(r.Auto, xlsx.StyleAuto), xlsx.IntStyled(r.Review, xlsx.StyleReview), xlsx.IntStyled(r.Manual, xlsx.StyleManual),
			xlsx.Float(r.Pct(r.Auto)))
	}
	s.AddRow(xlsx.Styled("auto: converts as is. review: auto_warn (approximation) or auto_ddsql (DDSQL draft added by hand); a human checks it. manual: a human does the work.", xlsx.StyleMuted))

	section("Effort estimate (review time, hours)")
	s.AddRow(headerRow("Category", "Items", "auto", "auto_warn", "auto_ddsql", "manual", "Minutes", "Hours")...)
	for _, l := range a.Effort.Lines {
		s.AddRow(xlsx.Text(l.Category), xlsx.Int(l.Items), xlsx.Int(l.Auto), xlsx.Int(l.AutoWarn), xlsx.Int(l.AutoDDSQL), xlsx.Int(l.Manual),
			xlsx.Float(l.Minutes), hours(l.Hours()))
	}
	s.AddRow(xlsx.Styled("Total", xlsx.StyleBold), xlsx.Text(""), xlsx.Text(""), xlsx.Text(""), xlsx.Text(""), xlsx.Text(""),
		xlsx.Float(a.Effort.Minutes), hours(a.Effort.Hours()))
	blank()
	s.AddRow(headerRow("Weight (minutes per item)", "Minutes")...)
	w := a.Effort.Weights
	for _, r := range []struct {
		n string
		v float64
	}{{"auto", w.Auto}, {"auto_warn", w.AutoWarn}, {"auto_ddsql", w.AutoDDSQL}, {"manual", w.Manual}} {
		s.AddRow(xlsx.Text(r.n), xlsx.Float(r.v))
	}
	s.AddRow(xlsx.Styled("Review-time weights from the mapping catalog (defaults.assessment.minutes; override with --mapping). They estimate consultant time, not tool run time. Entities, policies, workflows and destinations are not weighted.", xlsx.StyleMuted))

	section("Top 10 blockers (manual items, by items blocked)")
	if len(a.Blockers) == 0 {
		s.AddRow(xlsx.Styled("No manual items.", xlsx.StyleMuted))
	} else {
		s.AddRow(headerRow("Cause", "Blocks", "Widgets", "Conditions", "Example")...)
		for _, b := range a.TopBlockers(10) {
			ex := ""
			if len(b.Examples) > 0 {
				ex = b.Examples[0]
			}
			s.AddRow(xlsx.Text(b.Label), xlsx.Int(b.Total()), xlsx.Int(b.Widgets), xlsx.Int(b.Conditions), xlsx.Text(ex))
		}
	}

	section("Not assessed (gaps the consultant must cover)")
	s.AddRow(headerRow("Item", "Note")...)
	for _, n := range a.NotAssessed {
		s.AddRow(xlsx.Text(n.Item), xlsx.Text(n.Note))
	}
}

func (a *Assessment) entitiesSheet(s *xlsx.Sheet) {
	for _, e := range a.Entities {
		s.AddRow(xlsx.Text(e.Name), xlsx.Text(e.Kind), xlsx.Text(e.Type), xlsx.Text(e.Language), xlsx.Text(e.AgentVersion),
			xlsx.Text(e.Env), xlsx.Text(e.KeyTags), xlsx.Text(e.GUID), xlsx.Text(e.Permalink))
	}
	table(s, headerRow("Name", "Kind", "Type", "Language", "Agent version", "Environment", "Key tags", "GUID", "Link"),
		len(a.Entities), 30, 14, 30, 12, 14, 14, 50, 40, 50)
}

func (a *Assessment) dashboardsSheet(s *xlsx.Sheet) {
	for _, d := range a.Dashboards {
		s.AddRow(xlsx.Text(d.Name), statusCell(d.Status), xlsx.Int(d.Pages), xlsx.Int(d.Widgets), xlsx.Int(d.Variables),
			xlsx.Int(d.Auto), xlsx.Int(d.Review), xlsx.Int(d.Manual), xlsx.Text(d.Link), xlsx.Text(d.GUID))
	}
	table(s, headerRow("Dashboard", "Status", "Pages", "Widgets", "Variables", "Widgets auto", "Widgets review", "Widgets manual", "Link", "GUID"),
		len(a.Dashboards), 44, 12, 8, 9, 10, 13, 14, 14, 50, 44)
}

func (a *Assessment) widgetsSheet(s *xlsx.Sheet) {
	for _, w := range a.Widgets {
		s.AddRow(xlsx.Text(w.Dashboard), xlsx.Text(w.Page), xlsx.Text(w.Title), xlsx.Text(w.Viz), wrap(w.NRQL),
			xlsx.Text(strings.Join(w.EventTypes, ", ")), statusCell(w.Status), wrap(JoinReasons(w.Reasons)),
			wrap(BlockerLabels(w.Blockers)), xlsx.Text(""))
	}
	table(s, headerRow("Dashboard", "Page", "Widget", "Visualization", "NRQL", "Event types", "Status", "Reasons", "Blocker", NotesHeader),
		len(a.Widgets), 34, 20, 34, 20, 60, 22, 12, 70, 40, 30)
}

func (a *Assessment) conditionsSheet(s *xlsx.Sheet) {
	for _, c := range a.Conditions {
		s.AddRow(xlsx.Text(c.Policy), xlsx.Text(c.Name), xlsx.Text(c.Type), xlsx.Text(yesNo(c.Enabled)), wrap(c.NRQL),
			xlsx.Text(strings.Join(c.EventTypes, ", ")), wrap(strings.Join(c.Thresholds, "\n")),
			wrap(strings.Join(c.Workflows, ", ")), statusCell(c.Status), wrap(JoinReasons(c.Reasons)),
			wrap(BlockerLabels(c.Blockers)), xlsx.Text(""))
	}
	table(s, headerRow("Policy", "Condition", "Type", "Enabled", "NRQL", "Event types", "Thresholds", "Workflows", "Status", "Reasons", "Blocker", NotesHeader),
		len(a.Conditions), 30, 34, 12, 9, 60, 22, 44, 30, 12, 70, 40, 30)
}

func (a *Assessment) policiesSheet(s *xlsx.Sheet) {
	s.Widths = []float64{34, 20, 36, 40, 50, 12, 12}
	s.FreezeRows = 1
	s.AddRow(headerRow("Policy", "Incident preference", "Conditions", "Auto / review / manual", "Workflows")...)
	for _, p := range a.Policies {
		s.AddRow(xlsx.Text(p.Name), xlsx.Text(p.IncidentPreference), xlsx.Int(p.Conditions),
			xlsx.Text(fmt.Sprintf("%d / %d / %d", p.Auto, p.Review, p.Manual)), wrap(strings.Join(p.Workflows, ", ")))
	}
	s.AutoFilter = &xlsx.Range{Row1: 1, Col1: 1, Row2: 1 + len(a.Policies), Col2: 5}
	s.AddRow()
	s.AddRow(xlsx.Styled("Workflows", xlsx.StyleBold))
	s.AddRow(headerRow("Workflow", "Enabled", "Policies", "Destinations", "Filters")...)
	for _, w := range a.Workflows {
		s.AddRow(xlsx.Text(w.Name), xlsx.Text(yesNo(w.Enabled)), wrap(strings.Join(w.Policies, ", ")),
			wrap(strings.Join(w.Destinations, ", ")), wrap(strings.Join(w.Filters, "; ")))
	}
}

func (a *Assessment) destinationsSheet(s *xlsx.Sheet) {
	for _, d := range a.Destinations {
		s.AddRow(xlsx.Text(d.Name), xlsx.Text(d.Kind), xlsx.Text(d.Address), wrap(strings.Join(d.Workflows, ", ")))
	}
	table(s, headerRow("Name", "Kind", "Address (masked)", "Workflows"), len(a.Destinations), 34, 14, 50, 50)
}

func (a *Assessment) blockersSheet(s *xlsx.Sheet) {
	for i, b := range a.Blockers {
		s.AddRow(xlsx.Int(i+1), wrap(b.Label), xlsx.Text(b.Kind), xlsx.Int(b.Total()), xlsx.Int(b.Widgets), xlsx.Int(b.Conditions),
			wrap(strings.Join(b.Examples, "\n")), wrap(b.Remedy))
	}
	table(s, headerRow("Rank", "Cause", "Kind", "Blocks", "Widgets", "Conditions", "Examples", "What to do"),
		len(a.Blockers), 7, 60, 16, 9, 9, 11, 60, 60)
}
