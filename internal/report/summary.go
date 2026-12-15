package report

import (
	"fmt"
	"strings"

	"o11y-migrate/internal/model"
)

// Counts are the headline numbers of an inventory.
type Counts struct {
	Services, Hosts, BrowserApps, Workloads, OtherEntities int
	Dashboards, Pages, Widgets, Variables                  int
	Conditions, Policies, Workflows, Destinations          int
}

// Count tallies an inventory. A nil inventory counts as empty. Dashboards
// found through entity search are counted from Inventory.Dashboards, not from
// the entity list.
func Count(inv *model.Inventory) Counts {
	var c Counts
	if inv == nil {
		return c
	}
	for _, e := range inv.Entities {
		switch entityKind(e) {
		case kindService:
			c.Services++
		case kindHost:
			c.Hosts++
		case kindBrowser:
			c.BrowserApps++
		case kindWorkload:
			c.Workloads++
		case kindDashboard:
		default:
			c.OtherEntities++
		}
	}
	c.Dashboards = len(inv.Dashboards)
	for _, d := range inv.Dashboards {
		c.Pages += len(d.Pages)
		c.Variables += len(d.Variables)
		for _, p := range d.Pages {
			c.Widgets += len(p.Widgets)
		}
	}
	c.Conditions = len(inv.Rules)
	c.Policies = len(inv.Policies)
	c.Workflows = len(inv.Workflows)
	c.Destinations = len(inv.Destinations)
	return c
}

type kind int

const (
	kindOther kind = iota
	kindService
	kindHost
	kindBrowser
	kindWorkload
	kindDashboard
)

func entityKind(e model.Entity) kind {
	switch e.Type {
	case "APM_APPLICATION_ENTITY":
		return kindService
	case "HOST_ENTITY", "INFRASTRUCTURE_HOST_ENTITY":
		return kindHost
	case "BROWSER_APPLICATION_ENTITY":
		return kindBrowser
	case "WORKLOAD_ENTITY":
		return kindWorkload
	case "DASHBOARD_ENTITY":
		return kindDashboard
	case "":
		switch e.Domain {
		case "APM":
			return kindService
		case "INFRA":
			return kindHost
		case "BROWSER":
			return kindBrowser
		}
	}
	return kindOther
}

// plural formats "1 host" / "5 services".
func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

// Summary returns the one-line inventory summary used by the CLI, for example
// "5 services · 1 host · 1 browser app · 6 dashboards / 43 widgets ·
// 12 conditions in 4 policies · 3 destinations". Parts with a zero count are
// left out.
func Summary(inv *model.Inventory) string {
	c := Count(inv)
	var parts []string
	add := func(n int, s, p string) {
		if n > 0 {
			parts = append(parts, plural(n, s, p))
		}
	}
	add(c.Services, "service", "services")
	add(c.Hosts, "host", "hosts")
	add(c.BrowserApps, "browser app", "browser apps")
	add(c.Workloads, "workload", "workloads")
	add(c.OtherEntities, "other entity", "other entities")
	if c.Dashboards > 0 {
		parts = append(parts, plural(c.Dashboards, "dashboard", "dashboards")+" / "+plural(c.Widgets, "widget", "widgets"))
	}
	if c.Conditions > 0 || c.Policies > 0 {
		parts = append(parts, plural(c.Conditions, "condition", "conditions")+" in "+plural(c.Policies, "policy", "policies"))
	}
	add(c.Destinations, "destination", "destinations")
	if len(parts) == 0 {
		return "nothing discovered"
	}
	return strings.Join(parts, " · ")
}
