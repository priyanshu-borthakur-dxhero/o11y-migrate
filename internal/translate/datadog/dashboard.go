package datadog

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

// TranslateDashboards translates every dashboard of the inventory.
func TranslateDashboards(inv *model.Inventory, cat *mapping.Catalog) []DashboardResult {
	if inv == nil {
		return nil
	}
	out := make([]DashboardResult, 0, len(inv.Dashboards))
	for _, d := range inv.Dashboards {
		out = append(out, TranslateDashboard(d, cat))
	}
	return out
}

type dashTranslator struct {
	d      model.Dashboard
	cat    *mapping.Catalog
	vars   map[string]*VariableResult
	prefix map[string]string // NR variable name -> Datadog prefix
	ddName map[string]string // NR variable name -> Datadog name
	team   string
}

// TranslateDashboard translates one New Relic dashboard. Each page becomes one
// Datadog dashboard (see the package comment on dashboard_types.go).
func TranslateDashboard(d model.Dashboard, cat *mapping.Catalog) DashboardResult {
	res := DashboardResult{GUID: d.GUID, Name: d.Name, Description: d.Description, Status: StatusAuto, Reasons: []string{}, Source: d}
	t := &dashTranslator{d: d, cat: cat, prefix: map[string]string{}, ddName: map[string]string{}, team: "migration-test"}
	if cat != nil {
		t.team = cat.Defaults.Team
		vars, by := translateVariables(d, cat)
		res.Variables = vars
		t.vars = by
		for _, v := range vars {
			if v.Variable != nil {
				t.prefix[v.Source.Name] = v.Variable.Prefix
				t.ddName[v.Source.Name] = v.Variable.Name
			}
		}
	} else {
		res.Reasons = append(res.Reasons, PrefixManual+"no mapping catalog supplied")
	}

	if len(d.Pages) == 0 {
		res.Reasons = append(res.Reasons, PrefixManual+"the dashboard has no pages; nothing was translated")
		res.Status = StatusManual
		return res
	}
	if len(d.Pages) > 1 {
		res.Reasons = append(res.Reasons, PrefixNote+fmt.Sprintf("the New Relic dashboard has %d pages; each page becomes its own Datadog dashboard titled %q "+
			"(group widgets cannot keep the New Relic grid positions and collapse widgets out of sight)", len(d.Pages), d.Name+" - <page>"))
	}
	statuses := []Status{}
	for _, v := range res.Variables {
		statuses = append(statuses, v.Status)
	}
	for pi, p := range d.Pages {
		pr := t.page(pi, p)
		res.Pages = append(res.Pages, pr)
		statuses = append(statuses, pr.Status)
	}
	res.Status = Rollup(statuses...)
	return res
}

func shortHash(parts ...string) string {
	h := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])[:8]
}

func (t *dashTranslator) page(pi int, p model.Page) PageResult {
	pr := PageResult{PageGUID: p.GUID, PageName: p.Name, PageIndex: pi, Reasons: []string{}}
	multi := len(t.d.Pages) > 1
	pr.Title = t.d.Name
	if multi {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = fmt.Sprintf("page %d", pi+1)
		}
		pr.Title = t.d.Name + " - " + name
		pr.Reasons = append(pr.Reasons, PrefixNote+fmt.Sprintf("page %d of %d of the New Relic dashboard", pi+1, len(t.d.Pages)))
	}
	if strings.TrimSpace(pr.Title) == "" {
		pr.Title = "New Relic dashboard " + t.d.GUID
	}
	key := strings.ReplaceAll(Slug(t.d.Name), "-", "_")
	if multi {
		key += "_" + strings.ReplaceAll(Slug(p.Name), "-", "_")
	}
	key = strings.Trim(key, "_")
	if len(key) > 50 {
		key = strings.TrimRight(key[:50], "_")
	}
	if key == "" {
		key = "dashboard"
	}
	if c := key[0]; c >= '0' && c <= '9' {
		key = "d_" + key
	}
	pr.Key = key + "_" + shortHash(t.d.GUID, p.GUID, fmt.Sprint(pi))
	pr.Tags = dashboardTags(t.team)

	used := map[string]bool{}
	usedIDs := map[int64]bool{}
	statuses := []Status{}
	for wi, w := range p.Widgets {
		wr := t.widget(pi, wi, w)
		wr.DDID = stableWidgetID(t.d.GUID, p.GUID, pi, wi, w.ID, usedIDs)
		usedIDs[wr.DDID] = true
		pr.Widgets = append(pr.Widgets, wr)
		statuses = append(statuses, wr.Status)
		for _, q := range w.Queries {
			for _, v := range variableRefs(q.NRQL) {
				used[v] = true
			}
		}
	}
	for _, v := range t.d.Variables {
		if used[v.Name] {
			if vr, ok := t.vars[v.Name]; ok {
				pr.Variables = append(pr.Variables, *vr)
				statuses = append(statuses, vr.Status)
			}
		}
	}
	pr.Status = Rollup(statuses...)
	pr.Description = t.description(p, pr)
	return pr
}

func (t *dashTranslator) description(p model.Page, pr PageResult) string {
	var sb strings.Builder
	if s := strings.TrimSpace(t.d.Description); s != "" {
		sb.WriteString(s + "\n\n")
	}
	if s := strings.TrimSpace(p.Description); s != "" {
		sb.WriteString(s + "\n\n")
	}
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "Migrated from New Relic by o11y-migrate. Source dashboard %q (guid %s)", t.d.Name, t.d.GUID)
	if len(t.d.Pages) > 1 {
		fmt.Fprintf(&sb, ", page %q (guid %s)", p.Name, p.GUID)
	}
	sb.WriteString(". Tags: migrated-by:o11y-migrate, source:newrelic (Datadog dashboards only accept team: tags, so these are recorded here).")
	return sb.String()
}

// stableWidgetID derives a positive 31-bit id from the New Relic ids, so a
// re-run produces identical JSON. Collisions inside one page are resolved by
// probing, which is deterministic because widgets are visited in page order.
func stableWidgetID(dash, page string, pi, wi int, widget string, used map[int64]bool) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(fmt.Sprintf("%s|%s|%d|%d|%s", dash, page, pi, wi, widget)))
	id := int64(h.Sum32() & 0x7fffffff)
	if id == 0 {
		id = 1
	}
	for used[id] {
		id = (id + 1) & 0x7fffffff
		if id == 0 {
			id = 1
		}
	}
	return id
}

// layoutOf maps a New Relic grid cell (1-based column and row, 12 columns) to
// the Datadog grid (0-based x and y, 12 columns).
func layoutOf(l model.Layout) (Layout, []string) {
	var notes []string
	out := Layout{X: l.Column - 1, Y: l.Row - 1, Width: l.Width, Height: l.Height}
	if out.X < 0 {
		out.X = 0
	}
	if out.Y < 0 {
		out.Y = 0
	}
	if out.Width <= 0 {
		out.Width = 4
		notes = append(notes, PrefixNote+"widget has no width in the source; used 4 columns")
	}
	if out.Height <= 0 {
		out.Height = 3
		notes = append(notes, PrefixNote+"widget has no height in the source; used 3 rows")
	}
	if out.Width > 12 {
		out.Width = 12
		notes = append(notes, PrefixNote+"widget width clamped to the 12-column grid")
	}
	if out.X+out.Width > 12 {
		out.X = 12 - out.Width
		notes = append(notes, PrefixNote+"widget moved left to fit the 12-column grid")
	}
	return out, notes
}
