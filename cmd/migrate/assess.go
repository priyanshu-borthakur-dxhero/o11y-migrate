package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"o11y-migrate/internal/assess"
	"o11y-migrate/internal/fsutil"
)

const (
	assessXLSXFile = "assessment.xlsx"
	assessHTMLFile = "assessment.html"
)

func init() {
	register("assess", "stage 1: write an Excel and HTML assessment (scope, readiness, effort) from a snapshot", cmdAssess)
}

// cmdAssess is offline: it reads a snapshot, runs the same translation as
// plan, and writes the assessment. It exits 0 even when items are manual,
// because it is informational.
func cmdAssess(args []string, env *Env) int {
	fs := newFlagSet("assess", env)
	snap := fs.String("snapshot", "", "snapshot directory written by discover (required)")
	mapPath := fs.String("mapping", "", "mapping catalog override (YAML), merged onto the built-in catalog; also sets the effort weights")
	out := fs.String("out", "", "directory for "+assessXLSXFile+" and "+assessHTMLFile+" (default: the snapshot directory)")
	if code, done := parse(fs, args); done {
		return code
	}
	if *snap == "" {
		fmt.Fprintln(env.Stderr, "migrate assess: --snapshot is required")
		return exitUsage
	}
	t, code := loadTranslated("assess", *snap, *mapPath, env)
	if code != exitOK {
		return code
	}
	catalog := "default"
	if *mapPath != "" {
		catalog = *mapPath
	}
	a := assess.Build(assess.Input{
		Inventory:     t.Inventory,
		Results:       t.Results,
		Dashboards:    t.Dashboards,
		Catalog:       t.Catalog,
		CatalogSource: catalog,
		ToolVersion:   version,
		GeneratedAt:   env.now(),
	})

	dir := *out
	if dir == "" {
		dir = *snap
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(env.Stderr, "migrate assess: %v\n", err)
		return exitRuntime
	}
	xlsxPath := filepath.Join(dir, assessXLSXFile)
	htmlPath := filepath.Join(dir, assessHTMLFile)

	data, err := a.XLSX()
	if err == nil {
		err = fsutil.WriteFileAtomic(xlsxPath, data, 0o644)
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate assess: %v\n", err)
		return exitRuntime
	}
	var buf bytes.Buffer
	err = a.HTML(&buf)
	if err == nil {
		err = fsutil.WriteFileAtomic(htmlPath, buf.Bytes(), 0o644)
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate assess: %v\n", err)
		return exitRuntime
	}

	printAssessSummary(env, a)
	fmt.Fprintf(env.Stdout, "excel:    %s\n", xlsxPath)
	fmt.Fprintf(env.Stdout, "html:     %s\n", htmlPath)
	return exitOK
}

func printAssessSummary(env *Env, a *assess.Assessment) {
	for _, r := range a.Readiness {
		fmt.Fprintf(env.Stdout, "%-18s %d: auto %d · review %d · manual %d\n", r.Category, r.Total, r.Auto, r.Review, r.Manual)
	}
	fmt.Fprintf(env.Stdout, "effort:            %.1f hours (review time; weights auto %g · auto_warn %g · auto_ddsql %g · manual %g minutes)\n",
		a.Effort.Hours(), a.Effort.Weights.Auto, a.Effort.Weights.AutoWarn, a.Effort.Weights.AutoDDSQL, a.Effort.Weights.Manual)
	if n := len(a.Blockers); n > 0 {
		fmt.Fprintf(env.Stdout, "blockers:          %d cause(s); top: %s (%d item(s))\n", n, a.Blockers[0].Label, a.Blockers[0].Total())
	}
}
