// Package assess builds the stage-1 "assessment" of a New Relic account: what
// exists (entities, dashboards, widgets, alert conditions, workflows,
// destinations), how much of it the tool converts automatically, what blocks
// the rest, and a transparent effort estimate. One Assessment feeds both the
// Excel and the HTML renderer.
//
// The translation results come from the same code as `migrate plan`
// (translateSnapshot in cmd/migrate), so an assessment and a plan can never
// disagree about a status.
package assess

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
	"o11y-migrate/internal/report"
	tdd "o11y-migrate/internal/translate/datadog"
)

// Bucket is the three-way readiness class shown to a consultant.
type Bucket string

const (
	BucketAuto   Bucket = "auto"   // converts without review (status auto)
	BucketReview Bucket = "review" // converts, a human checks it (auto_warn, auto_ddsql)
	BucketManual Bucket = "manual" // a human does the work (manual)
)

// BucketOf classifies a translation status. auto_warn is an approximation to
// review; auto_ddsql is a DDSQL draft a human adds to Datadog by hand, so it
// is review work too.
func BucketOf(s tdd.Status) Bucket {
	switch s {
	case tdd.StatusAuto:
		return BucketAuto
	case tdd.StatusManual:
		return BucketManual
	}
	return BucketReview
}

// Input is everything Build needs.
type Input struct {
	Inventory  *model.Inventory
	Results    []tdd.Result          // alert conditions, from TranslateAll
	Dashboards []tdd.DashboardResult // from TranslateDashboards
	// Catalog supplies the effort weights (defaults.assessment.minutes); nil
	// means the built-in catalog.
	Catalog       *mapping.Catalog
	CatalogSource string // "default" or the --mapping path
	ToolVersion   string
	GeneratedAt   time.Time
}

// Assessment is the whole model.
type Assessment struct {
	Account      Account
	Counts       report.Counts
	Entities     []Entity
	Dashboards   []Dashboard
	Widgets      []Widget
	Conditions   []Condition
	Policies     []Policy
	Workflows    []Workflow
	Destinations []Destination
	Readiness    []Readiness
	Blockers     []Blocker
	Effort       Effort
	NotAssessed  []NotAssessed
}

// Account identifies the source account and the run.
type Account struct {
	Source        string
	ID            int64
	Region        string
	CapturedAt    time.Time
	ToolVersion   string
	CatalogSource string
	GeneratedAt   time.Time
}

// Entity is an APM service, host, browser app, workload or other monitored
// thing. Dashboards are listed separately.
type Entity struct {
	Name, Kind, Type, GUID, Permalink string
	Language, AgentVersion, Env       string
	KeyTags                           string
}

// Dashboard is one New Relic dashboard with its widget readiness.
type Dashboard struct {
	Name, GUID, Link          string
	Pages, Widgets, Variables int
	Auto, Review, Manual      int // widgets by readiness
	Status                    tdd.Status
}

// Widget is one dashboard widget and its translation.
type Widget struct {
	Dashboard, DashboardLink, Page, Title, Viz string
	NRQL                                       string
	EventTypes                                 []string
	Status                                     tdd.Status
	Reasons                                    []string
	Blockers                                   []tdd.Blocker
}

// Condition is one NRQL alert condition and its translation.
type Condition struct {
	PolicyID, Policy, ID, Name, Type, NRQL string
	EventTypes                             []string
	Thresholds                             []string
	Enabled                                bool
	Workflows                              []string
	Status                                 tdd.Status
	Reasons                                []string
	Blockers                               []tdd.Blocker
}

// Policy is an alert policy with the readiness of its conditions.
type Policy struct {
	ID, Name, IncidentPreference string
	Conditions                   int
	Auto, Review, Manual         int
	Workflows                    []string
}

// Workflow routes issues of policies to destinations.
type Workflow struct {
	Name         string
	Enabled      bool
	Policies     []string
	Destinations []string
	Filters      []string
}

// Destination is a notification channel; the address is masked.
type Destination struct {
	Name, Kind, Address string
	Workflows           []string
}

// Readiness counts the items of one category by bucket.
type Readiness struct {
	Category             string
	Total                int
	Auto, Review, Manual int
}

// Pct returns the share of n in the total, 0 to 100.
func (r Readiness) Pct(n int) float64 {
	if r.Total == 0 {
		return 0
	}
	return float64(n) * 100 / float64(r.Total)
}

// Blocker is one cause that keeps items manual, with how many it blocks.
type Blocker struct {
	Kind       string // a tdd.Blocker* kind, or "text" when grouped by reason text
	Name       string
	Label      string // what is wrong, in words
	Remedy     string // what a consultant does about it
	Widgets    int
	Conditions int
	Examples   []string // up to 3 items, "Dashboard / widget" or "Policy / condition"
}

// Total is the number of widgets and conditions the cause blocks.
func (b Blocker) Total() int { return b.Widgets + b.Conditions }

// Weights are the review-time minutes per status (defaults.assessment.minutes).
type Weights = mapping.AssessmentMinutes

// EffortLine is the estimate for one category: item counts per status and the
// resulting review minutes.
type EffortLine struct {
	Category                  string
	Items                     int
	Auto, AutoWarn, AutoDDSQL int
	Manual                    int
	Minutes                   float64
}

// Hours is the estimate in hours.
func (l EffortLine) Hours() float64 { return l.Minutes / 60 }

// Effort is the whole estimate: the weights, a line per category and the total.
type Effort struct {
	Weights Weights
	Lines   []EffortLine
	Minutes float64
}

// Hours is the total estimate in hours.
func (e Effort) Hours() float64 { return e.Minutes / 60 }

// NotAssessed is something `discover` does not read, so the consultant knows
// the gap.
type NotAssessed struct {
	Item, Note string
}

// NotAssessedItems is the fixed list of what the assessment does not cover.
func NotAssessedItems() []NotAssessed {
	return []NotAssessed{
		{"SLOs / service levels", "Not read by discover; ask the customer or check Service levels in New Relic."},
		{"Synthetic monitors", "Not read; list them in New Relic (Synthetic monitoring)."},
		{"Data ingest volume and custom event types in use", "Not measured; check Data management in New Relic. Custom event types in queries show up as blockers only when a dashboard or condition uses them."},
		{"Mobile apps", "Not read; mobile entities are not inventoried."},
		{"Cloud integrations", "Not read (AWS, Azure, GCP integrations and their metric streams)."},
		{"Kubernetes clusters as entities", "Not read as entities; only the dashboards and conditions that query Kubernetes data are assessed."},
		{"Log parsing and drop rules", "Not read; parsing rules and drop filters must be recreated as Datadog pipelines and exclusion filters."},
		{"Users and teams", "Not read; access, roles and ownership are not part of this assessment."},
	}
}

// Build assembles the assessment.
func Build(in Input) *Assessment {
	inv := in.Inventory
	if inv == nil {
		inv = &model.Inventory{}
	}
	cat := in.Catalog
	if cat == nil {
		cat = mapping.MustDefault()
	}
	src := in.CatalogSource
	if src == "" {
		src = "default"
	}
	a := &Assessment{
		Account: Account{
			Source: inv.Source, ID: inv.AccountID, Region: inv.Region, CapturedAt: inv.CapturedAt,
			ToolVersion: in.ToolVersion, CatalogSource: src, GeneratedAt: in.GeneratedAt,
		},
		Counts:      report.Count(inv),
		NotAssessed: NotAssessedItems(),
	}

	policyName := map[string]string{}
	for _, p := range inv.Policies {
		policyName[p.ID] = p.Name
	}
	destName := map[string]string{}
	for _, d := range inv.Destinations {
		destName[d.ID] = d.Name
	}
	wfByPolicy := map[string][]string{}
	wfByDest := map[string][]string{}
	for _, wf := range inv.Workflows {
		label := wf.Name
		if !wf.Enabled {
			label += " (disabled)"
		}
		for _, pid := range wf.PolicyIDs {
			wfByPolicy[pid] = append(wfByPolicy[pid], label)
		}
		for _, tid := range wf.TargetIDs {
			wfByDest[tid] = append(wfByDest[tid], label)
		}
	}

	a.buildEntities(inv)
	a.buildDashboards(in.Dashboards)
	a.buildConditions(in.Results, wfByPolicy)
	a.buildPolicies(inv, wfByPolicy)
	a.buildWorkflows(inv, policyName, destName)
	a.buildDestinations(inv, wfByDest)
	a.buildReadiness()
	a.buildBlockers()
	a.buildEffort(cat.Defaults.Assessment.Minutes)
	return a
}

// ---- entities ----------------------------------------------------------------

var keyTagNames = []string{"version", "operatingSystem", "linuxDistribution", "clusterName", "hostname", "coreCount", "instrumentation.provider"}

func tagValue(tags map[string][]string, names ...string) string {
	for _, n := range names {
		for k, v := range tags {
			if strings.EqualFold(k, n) && len(v) > 0 {
				return strings.Join(v, "|")
			}
		}
	}
	return ""
}

func (a *Assessment) buildEntities(inv *model.Inventory) {
	for _, e := range inv.Entities {
		if report.IsDashboardEntity(e) {
			continue
		}
		var key []string
		for _, n := range keyTagNames {
			if v := tagValue(e.Tags, n); v != "" {
				key = append(key, n+"="+v)
			}
		}
		a.Entities = append(a.Entities, Entity{
			Name: e.Name, Kind: report.EntityKind(e), Type: e.Type, GUID: e.GUID, Permalink: e.Permalink,
			Language:     tagValue(e.Tags, "language"),
			AgentVersion: tagValue(e.Tags, "agentVersion"),
			Env:          tagValue(e.Tags, "env", "environment"),
			KeyTags:      strings.Join(key, ", "),
		})
	}
	sort.SliceStable(a.Entities, func(i, j int) bool {
		x, y := a.Entities[i], a.Entities[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		return x.GUID < y.GUID
	})
}

// ---- dashboards and widgets ---------------------------------------------------

func (a *Assessment) buildDashboards(ds []tdd.DashboardResult) {
	for _, d := range ds {
		row := Dashboard{
			Name: d.Name, GUID: d.GUID, Link: d.Source.Permalink,
			Pages: len(d.Pages), Variables: len(d.Variables), Status: d.Status,
		}
		for pi, p := range d.Pages {
			page := p.PageName
			if strings.TrimSpace(page) == "" {
				page = fmt.Sprintf("page %d", pi+1)
			}
			for _, w := range p.Widgets {
				row.Widgets++
				switch BucketOf(w.Status) {
				case BucketAuto:
					row.Auto++
				case BucketReview:
					row.Review++
				default:
					row.Manual++
				}
				a.Widgets = append(a.Widgets, Widget{
					Dashboard: d.Name, DashboardLink: d.Source.Permalink, Page: page, Title: w.Title, Viz: w.Visualization,
					NRQL:       strings.Join(w.NRQL, "\n\n"),
					EventTypes: EventTypes(w.NRQL...),
					Status:     w.Status, Reasons: w.Reasons, Blockers: w.Blockers,
				})
			}
		}
		a.Dashboards = append(a.Dashboards, row)
	}
	// Stable order: dashboards by name; widgets follow their dashboard.
	order := map[string]int{}
	sort.SliceStable(a.Dashboards, func(i, j int) bool { return a.Dashboards[i].Name < a.Dashboards[j].Name })
	for i, d := range a.Dashboards {
		if _, ok := order[d.Name]; !ok {
			order[d.Name] = i
		}
	}
	sort.SliceStable(a.Widgets, func(i, j int) bool { return order[a.Widgets[i].Dashboard] < order[a.Widgets[j].Dashboard] })
}

var fromRe = regexp.MustCompile(`(?i)\bFROM\s+([A-Za-z_][A-Za-z0-9_.]*(?:\s*,\s*[A-Za-z_][A-Za-z0-9_.]*)*)`)

// EventTypes returns the event types (the FROM of the NRQL) read by the
// queries, sorted and without duplicates. It uses the repository's NRQL
// parser, including subqueries and joins; text the parser rejects falls back
// to a FROM pattern match, so an unparseable query still shows what it reads.
func EventTypes(queries ...string) []string {
	set := map[string]bool{}
	var walk func(q *nrql.Query)
	walk = func(q *nrql.Query) {
		if q == nil {
			return
		}
		for _, f := range q.From {
			set[f] = true
		}
		walk(q.FromSubquery)
		for _, j := range q.Joins {
			if j != nil {
				walk(j.Subquery)
			}
		}
	}
	for _, text := range queries {
		q, err := nrql.Parse(text)
		if err == nil {
			walk(q)
			continue
		}
		for _, m := range fromRe.FindAllStringSubmatch(text, -1) {
			for _, f := range strings.Split(m[1], ",") {
				if f = strings.TrimSpace(f); f != "" {
					set[f] = true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// ---- conditions, policies, workflows, destinations ------------------------------

func (a *Assessment) buildConditions(rs []tdd.Result, wfByPolicy map[string][]string) {
	for _, r := range rs {
		wfs := append([]string(nil), wfByPolicy[r.PolicyID]...)
		sort.Strings(wfs)
		a.Conditions = append(a.Conditions, Condition{
			PolicyID: r.PolicyID, Policy: r.PolicyName, ID: r.RuleID, Name: r.RuleName,
			Type: r.Rule.Type, NRQL: r.NRQL, EventTypes: EventTypes(r.NRQL),
			Thresholds: report.Thresholds(r.Rule), Enabled: r.Rule.Enabled,
			Workflows: wfs, Status: r.Status, Reasons: r.Reasons, Blockers: r.Blockers,
		})
	}
	sort.SliceStable(a.Conditions, func(i, j int) bool {
		x, y := a.Conditions[i], a.Conditions[j]
		if x.Policy != y.Policy {
			return x.Policy < y.Policy
		}
		return x.Name < y.Name
	})
}

func (a *Assessment) buildPolicies(inv *model.Inventory, wfByPolicy map[string][]string) {
	idx := map[string]int{}
	for _, p := range inv.Policies {
		idx[p.ID] = len(a.Policies)
		a.Policies = append(a.Policies, Policy{ID: p.ID, Name: p.Name, IncidentPreference: p.IncidentPreference})
	}
	// Conditions whose policy was not discovered must not disappear.
	for _, c := range a.Conditions {
		if _, ok := idx[c.PolicyID]; !ok {
			name := c.Policy
			if name == "" {
				name = "Unknown policy " + c.PolicyID
			}
			idx[c.PolicyID] = len(a.Policies)
			a.Policies = append(a.Policies, Policy{ID: c.PolicyID, Name: name})
		}
	}
	for _, c := range a.Conditions {
		p := &a.Policies[idx[c.PolicyID]]
		p.Conditions++
		switch BucketOf(c.Status) {
		case BucketAuto:
			p.Auto++
		case BucketReview:
			p.Review++
		default:
			p.Manual++
		}
	}
	for i := range a.Policies {
		w := append([]string(nil), wfByPolicy[a.Policies[i].ID]...)
		sort.Strings(w)
		a.Policies[i].Workflows = w
	}
	sort.SliceStable(a.Policies, func(i, j int) bool { return a.Policies[i].Name < a.Policies[j].Name })
}

func (a *Assessment) buildWorkflows(inv *model.Inventory, policyName, destName map[string]string) {
	kind := map[string]string{}
	for _, d := range inv.Destinations {
		kind[d.ID] = d.Kind
	}
	for _, wf := range inv.Workflows {
		w := Workflow{Name: wf.Name, Enabled: wf.Enabled}
		for _, pid := range wf.PolicyIDs {
			if n := policyName[pid]; n != "" {
				w.Policies = append(w.Policies, n)
			} else {
				w.Policies = append(w.Policies, pid)
			}
		}
		for _, tid := range wf.TargetIDs {
			n := destName[tid]
			if n == "" {
				n = tid
			}
			if k := kind[tid]; k != "" {
				n += " (" + k + ")"
			}
			w.Destinations = append(w.Destinations, n)
		}
		for _, f := range wf.Filters {
			w.Filters = append(w.Filters, report.DescribeFilter(f))
		}
		sort.Strings(w.Policies)
		sort.Strings(w.Destinations)
		a.Workflows = append(a.Workflows, w)
	}
	sort.SliceStable(a.Workflows, func(i, j int) bool { return a.Workflows[i].Name < a.Workflows[j].Name })
}

func (a *Assessment) buildDestinations(inv *model.Inventory, wfByDest map[string][]string) {
	for _, d := range inv.Destinations {
		w := append([]string(nil), wfByDest[d.ID]...)
		sort.Strings(w)
		a.Destinations = append(a.Destinations, Destination{
			Name: d.Name, Kind: d.Kind, Address: report.MaskAddress(d.Address), Workflows: w,
		})
	}
	sort.SliceStable(a.Destinations, func(i, j int) bool {
		x, y := a.Destinations[i], a.Destinations[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		return x.Name < y.Name
	})
}

// ---- readiness, blockers, effort -------------------------------------------------

func (a *Assessment) buildReadiness() {
	dash := Readiness{Category: "Dashboards"}
	for _, d := range a.Dashboards {
		dash.Total++
		switch BucketOf(d.Status) {
		case BucketAuto:
			dash.Auto++
		case BucketReview:
			dash.Review++
		default:
			dash.Manual++
		}
	}
	wid := Readiness{Category: "Dashboard widgets"}
	for _, w := range a.Widgets {
		wid.Total++
		switch BucketOf(w.Status) {
		case BucketAuto:
			wid.Auto++
		case BucketReview:
			wid.Review++
		default:
			wid.Manual++
		}
	}
	con := Readiness{Category: "Alert conditions"}
	for _, c := range a.Conditions {
		con.Total++
		switch BucketOf(c.Status) {
		case BucketAuto:
			con.Auto++
		case BucketReview:
			con.Review++
		default:
			con.Manual++
		}
	}
	a.Readiness = []Readiness{dash, wid, con}
}

func (a *Assessment) buildEffort(w Weights) {
	line := func(cat string, statuses []tdd.Status) EffortLine {
		l := EffortLine{Category: cat}
		for _, s := range statuses {
			switch s {
			case tdd.StatusAuto:
				l.Auto++
			case tdd.StatusAutoWarn:
				l.AutoWarn++
			case tdd.StatusAutoDDSQL:
				l.AutoDDSQL++
			default:
				l.Manual++
			}
		}
		l.Items = l.Auto + l.AutoWarn + l.AutoDDSQL + l.Manual
		l.Minutes = float64(l.Auto)*w.Auto + float64(l.AutoWarn)*w.AutoWarn +
			float64(l.AutoDDSQL)*w.AutoDDSQL + float64(l.Manual)*w.Manual
		return l
	}
	var ws, cs []tdd.Status
	for _, x := range a.Widgets {
		ws = append(ws, x.Status)
	}
	for _, x := range a.Conditions {
		cs = append(cs, x.Status)
	}
	a.Effort = Effort{Weights: w, Lines: []EffortLine{line("Dashboard widgets", ws), line("Alert conditions", cs)}}
	for _, l := range a.Effort.Lines {
		a.Effort.Minutes += l.Minutes
	}
}

var blockerText = map[string]struct{ label, remedy string }{
	tdd.BlockerEventType:     {"Event type not in the mapping catalog", "Add the event type to the mapping catalog (--mapping), or rebuild the item by hand in Datadog."},
	tdd.BlockerAttribute:     {"Attribute not mapped or not supported", "Map the attribute in the mapping catalog (--mapping), or rebuild the item by hand."},
	tdd.BlockerFunction:      {"NRQL function not supported", "Rewrite the query with a supported function, or build the equivalent by hand."},
	tdd.BlockerMetric:        {"Custom Metric name not mapped", "Map the metric to a Datadog metric (or create one) and re-run the plan."},
	tdd.BlockerNRQLClause:    {"NRQL clause with no Datadog equivalent", "Rewrite the query without the clause, or build it by hand."},
	tdd.BlockerNRQLUnmodeled: {"NRQL construct the tool does not model", "Build the equivalent by hand."},
	tdd.BlockerNRQLParse:     {"NRQL does not parse", "Check the query in New Relic; fix it or rebuild by hand."},
	tdd.BlockerConditionType: {"Alert condition type not supported", "Build the monitor by hand (outlier or log/RUM anomaly monitors need a custom design)."},
	tdd.BlockerVisualization: {"Widget type has no Datadog widget", "Replace with the closest Datadog widget by hand."},
	tdd.BlockerVariable:      {"Dashboard variable could not be migrated", "Recreate the template variable by hand and fix the widgets that use it."},
	tdd.BlockerNoQuery:       {"Widget has no NRQL query", "Check the widget in New Relic; nothing to translate."},
}

func blockerLabel(b tdd.Blocker) (label, remedy string) {
	t, ok := blockerText[b.Kind]
	if !ok {
		return b.Kind + ": " + b.Name, "Review by hand."
	}
	label = t.label
	if b.Name != "" {
		label += ": " + b.Name
	}
	return label, t.remedy
}

var (
	quotedRe  = regexp.MustCompile(`"[^"]*"|'[^']*'|` + "`[^`]*`")
	templRe   = regexp.MustCompile(`\{\{[^}]*\}\}`)
	nrqlTail  = regexp.MustCompile(`\s*\((?:NRQL|query): .*\)\s*$`)
	nrqlColon = regexp.MustCompile(`\bNRQL: .*$`)
	numberRe  = regexp.MustCompile(`\d+(?:\.\d+)?`)
	spaceRe   = regexp.MustCompile(`\s+`)
	// noForm is the wrapper "no standard Datadog <widget|monitor> form (CAUSE) and
	// no DDSQL draft either (WHY)": CAUSE is what blocks the item.
	noForm = regexp.MustCompile(`^no standard Datadog (?:widget|monitor) form \((.*)\) and no DDSQL draft either \(.*\)$`)
)

// NormalizeReason strips the per-item specifics (quoted names, numbers,
// template variables, the NRQL text) from a manual reason so items blocked by
// the same cause group together. It is the fallback for causes the translator
// did not classify.
func NormalizeReason(r string) string {
	s := strings.TrimPrefix(strings.TrimSpace(r), tdd.PrefixManual)
	if m := noForm.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = nrqlTail.ReplaceAllString(s, "")
	s = nrqlColon.ReplaceAllString(s, "NRQL: …")
	s = quotedRe.ReplaceAllString(s, "…")
	s = templRe.ReplaceAllString(s, "{{…}}")
	s = numberRe.ReplaceAllString(s, "N")
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	if rs := []rune(s); len(rs) > 200 {
		s = string(rs[:200]) + "…"
	}
	return s
}

func (a *Assessment) buildBlockers() {
	type group struct {
		b    Blocker
		seen map[string]bool
	}
	groups := map[string]*group{}
	var keys []string
	add := func(kind, name, label, remedy, item string, isWidget bool) {
		k := kind + "\x00" + name
		g, ok := groups[k]
		if !ok {
			g = &group{b: Blocker{Kind: kind, Name: name, Label: label, Remedy: remedy}, seen: map[string]bool{}}
			groups[k] = g
			keys = append(keys, k)
		}
		if isWidget {
			g.b.Widgets++
		} else {
			g.b.Conditions++
		}
		if len(g.b.Examples) < 3 && !g.seen[item] {
			g.seen[item] = true
			g.b.Examples = append(g.b.Examples, item)
		}
	}
	handle := func(status tdd.Status, blockers []tdd.Blocker, reasons []string, item string, isWidget bool) {
		if status != tdd.StatusManual {
			return
		}
		if len(blockers) > 0 {
			seen := map[tdd.Blocker]bool{}
			for _, b := range blockers {
				if seen[b] {
					continue
				}
				seen[b] = true
				label, remedy := blockerLabel(b)
				add(b.Kind, b.Name, label, remedy, item, isWidget)
			}
			return
		}
		done := map[string]bool{}
		found := false
		for _, r := range reasons {
			if !strings.HasPrefix(r, tdd.PrefixManual) {
				continue
			}
			n := NormalizeReason(r)
			if n == "" || done[n] {
				continue
			}
			done[n] = true
			found = true
			add("text", n, n, "Read the reason text; rebuild by hand or extend the mapping catalog (--mapping).", item, isWidget)
		}
		if !found {
			add("text", "unclassified", "Manual, no reason recorded", "Check the item in the plan output.", item, isWidget)
		}
	}
	for _, w := range a.Widgets {
		handle(w.Status, w.Blockers, w.Reasons, w.Dashboard+" / "+displayTitle(w.Title, w.Viz), true)
	}
	for _, c := range a.Conditions {
		handle(c.Status, c.Blockers, c.Reasons, c.Policy+" / "+c.Name, false)
	}
	for _, k := range keys {
		a.Blockers = append(a.Blockers, groups[k].b)
	}
	sort.SliceStable(a.Blockers, func(i, j int) bool {
		x, y := a.Blockers[i], a.Blockers[j]
		if x.Total() != y.Total() {
			return x.Total() > y.Total()
		}
		return x.Label < y.Label
	})
}

func displayTitle(title, viz string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	if viz != "" {
		return "(untitled " + viz + ")"
	}
	return "(untitled widget)"
}

// TopBlockers returns at most n blockers (the list is already ranked).
func (a *Assessment) TopBlockers(n int) []Blocker {
	if len(a.Blockers) <= n {
		return a.Blockers
	}
	return a.Blockers[:n]
}

// JoinReasons joins reasons into one cell or line.
func JoinReasons(rs []string) string { return strings.Join(rs, " | ") }

// BlockerLabels renders the structured causes of an item.
func BlockerLabels(bs []tdd.Blocker) string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		l, _ := blockerLabel(b)
		out = append(out, l)
	}
	return strings.Join(out, "; ")
}
