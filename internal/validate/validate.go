// Package validate checks the converted items against both platforms: for each
// alert condition and dashboard widget that was translated automatically, it runs
// the original NRQL on New Relic and the converted query on Datadog over the same
// window and compares the numbers.
//
// Widgets are compared series by series: both platforms are asked for one value
// per group (FACET / group-by) over a fixed window, the groups are matched on
// their values and every value column is judged with the tolerance of its kind
// (counts, rates, averages, percentiles, percentages; see Tolerances). A
// difference that a translation warning accounts for (error definition, sampled
// spans, outbound-call timing, ...) is reported as "explained" instead of
// "different".
//
// Monitors also go through Datadog's monitor validation endpoint.
package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"o11y-migrate/internal/datadog"
	tdd "o11y-migrate/internal/translate/datadog"
)

// Verdict is the outcome for one item or series.
type Verdict string

const (
	VerdictMatch     Verdict = "match"     // within the tolerance
	VerdictClose     Verdict = "close"     // within 1.5x the tolerance
	VerdictExplained Verdict = "explained" // differs, but a translation warning accounts for it
	VerdictDifferent Verdict = "different" // further apart than that
	VerdictNoData    Verdict = "no_data"   // one side returned nothing the other did
	VerdictError     Verdict = "error"     // a platform rejected the query
	VerdictValid     Verdict = "valid"     // Datadog accepted/ran it; nothing was compared
	VerdictSkipped   Verdict = "skipped"   // not migrated automatically; nothing to compare
)

// SeriesResult is the comparison of one value of one group of a widget.
type SeriesResult struct {
	Key      string   `json:"key,omitempty"` // for example "service=api-gateway"; empty without a group
	Column   string   `json:"column"`        // alias, "p95", or the SELECT item
	Kind     string   `json:"kind"`          // count, rate, average, percentile, percentage, apdex
	NR       *float64 `json:"nr,omitempty"`
	DD       *float64 `json:"dd,omitempty"`
	Diff     *float64 `json:"diff,omitempty"`     // signed (DD - NR): fraction of the larger value, or points
	DiffUnit string   `json:"diffUnit,omitempty"` // "rel" or "points"
	Verdict  Verdict  `json:"verdict"`
	Note     string   `json:"note,omitempty"`
}

// Item is the parity result of one alert condition or widget.
type Item struct {
	Kind    string         `json:"kind"` // "alert" or "widget"
	Parent  string         `json:"parent,omitempty"`
	Name    string         `json:"name"`
	Status  tdd.Status     `json:"status"` // translation status
	Verdict Verdict        `json:"verdict"`
	NR      *float64       `json:"nr,omitempty"`
	DD      *float64       `json:"dd,omitempty"`
	RelDiff *float64       `json:"relDiff,omitempty"`
	Series  []SeriesResult `json:"series,omitempty"`
	Checks  []string       `json:"checks,omitempty"`
	Detail  string         `json:"detail,omitempty"`
	NRQL    string         `json:"nrql,omitempty"`
	NRQLRun string         `json:"nrqlRun,omitempty"` // the NRQL actually run (fixed window, one value per group)
	DDQuery string         `json:"ddQuery,omitempty"`
}

// NRRunner runs a read-only NRQL query.
type NRRunner interface {
	NRQL(ctx context.Context, nrql string) ([]map[string]any, error)
}

// DDRunner is the part of the Datadog client validate needs.
type DDRunner interface {
	ValidateMonitor(ctx context.Context, monitorJSON []byte) error
	QueryTimeseries(ctx context.Context, from, to time.Time, query string) ([]datadog.Series, error)
	QueryScalar(ctx context.Context, from, to time.Time, queries, formulas []any) (*datadog.Scalar, error)
}

// Options control a run.
type Options struct {
	// Window is the rolling window ("the last Window" up to Now); default 30m.
	// It is used only when From and To are zero.
	Window time.Duration
	// From and To fix the window (both set): the same numbers can then be
	// compared with a screenshot of either platform.
	From, To time.Time
	// Tol are the tolerances; zero fields take DefaultTolerances.
	Tol Tolerances
	Now func() time.Time
}

func (o *Options) defaults() {
	if o.Window <= 0 {
		o.Window = 30 * time.Minute
	}
	o.Tol.defaults()
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Run validates every alert result and every widget of every dashboard.
// It never returns early on a per-item failure: the failure becomes the item's
// verdict. A fatal platform problem (bad credentials, budget) is reported via
// the returned error together with the items done so far.
func Run(ctx context.Context, alerts []tdd.Result, dashboards []tdd.DashboardResult, nr NRRunner, dd DDRunner, opts Options) ([]Item, error) {
	opts.defaults()
	r := &runner{nr: nr, dd: dd, opts: opts}
	if !opts.From.IsZero() && !opts.To.IsZero() {
		r.from, r.to = opts.From, opts.To
	} else {
		r.to = opts.Now()
		r.from = r.to.Add(-opts.Window)
	}
	for _, a := range alerts {
		it := r.alert(ctx, a)
		r.items = append(r.items, it)
		if r.fatal != nil {
			return r.items, r.fatal
		}
	}
	for _, d := range dashboards {
		for _, p := range d.Pages {
			for _, w := range p.Widgets {
				it := r.widget(ctx, d.Name+" / "+p.PageName, w)
				r.items = append(r.items, it)
				if r.fatal != nil {
					return r.items, r.fatal
				}
			}
		}
	}
	return r.items, nil
}

// Summary counts items per verdict.
func Summary(items []Item) map[Verdict]int {
	m := map[Verdict]int{}
	for _, it := range items {
		m[it.Verdict]++
	}
	return m
}

// Partial reports whether anything needs a human: a difference, a missing side
// or a rejected query. An explained difference does not count.
func Partial(items []Item) bool {
	for _, it := range items {
		switch it.Verdict {
		case VerdictDifferent, VerdictNoData, VerdictError:
			return true
		}
	}
	return false
}

type runner struct {
	nr       NRRunner
	dd       DDRunner
	opts     Options
	from, to time.Time
	items    []Item
	fatal    error
}

// failure classifies an API error: bad credentials (401) and an exhausted budget
// stop the run. A 403 is only about one item (the app key may lack, say, log or
// RUM read access), so that item fails and the run goes on.
func (r *runner) failure(err error) {
	if err == nil || r.fatal != nil {
		return
	}
	if err == datadog.ErrBudget {
		r.fatal = err
		return
	}
	if he, ok := err.(*datadog.HTTPError); ok && he.Status == 401 {
		r.fatal = fmt.Errorf("datadog rejected the credentials (HTTP 401): check DD_API_KEY, DD_APP_KEY and the site")
	}
}

// ---- alerts -----------------------------------------------------------------

var (
	reMonitorPrefix = regexp.MustCompile(`^\s*[a-z_]+\(last_[0-9a-z]+\)\s*:\s*`)
	reComparator    = regexp.MustCompile(`\s*(>=|<=|>|<|==)\s*-?[0-9.eE+-]+\s*$`)
)

func monitorBody(m tdd.Monitor) []byte {
	b, _ := json.Marshal(m)
	return b
}

func (r *runner) alert(ctx context.Context, a tdd.Result) Item {
	it := Item{Kind: "alert", Parent: a.PolicyName, Name: a.RuleName, Status: a.Status, NRQL: a.NRQL}
	if !a.Deployable() {
		it.Verdict = VerdictSkipped
		it.Detail = fmt.Sprintf("not deployed (status %s): nothing to compare", a.Status)
		return it
	}
	if err := r.dd.ValidateMonitor(ctx, monitorBody(a.Monitor)); err != nil {
		r.failure(err)
		it.Verdict = VerdictError
		it.Detail = "monitor/validate: " + err.Error()
		return it
	}
	it.Checks = append(it.Checks, "monitor/validate: ok")

	q := a.Monitor.Query
	switch {
	case a.Monitor.Type == "log alert":
		return valid(it, "log alert: accepted by Datadog; no metric to compare")
	case strings.Contains(q, "anomalies("):
		return valid(it, "anomaly monitor: accepted by Datadog; a baseline has no single number to compare")
	}
	metric := strings.TrimSpace(reComparator.ReplaceAllString(reMonitorPrefix.ReplaceAllString(q, ""), ""))
	it.DDQuery = metric

	ser, err := r.dd.QueryTimeseries(ctx, r.from, r.to, metric)
	if err != nil {
		r.failure(err)
		it.Verdict = VerdictError
		it.Detail = "datadog query: " + err.Error()
		return it
	}
	var pts []float64
	for _, s := range ser {
		pts = append(pts, s.Points...)
	}
	kind := aggKind(a.NRQL)
	var ddv *float64
	if len(pts) > 0 {
		v := foldPoints(pts, a.NRQL)
		if a.ValueScale > 0 && a.ValueScale != 1 {
			// The query is in Datadog's unit (nanocores, a 0-1 fraction); New Relic's
			// number is in its own (cores, percent).
			v /= a.ValueScale
		}
		switch kind {
		case kindCount:
			v = sum(pts)
		case kindRate:
			// New Relic rate(count(*), 1 minute) is per minute; .as_rate() is per second
			if secs := rateUnitSeconds(a.NRQL); secs > 0 && strings.Contains(metric, ".as_rate()") {
				v *= secs
			}
		}
		ddv = &v
	}
	return r.finish(ctx, it, a.NRQL, ddv, kind)
}

// ---- widgets ----------------------------------------------------------------

func (r *runner) widget(ctx context.Context, parent string, w tdd.WidgetResult) Item {
	it := Item{Kind: "widget", Parent: parent, Name: w.Title, Status: w.Status}
	if len(w.NRQL) > 0 {
		it.NRQL = w.NRQL[0]
	}
	if w.Status != tdd.StatusAuto && w.Status != tdd.StatusAutoWarn {
		it.Verdict = VerdictSkipped
		it.Detail = fmt.Sprintf("not migrated automatically (status %s)", w.Status)
		return it
	}
	req := firstRequest(normalize(w.Definition))
	if req == nil || it.NRQL == "" {
		return valid(it, fmt.Sprintf("%s widget has no query to compare", asString(w.Definition["type"])))
	}

	switch {
	case req["queries"] != nil && req["formulas"] != nil:
		return r.compareWidget(ctx, it, w, req)
	case asString(req["q"]) != "":
		// Old-style single metric query: one number, as for an alert.
		q := asString(req["q"])
		it.DDQuery = q
		ser, err := r.dd.QueryTimeseries(ctx, r.from, r.to, q)
		if err != nil {
			r.failure(err)
			it.Verdict = VerdictError
			it.Detail = "datadog query: " + err.Error()
			return it
		}
		var pts []float64
		for _, s := range ser {
			pts = append(pts, s.Points...)
		}
		var ddv *float64
		if len(pts) > 0 {
			v := foldPoints(pts, it.NRQL)
			ddv = &v
		}
		return r.finish(ctx, it, it.NRQL, ddv, aggKind(it.NRQL))
	}
	return valid(it, "widget form has no query to run")
}

// ---- shared -----------------------------------------------------------------

func valid(it Item, detail string) Item {
	it.Verdict = VerdictValid
	it.Detail = detail
	return it
}

// finish runs the NRQL (already windowed for widgets; windowed here for alerts)
// and compares it with the Datadog number.
func (r *runner) finish(ctx context.Context, it Item, nrql string, ddv *float64, kind string) Item {
	nrql, _ = windowNRQL(nrql, r.from, r.to)
	it.NRQLRun = nrql
	rows, err := r.nr.NRQL(ctx, nrql)
	if err != nil {
		it.Verdict = VerdictError
		it.Detail = "new relic query: " + err.Error()
		return it
	}
	nrv, ok := nrValue(rows)
	if !ok {
		nrv = 0
	}
	hasNR := ok && nrv != 0
	if ok {
		v := nrv
		it.NR = &v
	}
	it.DD = ddv

	switch {
	case ddv == nil && !hasNR:
		it.Verdict = VerdictMatch // nothing on either side
		it.Detail = "no data on either side (both zero)"
		return it
	case ddv == nil:
		it.Verdict = VerdictNoData
		it.Detail = "Datadog returned no data while New Relic did (is the Datadog copy receiving traffic?)"
		return it
	case !ok:
		it.Verdict = VerdictNoData
		it.Detail = "New Relic returned no data while Datadog did"
		return it
	}
	v, diff, unit := r.opts.Tol.judge(kind, nrv, *ddv)
	it.Verdict = v
	a := math.Abs(diff)
	if unit == "rel" {
		it.RelDiff = &a
	}
	tol, points := r.opts.Tol.forKind(kind)
	if points {
		it.Detail = fmt.Sprintf("%s: %+.2f points (tolerance %.4g points)", kind, diff, tol)
	} else {
		it.Detail = fmt.Sprintf("%s: %+.1f%% (tolerance %.0f%%)", kind, diff*100, tol*100)
	}
	return it
}

func mean(v []float64) float64 { return sum(v) / float64(len(v)) }
func sum(v []float64) float64 {
	t := 0.0
	for _, x := range v {
		t += x
	}
	return t
}

// normalize round-trips a definition through JSON so every nested list is
// []any and every object map[string]any, whatever Go types built it.
func normalize(def map[string]any) map[string]any {
	b, err := json.Marshal(def)
	if err != nil {
		return def
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return def
	}
	return out
}

func firstRequest(def map[string]any) map[string]any {
	switch v := def["requests"].(type) {
	case []any:
		if len(v) > 0 {
			m, _ := v[0].(map[string]any)
			return m
		}
	case []map[string]any:
		if len(v) > 0 {
			return v[0]
		}
	case map[string]any:
		return v
	}
	return nil
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func compactJSON(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 120 {
		s = s[:120] + "..."
	}
	return s
}
