package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"o11y-migrate/internal/datadog"
	"o11y-migrate/internal/fsutil"
	"o11y-migrate/internal/secrets"
	"o11y-migrate/internal/snapshot"
	"o11y-migrate/internal/source/newrelic"
	"o11y-migrate/internal/validate"
)

const (
	validateJSONFile = "validate.json"
	validateHTMLFile = "validate.html"
)

func init() {
	register("validate", "run each converted query on New Relic and Datadog over the same window and compare", cmdValidate)
}

// nrRunner adapts the NerdGraph client to validate.NRRunner for one account.
type nrRunner struct {
	c    *newrelic.Client
	acct int64
}

func (r nrRunner) NRQL(ctx context.Context, q string) ([]map[string]any, error) {
	return r.c.NRQL(ctx, r.acct, q)
}

func cmdValidate(args []string, env *Env) int {
	fs := newFlagSet("validate", env)
	snap := fs.String("snapshot", "", "snapshot directory written by discover (required)")
	mapPath := fs.String("mapping", "", "mapping catalog override (YAML)")
	sel := addDashboardFlag(fs)
	window := fs.Duration("window", 30*time.Minute, "rolling window: both platforms are asked over the last <window> (ignored with --from/--to)")
	fromFlag := fs.String("from", "", "start of a fixed window: RFC3339 or epoch milliseconds (needs --to)")
	toFlag := fs.String("to", "", "end of a fixed window: RFC3339 or epoch milliseconds (needs --from)")
	alerts := fs.Bool("alerts", true, "also validate alert conditions (default false when --dashboard is given)")
	def := validate.DefaultTolerances()
	tolCount := fs.Float64("tol-count", def.Count, "relative tolerance for counts (0.05 = 5%)")
	tolRate := fs.Float64("tol-rate", def.Rate, "relative tolerance for rates")
	tolAvg := fs.Float64("tol-avg", def.Average, "relative tolerance for averages (and apdex, min, max, ...)")
	tolPct := fs.Float64("tol-percentile", def.Percentile, "relative tolerance for percentiles")
	tolPoints := fs.Float64("tol-points", def.Points, "absolute tolerance for percentages, in percentage points")
	oldTol := fs.Float64("tolerance", 0, "deprecated: relative tolerance for averages, rates and percentiles (use --tol-avg, --tol-rate, --tol-percentile)")
	oldCount := fs.Float64("tolerance-count", 0, "deprecated: relative tolerance for counts (use --tol-count)")
	site := fs.String("datadog-site", "", "Datadog site, for example datadoghq.com (default: $DD_SITE or datadoghq.com)")
	budget := fs.Int("budget", 500, "most Datadog API requests this run may send")
	ddURL := fs.String("datadog-url", "", "override the Datadog API base URL (testing only)")
	nrURL := fs.String("newrelic-url", "", "override the NerdGraph URL (testing only)")
	if code, done := parse(fs, args); done {
		return code
	}
	if *snap == "" {
		fmt.Fprintln(env.Stderr, "migrate validate: --snapshot is required")
		return exitUsage
	}
	if *window < time.Minute {
		fmt.Fprintln(env.Stderr, "migrate validate: --window must be at least 1m")
		return exitUsage
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	now := time.Now
	if env.Now != nil {
		now = env.Now
	}
	var winFrom, winTo time.Time
	switch {
	case *fromFlag != "" && *toFlag != "":
		var err error
		if winFrom, err = parseWhen(*fromFlag); err != nil {
			fmt.Fprintf(env.Stderr, "migrate validate: --from: %v\n", err)
			return exitUsage
		}
		if winTo, err = parseWhen(*toFlag); err != nil {
			fmt.Fprintf(env.Stderr, "migrate validate: --to: %v\n", err)
			return exitUsage
		}
		if !winTo.After(winFrom) {
			fmt.Fprintln(env.Stderr, "migrate validate: --to must be after --from")
			return exitUsage
		}
	case *fromFlag != "" || *toFlag != "":
		fmt.Fprintln(env.Stderr, "migrate validate: --from and --to go together (give both or neither)")
		return exitUsage
	default:
		winTo = now().UTC().Truncate(time.Second)
		winFrom = winTo.Add(-*window)
	}

	tol := validate.Tolerances{Count: *tolCount, Rate: *tolRate, Average: *tolAvg, Percentile: *tolPct, Points: *tolPoints}
	if *oldTol > 0 { // deprecated alias: the new flags win when given
		if !given["tol-rate"] {
			tol.Rate = *oldTol
		}
		if !given["tol-avg"] {
			tol.Average = *oldTol
		}
		if !given["tol-percentile"] {
			tol.Percentile = *oldTol
		}
	}
	if *oldCount > 0 && !given["tol-count"] {
		tol.Count = *oldCount
	}
	withAlerts := *alerts
	if sel.active() && !given["alerts"] {
		withAlerts = false
	}

	nrKey, err := envProvider{name: "NEW_RELIC_USER_KEY", getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate validate: %v\n", err)
		return exitRuntime
	}
	apiKey, err := envProvider{name: "DD_API_KEY", getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate validate: %v\n", err)
		return exitRuntime
	}
	appKey, err := envProvider{name: "DD_APP_KEY", getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate validate: %v\n", err)
		return exitRuntime
	}
	redact := func(s string) string {
		for _, k := range []secrets.Secret{nrKey, apiKey, appKey} {
			if v := k.Reveal(); v != "" {
				s = strings.ReplaceAll(s, v, maskedKey)
			}
		}
		return s
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintln(env.Stderr, redact("migrate validate: "+fmt.Sprintf(format, a...)))
		return exitRuntime
	}

	s, err := snapshot.Read(*snap)
	if err != nil {
		return fail("%v", err)
	}
	if err := s.Verify(); err != nil {
		return fail("%v", err)
	}
	results, dashboards, code := translateSnapshot("validate", *snap, *mapPath, env)
	if code != exitOK {
		return code
	}
	if sel.active() {
		var unmatched []string
		dashboards, unmatched = sel.filter(dashboards)
		if len(unmatched) > 0 {
			fmt.Fprintf(env.Stderr, "migrate validate: --dashboard matched nothing: %s\n", strings.Join(unmatched, ", "))
			return exitUsage
		}
	}
	if !withAlerts {
		results = nil
	}

	nrc, err := newrelic.New(s.Inventory.Region, nrKey)
	if err != nil {
		return fail("%v", err)
	}
	if *nrURL != "" {
		nrc.BaseURL = *nrURL
	}
	nrc.HTTP = env.HTTP

	ddSite := *site
	if ddSite == "" {
		ddSite = env.Getenv("DD_SITE")
	}
	ddc, err := datadog.New(ddSite, apiKey, appKey)
	if err != nil {
		return fail("%v", err)
	}
	if *ddURL != "" {
		ddc.BaseURL = strings.TrimRight(*ddURL, "/")
	}
	ddc.HTTP = env.HTTP
	ddc.Budget = *budget

	win := validate.Window{From: winFrom, To: winTo}
	fmt.Fprintf(env.Stdout, "validating %d alert conditions and %d dashboards (account %d)\n",
		len(results), len(dashboards), s.Inventory.AccountID)
	fmt.Fprintf(env.Stdout, "window:   %s\n", win)
	items, runErr := validate.Run(env.ctx(), results, dashboards,
		nrRunner{c: nrc, acct: s.Inventory.AccountID}, ddc,
		validate.Options{From: winFrom, To: winTo, Tol: tol, Now: now})

	for _, it := range items {
		if it.Verdict == validate.VerdictSkipped {
			continue
		}
		fmt.Fprintln(env.Stdout, redact(formatItem(it)))
	}
	sum := validate.Summary(items)
	var parts []string
	for _, v := range validate.VerdictOrder() {
		parts = append(parts, fmt.Sprintf("%s %d", v, sum[v]))
	}
	fmt.Fprintf(env.Stdout, "parity:   %s   (%d Datadog requests)\n", strings.Join(parts, " · "), ddc.Used())

	// Write what was learned even when the run stopped early.
	if err := writeParity(*snap, items, win, now()); err != nil {
		return fail("%v", err)
	}
	fmt.Fprintf(env.Stdout, "validate: %s\nvalidate: %s\n", filepath.Join(*snap, validateJSONFile), filepath.Join(*snap, validateHTMLFile))
	if runErr != nil {
		return fail("stopped early: %v", runErr)
	}
	if validate.Partial(items) {
		fmt.Fprintln(env.Stderr, "migrate validate: partial: some items differ, returned no data or were rejected (exit 3)")
		return exitPartial
	}
	return exitOK
}

// parseWhen reads a time given as RFC3339 or as epoch milliseconds (epoch
// seconds are accepted too).
func parseWhen(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		switch {
		case n >= 1e12:
			return time.UnixMilli(n).UTC(), nil
		case n >= 1e9:
			return time.Unix(n, 0).UTC(), nil
		}
		return time.Time{}, fmt.Errorf("%q is neither epoch milliseconds nor RFC3339", s)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is neither RFC3339 (2026-12-15T11:36:00Z) nor epoch milliseconds", s)
	}
	return t.UTC(), nil
}

const maxSeriesLines = 40

func formatItem(it validate.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  %-9s %s %q", it.Verdict, it.Kind, it.Name)
	if it.Parent != "" {
		fmt.Fprintf(&b, " (%s)", it.Parent)
	}
	if len(it.Series) == 0 && (it.NR != nil || it.DD != nil) {
		fmt.Fprintf(&b, "  NR=%s DD=%s", numText(it.NR), numText(it.DD))
		if it.RelDiff != nil {
			fmt.Fprintf(&b, " diff=%.1f%%", *it.RelDiff*100)
		}
	}
	if n := len(it.Series); n > 0 {
		kw, cw := 5, 0
		for _, s := range it.Series {
			kw, cw = max(kw, len(s.Key)), max(cw, len(s.Column))
		}
		for i, s := range it.Series {
			if i == maxSeriesLines {
				fmt.Fprintf(&b, "\n      ... %d more series in validate.json", n-i)
				break
			}
			key := s.Key
			if key == "" {
				key = "(all)"
			}
			fmt.Fprintf(&b, "\n      %-*s  %-*s  %-10s NR %-10s DD %-10s %-10s %s", kw, key, cw, s.Column, s.Kind, numText(s.NR), numText(s.DD), seriesDiff(s), s.Verdict)
			if s.Note != "" {
				fmt.Fprintf(&b, " (%s)", s.Note)
			}
		}
	}
	for _, c := range it.Checks {
		if strings.HasPrefix(c, "compared per") {
			fmt.Fprintf(&b, "\n             - %s", c)
		}
	}
	if it.Detail != "" && it.Verdict != validate.VerdictMatch && it.Verdict != validate.VerdictClose {
		d := it.Detail
		if len(d) > 300 {
			d = d[:297] + "..."
		}
		fmt.Fprintf(&b, "\n             - %s", d)
	}
	return b.String()
}

func seriesDiff(s validate.SeriesResult) string {
	if s.Diff == nil {
		return "-"
	}
	if s.DiffUnit == "points" {
		return fmt.Sprintf("%+.2f pt", *s.Diff)
	}
	return fmt.Sprintf("%+.1f%%", *s.Diff*100)
}

func numText(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.4g", *p)
}

func writeParity(dir string, items []validate.Item, window validate.Window, now time.Time) error {
	data, err := json.MarshalIndent(items, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(filepath.Join(dir, validateJSONFile), data, 0o644)
	}
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := validate.WriteHTML(&b, items, window, now); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, validateHTMLFile), b.Bytes(), 0o644)
}
