package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"o11y-migrate/internal/datadog"
	tdd "o11y-migrate/internal/translate/datadog"
)

// This file compares one converted widget with its New Relic original, series
// by series: both platforms are asked for ONE value per group over the same
// fixed window, the groups are matched on their values, and every value column
// is judged with the tolerance of its kind (count, rate, average, percentile,
// percentage).

// Tolerances are the accepted differences per kind of value. Count, Rate,
// Average and Percentile are relative (0.05 = 5%); Points is absolute, for
// percentages (1 = one percentage point).
type Tolerances struct {
	Count, Rate, Average, Percentile, Points float64
}

// DefaultTolerances are tight on purpose: both platforms see the same traffic
// over a fixed window, so only sampling and timing differences remain.
func DefaultTolerances() Tolerances {
	return Tolerances{Count: 0.05, Rate: 0.05, Average: 0.10, Percentile: 0.10, Points: 1}
}

func (t *Tolerances) defaults() {
	d := DefaultTolerances()
	if t.Count <= 0 {
		t.Count = d.Count
	}
	if t.Rate <= 0 {
		t.Rate = d.Rate
	}
	if t.Average <= 0 {
		t.Average = d.Average
	}
	if t.Percentile <= 0 {
		t.Percentile = d.Percentile
	}
	if t.Points <= 0 {
		t.Points = d.Points
	}
}

// forKind returns the tolerance of a kind and whether it is absolute (points).
func (t Tolerances) forKind(kind string) (tol float64, points bool) {
	switch kind {
	case kindCount:
		return t.Count, false
	case kindRate:
		return t.Rate, false
	case kindPercentile:
		return t.Percentile, false
	case kindPercentage:
		return t.Points, true
	}
	return t.Average, false
}

// judge compares two numbers. diff is signed (dd - nr): a fraction of the larger
// value for relative kinds, percentage points for percentages.
func (t Tolerances) judge(kind string, nr, dd float64) (v Verdict, diff float64, unit string) {
	tol, points := t.forKind(kind)
	d := dd - nr
	if points {
		a := math.Abs(d)
		switch {
		case a <= tol:
			v = VerdictMatch
		case a <= 1.5*tol:
			v = VerdictClose
		default:
			v = VerdictDifferent
		}
		return v, d, "points"
	}
	if denom := math.Max(math.Abs(nr), math.Abs(dd)); denom > 0 {
		diff = d / denom
	}
	a := math.Abs(diff)
	switch {
	case a <= tol:
		v = VerdictMatch
	case kind == kindCount && math.Abs(d) <= 1: // a count off by one is noise at the window edge
		v = VerdictMatch
	case a <= 1.5*tol && a < 1:
		v = VerdictClose
	default:
		v = VerdictDifferent
	}
	return v, diff, "rel"
}

// ---- the Datadog side ---------------------------------------------------------

var (
	reBy       = regexp.MustCompile(`\s+by\s*\{([^}]*)\}`)
	reRollup   = regexp.MustCompile(`\.rollup\(\s*(sum|avg|min|max)\b`)
	rePctQuery = regexp.MustCompile(`^p\d+:`)
	reTop      = regexp.MustCompile(`^top\((.*),\s*\d+\s*,\s*"[a-z]+"\s*,\s*"(?:asc|desc)"\s*\)$`)
	reShift    = regexp.MustCompile(`calendar_shift\(|hour_before\(|timeshift\(|day_before\(|week_before\(|month_before\(`)
	reCountNN  = regexp.MustCompile(`^\(?\s*count_not_null\(\s*(query\d+)\s*\)\s*\)?$`)
)

// ddPlan is the Datadog side of a widget: its queries and formulas ready for the
// scalar endpoint, and the group-by tags of the queries (in FACET order).
type ddPlan struct {
	queries  []map[string]any
	formulas []string
	tags     []string
	labels   []string // the widget's own formula aliases (may be empty)
	text     string   // for the report
}

func deepCopy(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func trimTags(s string) []string {
	var out []string
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// metricGroupTags returns the group-by tags of a metrics query string.
func metricGroupTags(q string) []string {
	all := reBy.FindAllStringSubmatch(q, -1)
	if len(all) == 0 {
		return nil
	}
	return trimTags(all[len(all)-1][1])
}

// dropMetricTags removes the tags at the dropped positions from the query's
// "by {...}"; the clause goes away when no tag is left.
func dropMetricTags(q string, drop map[int]bool) string {
	locs := reBy.FindAllStringSubmatchIndex(q, -1)
	if len(locs) == 0 {
		return q
	}
	loc := locs[len(locs)-1]
	var keep []string
	for i, t := range trimTags(q[loc[2]:loc[3]]) {
		if !drop[i] {
			keep = append(keep, t)
		}
	}
	repl := ""
	if len(keep) > 0 {
		repl = " by {" + strings.Join(keep, ",") + "}"
	}
	return q[:loc[0]] + repl + q[loc[1]:]
}

// eventGroupTags returns the facets of a logs/rum query's group_by.
func eventGroupTags(q map[string]any) []string {
	var out []string
	gb, _ := q["group_by"].([]any)
	for _, g := range gb {
		m, _ := g.(map[string]any)
		out = append(out, asString(m["facet"]))
	}
	return out
}

// scalarAggregator picks how a query's timeseries folds into one number over the
// window, so the scalar endpoint shows what the widget shows: counts and sums of
// a trace metric add up, rates and averages average, percentiles of a
// distribution are computed over the whole window. It is the aggregator implied
// by the query itself; the widget's own aggregator, when it has one, wins (see
// buildDD). A request-weighted mean is a formula of two sum queries, so it
// comes out as total duration / total calls over the window.
func scalarAggregator(q string) string {
	switch {
	case reRollup.MatchString(q):
		return reRollup.FindStringSubmatch(q)[1]
	case rePctQuery.MatchString(q):
		return "percentile"
	case strings.Contains(q, ".as_rate()"):
		return "avg"
	case strings.Contains(q, ".as_count()"):
		return "sum"
	case strings.HasPrefix(q, "sum:trace."):
		return "sum" // sum of the durations of a trace distribution, or its hits
	case strings.HasPrefix(q, "min:"):
		return "min"
	case strings.HasPrefix(q, "max:"):
		return "max"
	}
	return "avg"
}

// buildDD prepares the queries and formulas of a widget request. It fails when
// the request cannot be turned into one scalar query per group.
func buildDD(queries, formulas []any) (*ddPlan, error) {
	p := &ddPlan{}
	var tagSets []string
	grouped := 0
	for _, q := range queries {
		m, ok := q.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("query is not an object")
		}
		m = deepCopy(m)
		var tags []string
		switch ds := asString(m["data_source"]); ds {
		case "metrics":
			qs := asString(m["query"])
			if strings.Contains(qs, "$") {
				return nil, fmt.Errorf("the query uses dashboard template variables")
			}
			tags = metricGroupTags(qs)
			if m["aggregator"] == nil {
				m["aggregator"] = scalarAggregator(qs)
			}
			p.text += qs + "; "
		case "logs", "rum", "spans", "events", "ci_pipelines", "ci_tests", "audit", "security_signals":
			tags = eventGroupTags(m)
			if s := compactJSON(m["search"]); strings.Contains(s, "$") {
				return nil, fmt.Errorf("the query uses dashboard template variables")
			}
			p.text += ds + " " + compactJSON(m["compute"]) + "; "
		default:
			return nil, fmt.Errorf("data source %q is not compared", ds)
		}
		if len(tags) > 0 {
			grouped++
		}
		tagSets = append(tagSets, strings.Join(tags, ","))
		if len(tags) > len(p.tags) {
			p.tags = tags
		}
		p.queries = append(p.queries, m)
	}
	for _, ts := range tagSets {
		if ts != tagSets[0] && ts != "" {
			return nil, fmt.Errorf("the queries group by different tags (%s)", strings.Join(tagSets, " | "))
		}
	}
	if grouped != 0 && grouped != len(queries) {
		return nil, fmt.Errorf("only some queries are grouped")
	}
	for _, f := range formulas {
		m, _ := f.(map[string]any)
		ft := strings.TrimSpace(asString(m["formula"]))
		if ft == "" {
			return nil, fmt.Errorf("a formula is empty")
		}
		if reShift.MatchString(ft) { // COMPARE WITH series: New Relic's single window has no such column
			continue
		}
		if sub := reTop.FindStringSubmatch(ft); sub != nil {
			ft = sub[1] // top() ranks the groups of a chart; the scalar request returns them all
		}
		p.formulas = append(p.formulas, ft)
		p.labels = append(p.labels, asString(m["alias"]))
	}
	if len(p.formulas) == 0 {
		return nil, fmt.Errorf("the request has no formulas")
	}
	return p, nil
}

// countGroupFormulas turns count_not_null(queryN) formulas into plain queryN
// ones when every formula is of that form. The translator writes
// uniqueCount(podName) as count_not_null over a query grouped by pod_name; the
// scalar request then returns one row per pod and the caller counts the rows
// that have a value, which is the number New Relic's uniqueCount returns. ok is
// false when any formula is something else.
func countGroupFormulas(formulas []string) ([]string, bool) {
	if len(formulas) == 0 {
		return nil, false
	}
	out := make([]string, len(formulas))
	for i, f := range formulas {
		m := reCountNN.FindStringSubmatch(strings.TrimSpace(f))
		if m == nil {
			return nil, false
		}
		out[i] = m[1]
	}
	return out, true
}

// collapseGroups folds the per-group rows of a count_not_null request into the
// one row of the ungrouped New Relic query: each cell is the number of groups
// that have a value for that formula.
func collapseGroups(rows []ddRow, nCols int) []ddRow {
	cells := make([]*float64, nCols)
	for j := range cells {
		n := 0.0
		for _, r := range rows {
			if j < len(r.Cells) && r.Cells[j] != nil {
				n++
			}
		}
		cells[j] = &n
	}
	return []ddRow{{Cells: cells}}
}

// request renders the scalar request with the group-by tags at the dropped
// positions removed.
func (p *ddPlan) request(drop map[int]bool) (queries, formulas []any) {
	for _, q := range p.queries {
		m := deepCopy(q)
		switch asString(m["data_source"]) {
		case "metrics":
			m["query"] = dropMetricTags(asString(m["query"]), drop)
		default:
			var keep []any
			gb, _ := m["group_by"].([]any)
			for i, g := range gb {
				if drop[i] {
					continue
				}
				if gm, ok := g.(map[string]any); ok {
					if n, _ := gm["limit"].(float64); n < eventGroupLimit {
						gm["limit"] = eventGroupLimit
					}
				}
				keep = append(keep, g)
			}
			if len(keep) == 0 {
				delete(m, "group_by")
			} else {
				m["group_by"] = keep
			}
		}
		queries = append(queries, m)
	}
	for _, f := range p.formulas {
		formulas = append(formulas, map[string]any{"formula": f, "limit": map[string]any{"count": groupLimit, "order": "desc"}})
	}
	return queries, formulas
}

// groupLimit is the most groups asked of Datadog per formula; eventGroupLimit is
// the same for a logs/RUM group-by (the endpoint rejects 1000 there).
const (
	groupLimit      = 1000
	eventGroupLimit = 100
)

// ddRow is one Datadog group: its tag values and one cell per formula.
type ddRow struct {
	Group []string
	Cells []*float64
}

// groupText joins the values of one group cell. The scalar endpoint wraps every
// value in a list; a list with several values (a multi-valued tag) is joined, so
// two groups never collapse into one key.
func groupText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		// A series can carry the same tag twice ("device:Wi-Fi,device:wi-fi"):
		// values equal after normName are one value, so they join the same group.
		parts := make([]string, 0, len(x))
		seen := map[string]bool{}
		for _, e := range x {
			t := scalarText(e)
			if k := normName(t); !seen[k] {
				seen[k] = true
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, ",")
	}
	return scalarText(v)
}

// parseScalar reads a scalar answer into rows. nTags is the number of group-by
// tags the request carried; the answer must have one group column per tag and
// no two rows with the same group.
func parseScalar(sc *datadog.Scalar, nTags int) ([]ddRow, error) {
	var groups, nums []datadog.ScalarColumn
	for _, c := range sc.Columns {
		switch c.Type {
		case "group":
			groups = append(groups, c)
		case "number":
			nums = append(nums, c)
		}
	}
	n := 0
	for _, c := range append(append([]datadog.ScalarColumn{}, nums...), groups...) {
		if len(c.Values) > n {
			n = len(c.Values)
		}
	}
	if n == 0 {
		return nil, nil // no series at all, for example a metric without errors
	}
	if len(groups) < nTags {
		return nil, fmt.Errorf("datadog returned %d group column(s) for %d group-by tag(s): the tag values are truncated", len(groups), nTags)
	}
	seen := map[string]bool{}
	rows := make([]ddRow, 0, n)
	for i := 0; i < n; i++ {
		r := ddRow{}
		for _, g := range groups[:nTags] {
			if i < len(g.Values) {
				r.Group = append(r.Group, groupText(g.Values[i]))
			} else {
				r.Group = append(r.Group, "")
			}
		}
		for _, c := range nums {
			var cell *float64
			if i < len(c.Values) {
				if f, ok := c.Values[i].(float64); ok {
					cell = &f
				}
			}
			r.Cells = append(r.Cells, cell)
		}
		k := normKey(r.Group)
		if nTags > 0 && seen[k] {
			return nil, fmt.Errorf("datadog returned two rows for group %q: the group tags are truncated", strings.Join(r.Group, ","))
		}
		seen[k] = true
		rows = append(rows, r)
	}
	return rows, nil
}

// normName normalises a name the way Datadog normalises tag values: lower case,
// every run of characters that are not letters or digits becomes one "_", and
// leading and trailing "_" are trimmed. New Relic facet values and Datadog group
// values both go through it, so "VMware Network Adapter VMnet1" joins
// "vmware_network_adapter_vmnet1" and "C:" joins "c:".
func normName(v string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(v) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if sep && b.Len() > 0 {
				b.WriteByte('_')
			}
			sep = false
			b.WriteRune(r)
		} else {
			sep = true
		}
	}
	return b.String()
}

func normKey(vals []string) string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = normName(v)
	}
	return strings.Join(out, "\x1f")
}

// ---- dimensions whose values differ by design ---------------------------------

// designDiff lists New Relic attributes whose values cannot match the Datadog tag
// the catalog maps them to: the New Relic external.host is a host name
// ("localhost"), the Datadog peer.service the name of the called service.
var designDiff = map[string]string{
	"external.host": "peer.service",
	// A New Relic transaction name ("WebTransaction/Servlet/ProxyServlet") is
	// not a Datadog resource name ("get_/api/orders").
	"name": "resource_name",
}

// ---- expected differences ----------------------------------------------------

// explainRule maps a translation warning to the series it accounts for.
type explainRule struct {
	warn    string // lower-case substring of the widget's warn: reason
	label   string
	applies func(c nrCol, s SeriesResult) bool
}

var explainRules = []explainRule{
	{"error definitions differ", "error definition", func(c nrCol, _ SeriesResult) bool {
		return c.Err && (c.Kind == kindCount || c.Kind == kindRate || c.Kind == kindPercentage)
	}},
	{"marks outbound http client spans as errors", "error definition", func(c nrCol, _ SeriesResult) bool {
		return c.Err && (c.Kind == kindCount || c.Kind == kindRate || c.Kind == kindPercentage)
	}},
	{"datadog times outbound http calls", "external-call timing", func(c nrCol, s SeriesResult) bool {
		return (c.Kind == kindAverage || c.Kind == kindPercentile) && s.Diff != nil && *s.Diff > 0
	}},
	{"span data is sampled", "sampled spans", func(c nrCol, _ SeriesResult) bool { return c.Kind == kindCount }},
	{"average of datadog's per-interval percentiles", "whole-window percentile", func(c nrCol, _ SeriesResult) bool { return c.Kind == kindPercentile }},
	{"apdex t=", "apdex threshold", func(c nrCol, _ SeriesResult) bool { return c.Kind == kindApdex }},
	// max()/min() of an infrastructure gauge: New Relic samples every 5-10 s and
	// the Datadog Agent reports the average of each 15 s, so a short spike is
	// averaged away. Only max/min columns; an average column stays different.
	{"peaks of a sampled gauge depend on", "agent sample interval", func(c nrCol, _ SeriesResult) bool {
		return c.Extreme == "max" || c.Extreme == "min"
	}},
}

// groupRules are warnings about a group-by or filter value that does not mean
// the same on both sides, so the groups do not line up: a group present on one
// side only is no_data. They explain no_data series only (a group present on
// both sides with different values stays different), and only in a widget that
// carries that warning.
var groupRules = []explainRule{
	// StorageSample.mountPoint warn: Datadog's device tag is the block device on Linux.
	{"is the mount point only on windows", "mount point is not Datadog's device tag", func(nrCol, SeriesResult) bool { return true }},
	// NetworkSample.interfaceName warn: interfaces New Relic filters out exist in
	// Datadog only. A group New Relic has and Datadog lacks stays no_data.
	{"skips loopback and virtual interfaces", "interface New Relic does not report", func(_ nrCol, s SeriesResult) bool {
		return s.NR == nil && s.DD != nil
	}},
	// K8sContainerSample.containerImage warn: New Relic's value includes the image
	// tag ("nginx:1.27-alpine"), Datadog's image_name does not ("nginx"), so the
	// group values never line up.
	{"image_name tag, which has no tag part", "New Relic's containerImage includes the image tag", func(nrCol, SeriesResult) bool { return true }},
}

// explainedBy returns the label and warn text of the first warning that accounts
// for a differing series. A series with no value on one side (no_data) is
// explained by group rules; a differing one by the other rules.
func explainedBy(warns []string, c nrCol, s SeriesResult) (label, text string, ok bool) {
	rules := explainRules
	if s.Verdict == VerdictNoData {
		rules = groupRules
	}
	for _, w := range warns {
		lw := strings.ToLower(w)
		for _, r := range rules {
			if strings.Contains(lw, r.warn) && r.applies(c, s) {
				return r.label, w, true
			}
		}
	}
	return "", "", false
}

func widgetWarns(reasons []string) []string {
	var out []string
	for _, r := range reasons {
		if strings.HasPrefix(r, tdd.PrefixWarn) {
			out = append(out, strings.TrimPrefix(r, tdd.PrefixWarn))
		}
	}
	return out
}

// ---- the comparison ------------------------------------------------------------

// severity orders verdicts: the widget takes the worst of its series.
func severity(v Verdict) int {
	switch v {
	case VerdictMatch:
		return 0
	case VerdictClose:
		return 1
	case VerdictExplained:
		return 2
	case VerdictDifferent:
		return 3
	case VerdictNoData:
		return 4
	case VerdictError:
		return 5
	}
	return -1
}

func fmtDiff(s SeriesResult) string {
	if s.Diff == nil {
		return ""
	}
	if s.DiffUnit == "points" {
		return fmt.Sprintf("%+.2f pt", *s.Diff)
	}
	return fmt.Sprintf("%+.1f%%", *s.Diff*100)
}

// compareWidget runs the formula-request form of a widget on both platforms and
// fills the item's series.
func (r *runner) compareWidget(ctx context.Context, it Item, w tdd.WidgetResult, req map[string]any) Item {
	queries, _ := req["queries"].([]any)
	formulas, _ := req["formulas"].([]any)
	for _, q := range w.NRQL {
		if strings.Contains(q, "{{") {
			return valid(it, "the query uses dashboard variables: not compared")
		}
	}
	dd, err := buildDD(queries, formulas)
	if err != nil {
		return valid(it, "not compared: "+err.Error())
	}
	it.DDQuery = strings.TrimSuffix(dd.text, "; ")

	// New Relic side, first pass: learn the facets.
	_, facets, err := planNR(w.NRQL[0], r.from, r.to, nil)
	if err != nil {
		return valid(it, "not compared: "+err.Error())
	}
	// uniqueCount over infrastructure data: no New Relic facet, one Datadog group
	// per counted entity (count_not_null of a query grouped by pod_name or host).
	countGroups := false
	if len(facets) == 0 && len(dd.tags) > 0 {
		if fs, ok := countGroupFormulas(dd.formulas); ok {
			dd.formulas, countGroups = fs, true
		}
	}
	if len(facets) != len(dd.tags) && !countGroups {
		return valid(it, fmt.Sprintf("not compared: the New Relic query facets by %d attribute(s) %v, the Datadog query groups by %d tag(s) %v", len(facets), facets, len(dd.tags), dd.tags))
	}
	drop := map[int]bool{}
	var dropped []string
	for i, f := range facets {
		if want, ok := designDiff[strings.ToLower(f)]; ok && want == dd.tags[i] {
			drop[i] = true
			dropped = append(dropped, dd.tags[i])
		}
	}
	var tags []string
	for i, t := range dd.tags {
		if !drop[i] && !countGroups {
			tags = append(tags, t)
		}
	}
	if countGroups {
		it.Checks = append(it.Checks, fmt.Sprintf("compared as the number of %s series with a value (count_not_null)", strings.Join(dd.tags, ", ")))
	} else if len(dropped) > 0 {
		it.Checks = append(it.Checks, fmt.Sprintf("compared per %s; %s values differ by design", orAll(tags), strings.Join(dropped, ", ")))
	} else if len(tags) > 0 {
		it.Checks = append(it.Checks, "compared per "+strings.Join(tags, ", "))
	}

	var plans []*nrPlan
	var cols []nrCol
	for _, src := range w.NRQL {
		p, fs, perr := planNR(src, r.from, r.to, drop)
		if perr != nil {
			return valid(it, "not compared: "+perr.Error())
		}
		if len(fs) != len(facets) || strings.Join(fs, ",") != strings.Join(facets, ",") {
			return valid(it, "not compared: the widget's queries facet by different attributes")
		}
		plans = append(plans, p)
		cols = append(cols, p.Cols...)
	}
	if len(cols) != len(dd.formulas) {
		return valid(it, fmt.Sprintf("not compared: New Relic returns %d value column(s), the Datadog request has %d formula(s)", len(cols), len(dd.formulas)))
	}
	for i := range cols {
		if cols[i].Auto && dd.labels[i] != "" {
			cols[i].Label = dd.labels[i]
		}
	}
	it.NRQLRun = plans[0].Text

	// Datadog: one scalar request over the window.
	qs, fs := dd.request(drop)
	sc, err := r.dd.QueryScalar(ctx, r.from, r.to, qs, fs)
	if err != nil {
		r.failure(err)
		it.Verdict = VerdictError
		it.Detail = "datadog scalar query: " + err.Error()
		return it
	}
	nGroupTags := len(tags)
	if countGroups {
		nGroupTags = len(dd.tags)
	}
	ddRows, err := parseScalar(sc, nGroupTags)
	if err != nil {
		it.Verdict = VerdictError
		it.Detail = err.Error()
		return it
	}
	if countGroups {
		ddRows = collapseGroups(ddRows, len(cols))
	}
	// A request with several formulas answers one number column per formula.
	for i := range ddRows {
		for len(ddRows[i].Cells) < len(cols) {
			ddRows[i].Cells = append(ddRows[i].Cells, nil)
		}
	}

	// New Relic: one query per widget query; rows are joined on their facet values.
	type nrCells struct {
		group []string
		cells []*float64
	}
	nrByKey := map[string]*nrCells{}
	offset := 0
	for _, p := range plans {
		rows, err := r.nr.NRQL(ctx, p.Text)
		if err != nil {
			it.Verdict = VerdictError
			it.Detail = "new relic query: " + err.Error()
			return it
		}
		for _, row := range parseNRRows(rows, p) {
			k := normKey(row.Facets)
			e := nrByKey[k]
			if e == nil {
				e = &nrCells{group: row.Facets, cells: make([]*float64, len(cols))}
				nrByKey[k] = e
			}
			for j, c := range row.Cells {
				e.cells[offset+j] = c
			}
		}
		offset += len(p.Cols)
	}

	ddByKey := map[string]ddRow{}
	for _, row := range ddRows {
		ddByKey[normKey(row.Group)] = row
	}
	keySet := map[string]bool{}
	for k := range nrByKey {
		keySet[k] = true
	}
	for k := range ddByKey {
		keySet[k] = true
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// The largest value of each column across all groups: the scale the chart is
	// read at (see negligibleShare).
	colMax := make([]float64, len(cols))
	for _, k := range keys {
		var rows [][]*float64
		if e, ok := nrByKey[k]; ok {
			rows = append(rows, e.cells)
		}
		if e, ok := ddByKey[k]; ok {
			rows = append(rows, e.Cells)
		}
		for _, cells := range rows {
			for j := range cols {
				if j < len(cells) && cells[j] != nil {
					colMax[j] = math.Max(colMax[j], math.Abs(*cells[j]))
				}
			}
		}
	}

	warns := widgetWarns(w.Reasons)
	var explainedText []string
	for _, k := range keys {
		var group []string
		var nrc, ddc []*float64
		if e, ok := nrByKey[k]; ok {
			group, nrc = e.group, e.cells
		}
		if e, ok := ddByKey[k]; ok {
			group, ddc = e.Group, e.Cells // Datadog's spelling of the value
		}
		label := groupLabel(tags, group)
		for j, c := range cols {
			var nv, dv *float64
			if nrc != nil {
				nv = nrc[j]
			}
			if ddc != nil && j < len(ddc) {
				dv = ddc[j]
			}
			s, ok := r.judgeSeries(c, label, nv, dv)
			if !ok {
				continue
			}
			if negligible(s, colMax[j], len(keys)) {
				s.Verdict = VerdictMatch
				s.Note = fmt.Sprintf("negligible: the difference is %.2g%% of the widget's largest value", math.Abs(*s.DD-*s.NR)/colMax[j]*100)
			}
			if s.Verdict == VerdictClose || s.Verdict == VerdictDifferent || s.Verdict == VerdictNoData {
				if lbl, text, ok := explainedBy(warns, c, s); ok {
					s.Verdict = VerdictExplained
					s.Note = strings.TrimSpace("explained: " + lbl + "; " + s.Note)
					s.Note = strings.TrimSuffix(s.Note, ";")
					explainedText = appendUnique(explainedText, text)
				}
			}
			it.Series = append(it.Series, s)
		}
	}
	return finishWidget(it, explainedText)
}

// negligibleShare: a relative difference on a group whose absolute difference is
// below this share of the widget's largest value in the same column cannot be
// seen on the chart (an idle container at 0.000002 vs 0.0000015 cores next to
// one at 0.25 cores is 100% apart but invisible), so it is a match.
const negligibleShare = 0.001

func negligible(s SeriesResult, colMax float64, groups int) bool {
	if groups < 2 || s.NR == nil || s.DD == nil || s.DiffUnit != "rel" || colMax <= 0 {
		return false
	}
	if s.Verdict != VerdictClose && s.Verdict != VerdictDifferent {
		return false
	}
	return math.Abs(*s.DD-*s.NR) <= negligibleShare*colMax
}

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func orAll(tags []string) string {
	if len(tags) == 0 {
		return "the whole window (no group)"
	}
	return strings.Join(tags, ", ")
}

func groupLabel(tags, vals []string) string {
	if len(tags) == 0 {
		return ""
	}
	parts := make([]string, len(tags))
	for i, t := range tags {
		v := ""
		if i < len(vals) {
			v = vals[i]
		}
		parts[i] = t + "=" + v
	}
	return strings.Join(parts, ", ")
}

// judgeSeries compares one cell. ok is false when neither side has a value.
func (r *runner) judgeSeries(c nrCol, key string, nv, dv *float64) (SeriesResult, bool) {
	s := SeriesResult{Key: key, Column: c.Label, Kind: c.Kind, NR: nv, DD: dv}
	if nv == nil && dv == nil {
		return s, false
	}
	// A count, rate or percentage with no row at all is zero (a service without
	// errors has no error series); a missing average or percentile is no data.
	zeroOK := c.Kind == kindCount || c.Kind == kindRate || c.Kind == kindPercentage
	n, d := 0.0, 0.0
	if nv != nil {
		n = *nv
	}
	if dv != nil {
		d = *dv
	}
	if (nv == nil || dv == nil) && !zeroOK && n+d != 0 {
		s.Verdict = VerdictNoData
		if nv == nil {
			s.Note = "New Relic returned no value for this group"
		} else {
			s.Note = "Datadog returned no value for this group"
		}
		return s, true
	}
	v, diff, unit := r.opts.Tol.judge(c.Kind, n, d)
	s.Verdict, s.Diff, s.DiffUnit = v, &diff, unit
	switch {
	case nv == nil:
		s.Note = "no New Relic row: counted as 0"
	case dv == nil:
		s.Note = "no Datadog series: counted as 0"
	}
	return s, true
}

// finishWidget sets the widget verdict (the worst series) and detail.
func finishWidget(it Item, explained []string) Item {
	if len(it.Series) == 0 {
		it.Verdict = VerdictMatch
		it.Detail = "no data on either side (both zero)"
		return it
	}
	worst := VerdictMatch
	counts := map[Verdict]int{}
	for _, s := range it.Series {
		counts[s.Verdict]++
		if severity(s.Verdict) > severity(worst) {
			worst = s.Verdict
		}
	}
	it.Verdict = worst
	if len(it.Series) == 1 {
		s := it.Series[0]
		it.NR, it.DD = s.NR, s.DD
		if s.Diff != nil && s.DiffUnit == "rel" {
			a := math.Abs(*s.Diff)
			it.RelDiff = &a
		}
	}
	var parts []string
	for _, v := range []Verdict{VerdictMatch, VerdictClose, VerdictExplained, VerdictDifferent, VerdictNoData} {
		if counts[v] > 0 {
			parts = append(parts, strconv.Itoa(counts[v])+" "+string(v))
		}
	}
	it.Detail = fmt.Sprintf("%d series: %s", len(it.Series), strings.Join(parts, ", "))
	if len(explained) > 0 {
		it.Detail += "; explained by: " + strings.Join(explained, " | ")
	}
	return it
}
