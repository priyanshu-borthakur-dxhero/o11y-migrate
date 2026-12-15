package main

import (
	"flag"
	"strings"

	tdd "o11y-migrate/internal/translate/datadog"
)

// dashboardSelector is the repeatable --dashboard flag shared by generate,
// apply and validate. Each value is a New Relic dashboard GUID, a dashboard
// name or a Datadog page title (case-insensitive); a comma-separated list
// also works.
type dashboardSelector []string

func (s *dashboardSelector) String() string { return strings.Join(*s, ",") }

func (s *dashboardSelector) Set(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*s = append(*s, p)
		}
	}
	return nil
}

// addDashboardFlag registers --dashboard on fs.
func addDashboardFlag(fs *flag.FlagSet) *dashboardSelector {
	var s dashboardSelector
	fs.Var(&s, "dashboard", "only this dashboard: New Relic GUID, dashboard name or Datadog page title (repeatable or comma-separated)")
	return &s
}

// active reports whether any selection was given.
func (s dashboardSelector) active() bool { return len(s) > 0 }

// filter keeps the selected dashboards. A dashboard matches on its GUID or
// name; when only some of its pages match by title, just those pages are
// kept. unmatched lists the selector values that matched nothing.
func (s dashboardSelector) filter(in []tdd.DashboardResult) (out []tdd.DashboardResult, unmatched []string) {
	if !s.active() {
		return in, nil
	}
	used := make(map[string]bool, len(s))
	for _, d := range in {
		whole := false
		for _, v := range s {
			if v == d.GUID || strings.EqualFold(v, d.Name) {
				used[v], whole = true, true
			}
		}
		if whole {
			out = append(out, d)
			continue
		}
		var pages []tdd.PageResult
		for _, p := range d.Pages {
			for _, v := range s {
				if strings.EqualFold(v, p.Title) || strings.EqualFold(v, p.PageName) && len(d.Pages) == 1 {
					used[v] = true
					pages = append(pages, p)
					break
				}
			}
		}
		if len(pages) > 0 {
			d.Pages = pages
			out = append(out, d)
		}
	}
	for _, v := range s {
		if !used[v] {
			unmatched = append(unmatched, v)
		}
	}
	return out, unmatched
}
