package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"o11y-migrate/internal/fsutil"
	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/snapshot"
	"o11y-migrate/internal/target/datadog"
	tdd "o11y-migrate/internal/translate/datadog"
)

const (
	planFile          = "plan.json"
	planDashboardFile = "plan-dashboards.json"
)

func init() {
	register("plan", "translate the alert conditions into Datadog monitors and show the status of each", cmdPlan)
	register("generate", "write Terraform and JSON drafts for the translated items", cmdGenerate)
}

// translated is a verified snapshot with its translation.
type translated struct {
	Inventory  *model.Inventory
	Catalog    *mapping.Catalog
	Results    []tdd.Result
	Dashboards []tdd.DashboardResult
}

// loadTranslated loads a verified snapshot and translates it. plan, generate
// and assess all go through here, so they can never disagree.
func loadTranslated(cmd, dir, mappingPath string, env *Env) (*translated, int) {
	s, err := snapshot.Read(dir)
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate %s: %v\n", cmd, err)
		return nil, exitRuntime
	}
	if err := s.Verify(); err != nil {
		fmt.Fprintf(env.Stderr, "migrate %s: %v\n", cmd, err)
		return nil, exitRuntime
	}
	var cat *mapping.Catalog
	if mappingPath == "" {
		cat, err = mapping.Default()
	} else {
		cat, err = mapping.LoadFileWithOverride(mappingPath)
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate %s: mapping: %v\n", cmd, err)
		return nil, exitUsage
	}
	return &translated{
		Inventory:  s.Inventory,
		Catalog:    cat,
		Results:    tdd.TranslateAll(s.Inventory, cat),
		Dashboards: tdd.TranslateDashboards(s.Inventory, cat),
	}, exitOK
}

// translateSnapshot loads a verified snapshot and translates it. Both plan and
// generate go through here, so they can never disagree.
func translateSnapshot(cmd, dir, mappingPath string, env *Env) ([]tdd.Result, []tdd.DashboardResult, int) {
	t, code := loadTranslated(cmd, dir, mappingPath, env)
	if code != exitOK {
		return nil, nil, code
	}
	return t.Results, t.Dashboards, exitOK
}

// printDashboardSummary prints nothing when the snapshot has no dashboards, so
// the output of an alerts-only snapshot is unchanged.
func printDashboardSummary(env *Env, ds []tdd.DashboardResult) {
	if len(ds) == 0 {
		return
	}
	fmt.Fprintln(env.Stdout, tdd.SummarizeDashboards(ds))
}

// anyManual reports whether any alert or dashboard widget could not be converted
// automatically. Both plan and generate then exit 3 (partial) instead of 0.
func anyManual(results []tdd.Result, dashboards []tdd.DashboardResult) bool {
	for _, r := range results {
		if r.Status == tdd.StatusManual {
			return true
		}
	}
	for _, d := range dashboards {
		for _, w := range d.Widgets() {
			if w.Status == tdd.StatusManual {
				return true
			}
		}
	}
	return false
}

func printSummary(env *Env, results []tdd.Result) {
	sum := tdd.Summarize(results)
	parts := make([]string, 0, len(tdd.Statuses))
	for _, st := range tdd.Statuses {
		parts = append(parts, fmt.Sprintf("%s %d", st, sum.Counts[st]))
	}
	fmt.Fprintf(env.Stdout, "%d alert conditions: %s\n", sum.Total, strings.Join(parts, " · "))
}

func cmdPlan(args []string, env *Env) int {
	fs := newFlagSet("plan", env)
	snap := fs.String("snapshot", "", "snapshot directory written by discover (required)")
	mapPath := fs.String("mapping", "", "mapping catalog override (YAML), merged onto the built-in catalog")
	if code, done := parse(fs, args); done {
		return code
	}
	if *snap == "" {
		fmt.Fprintln(env.Stderr, "migrate plan: --snapshot is required")
		return exitUsage
	}
	results, dashboards, code := translateSnapshot("plan", *snap, *mapPath, env)
	if code != exitOK {
		return code
	}
	for _, r := range results {
		fmt.Fprintf(env.Stdout, "  %-10s %s / %s\n", r.Status, r.PolicyName, r.RuleName)
		if r.Status != tdd.StatusAuto {
			for _, reason := range r.Reasons {
				fmt.Fprintf(env.Stdout, "             - %s\n", reason)
			}
		}
	}
	printSummary(env, results)
	for _, d := range dashboards {
		fmt.Fprintf(env.Stdout, "  %-10s dashboard %s (%d page(s))\n", d.Status, d.Name, len(d.Pages))
		for _, reason := range d.Reasons {
			fmt.Fprintf(env.Stdout, "             - %s\n", reason)
		}
		for _, v := range d.Variables {
			if v.Status != tdd.StatusAuto {
				fmt.Fprintf(env.Stdout, "    %-10s variable %s\n", v.Status, v.Name)
			}
		}
		for _, w := range d.Widgets() {
			if w.Status == tdd.StatusAuto {
				continue
			}
			fmt.Fprintf(env.Stdout, "    %-10s widget %q\n", w.Status, w.Title)
			for _, reason := range w.Reasons {
				fmt.Fprintf(env.Stdout, "               - %s\n", reason)
			}
		}
	}
	printDashboardSummary(env, dashboards)

	// plan.json stays the list of alert results (existing consumers read it);
	// dashboards go to their own file.
	data, err := json.MarshalIndent(results, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(filepath.Join(*snap, planFile), data, 0o644)
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate plan: %v\n", err)
		return exitRuntime
	}
	fmt.Fprintf(env.Stdout, "plan:     %s\n", filepath.Join(*snap, planFile))
	if len(dashboards) > 0 {
		data, err = json.MarshalIndent(dashboards, "", "  ")
		if err == nil {
			err = fsutil.WriteFileAtomic(filepath.Join(*snap, planDashboardFile), data, 0o644)
		}
		if err != nil {
			fmt.Fprintf(env.Stderr, "migrate plan: %v\n", err)
			return exitRuntime
		}
		fmt.Fprintf(env.Stdout, "plan:     %s\n", filepath.Join(*snap, planDashboardFile))
	}
	if anyManual(results, dashboards) {
		fmt.Fprintln(env.Stderr, "migrate plan: partial: some items need manual work (exit 3)")
		return exitPartial
	}
	return exitOK
}

func cmdGenerate(args []string, env *Env) int {
	fs := newFlagSet("generate", env)
	snap := fs.String("snapshot", "", "snapshot directory written by discover (required)")
	mapPath := fs.String("mapping", "", "mapping catalog override (YAML)")
	out := fs.String("out", "", "directory for the Terraform output (default <snapshot>/terraform)")
	sel := addDashboardFlag(fs)
	withMonitors := fs.Bool("monitors", false, "with --dashboard: also write the monitors (a selection writes dashboards only by default)")
	if code, done := parse(fs, args); done {
		return code
	}
	if *snap == "" {
		fmt.Fprintln(env.Stderr, "migrate generate: --snapshot is required")
		return exitUsage
	}
	results, dashboards, code := translateSnapshot("generate", *snap, *mapPath, env)
	if code != exitOK {
		return code
	}
	if sel.active() {
		all := dashboards
		var unmatched []string
		dashboards, unmatched = sel.filter(all)
		if len(unmatched) > 0 {
			fmt.Fprintf(env.Stderr, "migrate generate: --dashboard matches no dashboard: %s\n", strings.Join(unmatched, ", "))
			if len(all) > 0 {
				fmt.Fprintln(env.Stderr, "available dashboards (GUID, name):")
				for _, d := range all {
					fmt.Fprintf(env.Stderr, "  %s  %s\n", d.GUID, d.Name)
				}
			} else {
				fmt.Fprintln(env.Stderr, "the snapshot has no dashboards")
			}
			return exitUsage
		}
		if !*withMonitors {
			results = nil
		}
	}
	dir := *out
	if dir == "" {
		dir = filepath.Join(*snap, "terraform")
	}
	o, err := datadog.WriteAll(dir, results, dashboards, datadog.Options{})
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate generate: %v\n", err)
		return exitRuntime
	}
	if !sel.active() || *withMonitors {
		printSummary(env, results)
	}
	printDashboardSummary(env, dashboards)
	if sel.active() && !*withMonitors {
		fmt.Fprintln(env.Stdout, "terraform: monitors skipped because --dashboard was given (add --monitors to include them)")
	} else {
		fmt.Fprintf(env.Stdout, "terraform: %d monitors, %d drafts to review by hand\n", o.Resources, o.Drafts)
	}
	if len(dashboards) > 0 {
		fmt.Fprintf(env.Stdout, "terraform: %d dashboards (dashboards.tf), %d widget review files under drafts/dashboard--*.json\n", o.Dashboards, o.DashboardDrafts)
	}
	fmt.Fprintf(env.Stdout, "output:    %s\n", dir)
	fmt.Fprintf(env.Stdout, "next: set DD_API_KEY and DD_APP_KEY in your environment, then run: migrate apply --dir %s   (plan only; add --yes to create)\n", dir)
	if anyManual(results, dashboards) {
		fmt.Fprintln(env.Stderr, "migrate generate: partial: some items need manual work (exit 3)")
		return exitPartial
	}
	return exitOK
}
