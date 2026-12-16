package validate

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"o11y-migrate/internal/nrql"
)

var reSelectFn = regexp.MustCompile(`(?i)\bSELECT\s+([a-z_]+)\s*\(`)

// clauseWords start a trailing NRQL clause. Matching is case-insensitive, only
// at a word start, and never inside a quoted string.
var clauseWords = []string{"SINCE", "UNTIL", "TIMESERIES", "COMPARE WITH", "FACET", "LIMIT", "ORDER BY", "WITH TIMEZONE"}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// splitClauses cuts q into the part before the first trailing clause, followed
// by one string per clause, each starting with its keyword.
func splitClauses(q string) []string {
	var cuts []int
	var quote byte
	for i := 0; i < len(q); i++ {
		c := q[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if i == 0 || !isSpace(q[i-1]) {
			continue
		}
		rest := strings.ToUpper(q[i:])
		for _, w := range clauseWords {
			if strings.HasPrefix(rest, w) && (len(rest) == len(w) || isSpace(rest[len(w)])) {
				cuts = append(cuts, i)
				break
			}
		}
	}
	var out []string
	prev := 0
	for _, c := range cuts {
		out = append(out, strings.TrimSpace(q[prev:c]))
		prev = c
	}
	return append(out, strings.TrimSpace(q[prev:]))
}

// windowNRQL rewrites a query text so it asks for one value per facet over the
// fixed window [from, to]: SINCE, UNTIL, TIMESERIES, COMPARE WITH (and, for a
// faceted query, LIMIT) are dropped and "SINCE <from ms> UNTIL <to ms>" is added
// (a faceted query also gets LIMIT MAX). It reports whether the query has a
// FACET (it then returns several rows).
//
// This is the text-level rewrite used for alert conditions and as the fallback
// for widgets the NRQL parser does not model; widgets normally go through
// planNR, which works on the parsed query.
func windowNRQL(q string, from, to time.Time) (string, bool) {
	parts := splitClauses(strings.TrimSpace(q))
	kept := []string{parts[0]}
	faceted := false
	for _, p := range parts[1:] {
		up := strings.ToUpper(p)
		switch {
		case strings.HasPrefix(up, "SINCE"), strings.HasPrefix(up, "UNTIL"),
			strings.HasPrefix(up, "TIMESERIES"), strings.HasPrefix(up, "COMPARE WITH"):
			continue
		case strings.HasPrefix(up, "FACET"):
			faceted = true
		case strings.HasPrefix(up, "LIMIT"):
			continue // replaced below
		}
		kept = append(kept, p)
	}
	if faceted {
		kept = append(kept, "LIMIT MAX")
	}
	return fmt.Sprintf("%s SINCE %d UNTIL %d", strings.Join(kept, " "), from.UnixMilli(), to.UnixMilli()), faceted
}

// Kinds of value a column holds; each has its own tolerance.
const (
	kindCount      = "count"      // count, sum, uniqueCount
	kindRate       = "rate"       // rate(count(...), n)
	kindAverage    = "average"    // average, min, max, anything else numeric
	kindPercentile = "percentile" // percentile, median
	kindPercentage = "percentage" // percentage(): compared in absolute points
	kindApdex      = "apdex"
)

// kindOfExpr classifies one SELECT expression.
func kindOfExpr(e nrql.Expr) string {
	call, ok := e.(*nrql.Call)
	if !ok {
		return kindAverage
	}
	switch strings.ToLower(call.Name) {
	case "count", "sum", "uniquecount", "uniques":
		return kindCount
	case "rate":
		return kindRate
	case "percentile", "median":
		return kindPercentile
	case "percentage":
		return kindPercentage
	case "apdex":
		return kindApdex
	case "filter":
		if len(call.Args) > 0 {
			return kindOfExpr(call.Args[0])
		}
	}
	return kindAverage
}

// extremeOf returns "max" or "min" when the first SELECT item of q is that
// function (also inside filter()), else "". The Datadog series of an alert or an
// old-style widget query are the transformed values (100 - idle is already the
// CPU percent), so a New Relic max/min is the max/min of the points, whichever
// way the metric's own aggregator was swapped.
func extremeOf(q string) string {
	p, err := nrql.Parse(q)
	if err != nil || len(p.Select) == 0 {
		return ""
	}
	return extremeOfExpr(p.Select[0].Expr)
}

// extremeOfExpr is extremeOf for one SELECT expression.
func extremeOfExpr(e nrql.Expr) string {
	for {
		call, ok := e.(*nrql.Call)
		if !ok {
			return ""
		}
		switch name := strings.ToLower(call.Name); name {
		case "max", "min":
			return name
		case "filter":
			if len(call.Args) > 0 {
				e = call.Args[0]
				continue
			}
		}
		return ""
	}
}

// foldPoints folds the points of a Datadog series set into the one number that
// is compared with New Relic: the extreme for max()/min(), the mean otherwise.
func foldPoints(pts []float64, nrqlText string) float64 {
	switch extremeOf(nrqlText) {
	case "max":
		m := pts[0]
		for _, x := range pts[1:] {
			m = max(m, x)
		}
		return m
	case "min":
		m := pts[0]
		for _, x := range pts[1:] {
			m = min(m, x)
		}
		return m
	}
	return mean(pts)
}

// aggKind classifies the first SELECT item of an NRQL text (alert conditions).
func aggKind(q string) string {
	if p, err := nrql.Parse(q); err == nil && len(p.Select) > 0 {
		return kindOfExpr(p.Select[0].Expr)
	}
	if m := reSelectFn.FindStringSubmatch(q); m != nil {
		switch strings.ToLower(m[1]) {
		case "count", "sum", "uniquecount":
			return kindCount
		case "rate":
			return kindRate
		case "percentile", "median":
			return kindPercentile
		case "percentage":
			return kindPercentage
		}
	}
	return kindAverage
}

// rateUnitSeconds returns the per-unit seconds of the first rate(count(*), N unit)
// of q (0 when there is none).
func rateUnitSeconds(q string) float64 {
	p, err := nrql.Parse(q)
	if err != nil || len(p.Select) == 0 {
		return 0
	}
	call, ok := p.Select[0].Expr.(*nrql.Call)
	if !ok || !strings.EqualFold(call.Name, "rate") || len(call.Args) != 2 {
		return 0
	}
	if d, ok := call.Args[1].(*nrql.DurationLit); ok {
		if std, ok := d.Duration.Std(); ok {
			return std.Seconds()
		}
	}
	return 0
}

// nrCol is one value column of the New Relic result.
type nrCol struct {
	Key   string   // result key of the SELECT item ("c0", "c1", ...)
	Rank  *float64 // percentile rank inside a nested value, nil otherwise
	Label string   // alias or short text shown to the user
	Auto  bool     // Label was derived (no alias): the Datadog alias may name it better
	Kind  string
	Expr  string // NRQL text of the SELECT item
	Err   bool   // the column counts or rates errors (error definitions differ between the platforms)
	// Extreme is "max" or "min" when the column is that function (also inside filter()).
	Extreme string
}

// nrPlan is one New Relic query ready to run, with the shape of its result.
type nrPlan struct {
	Text   string
	Facets []string // attribute names of the facets that stay in the query, in order
	Cols   []nrCol
}

// planNR rewrites one widget NRQL into a single-window query: fixed SINCE/UNTIL,
// no TIMESERIES / COMPARE WITH / ORDER BY / OFFSET, LIMIT MAX on a faceted query,
// every SELECT item aliased c0, c1, ... so the columns can be read back in SELECT
// order, and the facets listed in drop removed. allFacets lists every original
// FACET attribute (including the dropped ones), in order.
func planNR(src string, from, to time.Time, drop map[int]bool) (plan *nrPlan, allFacets []string, err error) {
	q, perr := nrql.Parse(src)
	if perr != nil {
		return nil, nil, fmt.Errorf("NRQL not parsed: %v", perr)
	}
	if q.FromSubquery != nil || len(q.Joins) > 0 {
		return nil, nil, fmt.Errorf("FROM (subquery) / JOIN is not compared")
	}
	for _, f := range q.Facet {
		id, ok := f.Expr.(*nrql.Ident)
		if !ok {
			return nil, nil, fmt.Errorf("FACET %s is not a plain attribute", nrql.ExprString(f.Expr))
		}
		allFacets = append(allFacets, id.Name)
	}
	plan = &nrPlan{}
	ctxErr := mentionsError(strings.Join(q.From, " "))
	if q.Where != nil {
		ctxErr = ctxErr || mentionsError(nrql.ExprString(q.Where))
	}
	cp := *q
	cp.Select = make([]nrql.SelectItem, len(q.Select))
	for i, it := range q.Select {
		key := fmt.Sprintf("c%d", i)
		cp.Select[i] = nrql.SelectItem{Expr: it.Expr, Alias: key}
		for _, c := range columnsOf(it, key) {
			c.Err = c.Err || ctxErr
			plan.Cols = append(plan.Cols, c)
		}
	}
	cp.Facet = nil
	for i, f := range q.Facet {
		if drop[i] {
			continue
		}
		cp.Facet = append(cp.Facet, f)
		plan.Facets = append(plan.Facets, allFacets[i])
	}
	cp.Timeseries, cp.CompareWith, cp.OrderBy, cp.Offset = nil, nil, nil, nil
	cp.Limit = nil
	if len(cp.Facet) > 0 {
		cp.Limit = &nrql.Limit{Max: true}
	}
	cp.Since = &nrql.TimeSpec{Kind: nrql.TimeEpoch, Text: strconv.FormatInt(from.UnixMilli(), 10)}
	cp.Until = &nrql.TimeSpec{Kind: nrql.TimeEpoch, Text: strconv.FormatInt(to.UnixMilli(), 10)}
	plan.Text = cp.String()
	return plan, allFacets, nil
}

// columnsOf lists the value columns one SELECT item produces: one per percentile
// rank, one otherwise.
func columnsOf(it nrql.SelectItem, key string) []nrCol {
	text := nrql.ExprString(it.Expr)
	kind := kindOfExpr(it.Expr)
	label := it.Alias
	if call, ok := it.Expr.(*nrql.Call); ok && strings.EqualFold(call.Name, "percentile") && len(call.Args) >= 2 {
		var out []nrCol
		for _, a := range call.Args[1:] {
			n, ok := a.(*nrql.Number)
			if !ok {
				out = nil
				break
			}
			r := n.Float()
			l := "p" + n.Text
			if label != "" {
				l = label + " " + l
			}
			out = append(out, nrCol{Key: key, Rank: &r, Label: l, Kind: kind, Expr: text, Err: mentionsError(text)})
		}
		if out != nil {
			return out
		}
	}
	auto := label == ""
	if auto {
		label = labelOf(it.Expr, 0)
	}
	return []nrCol{{Key: key, Label: label, Auto: auto, Kind: kind, Expr: text, Err: mentionsError(text), Extreme: extremeOfExpr(it.Expr)}}
}

// mentionsError reports whether NRQL text is about errors: an error attribute or
// event, an HTTP status condition.
func mentionsError(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "error") || strings.Contains(s, "statuscode") || strings.Contains(s, "status_code")
}

// labelOf is a short name for a SELECT item without an alias:
// rate(count(apm.service.transaction.duration), 1 minute) becomes
// "rate(count(duration))".
func labelOf(e nrql.Expr, depth int) string {
	switch x := e.(type) {
	case *nrql.Star:
		return "*"
	case *nrql.Ident:
		parts := strings.Split(x.Name, ".")
		if len(parts) > 2 {
			parts = parts[len(parts)-2:]
		}
		return strings.Join(parts, ".")
	case *nrql.Call:
		name := strings.ToLower(x.Name)
		if name == "percentage" || len(x.Args) == 0 || depth > 2 {
			return name
		}
		if name == "filter" {
			return labelOf(x.Args[0], depth+1)
		}
		return name + "(" + labelOf(x.Args[0], depth+1) + ")"
	}
	s := strings.Join(strings.Fields(nrql.ExprString(e)), " ")
	if len(s) > 32 {
		s = s[:29] + "..."
	}
	return s
}

// nrRow is one result row: the facet values (in plan.Facets order) and one cell
// per plan column (nil for null / missing).
type nrRow struct {
	Facets []string
	Cells  []*float64
}

// parseNRRows reads the result rows of a plan. A multi-facet row carries
// "facet": [a, b]; a single facet is a plain string; no FACET has no key.
func parseNRRows(rows []map[string]any, p *nrPlan) []nrRow {
	var out []nrRow
	for _, row := range rows {
		r := nrRow{}
		if len(p.Facets) > 0 {
			switch f := row["facet"].(type) {
			case string:
				r.Facets = []string{f}
			case []any:
				for _, v := range f {
					r.Facets = append(r.Facets, scalarText(v))
				}
			default:
				continue
			}
			if len(r.Facets) != len(p.Facets) {
				continue
			}
		}
		for _, c := range p.Cols {
			r.Cells = append(r.Cells, cellValue(row[c.Key], c))
		}
		out = append(out, r)
	}
	return out
}

func scalarText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

// cellValue extracts the number of one column from a result value: a plain
// number, or a nested object (percentiles by rank, apdex with its score).
func cellValue(v any, c nrCol) *float64 {
	switch x := v.(type) {
	case float64:
		return &x
	case map[string]any:
		if c.Rank != nil {
			for k, iv := range x {
				if rk, err := strconv.ParseFloat(k, 64); err == nil && math.Abs(rk-*c.Rank) < 1e-9 {
					if f, ok := iv.(float64); ok {
						return &f
					}
				}
			}
			return nil
		}
		if f, ok := x["score"].(float64); ok {
			return &f
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if f, ok := x[k].(float64); ok {
				return &f
			}
		}
	}
	return nil
}

// nrValue picks the first number of the first row (alert conditions). Percentile
// results are nested ({"percentile.duration":{"95":0.4}}); the first number
// inside is used.
func nrValue(rows []map[string]any) (float64, bool) {
	if len(rows) == 0 {
		return 0, false
	}
	keys := make([]string, 0, len(rows[0]))
	for k := range rows[0] {
		switch k {
		case "facet", "beginTimeSeconds", "endTimeSeconds", "timestamp":
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := rows[0][k].(type) {
		case float64:
			return v, true
		case map[string]any:
			if f, ok := v["score"].(float64); ok { // apdex() returns {score, s, t, f}
				return f, true
			}
			inner := make([]string, 0, len(v))
			for ik := range v {
				inner = append(inner, ik)
			}
			sort.Strings(inner)
			for _, ik := range inner {
				if f, ok := v[ik].(float64); ok {
					return f, true
				}
			}
		}
	}
	return 0, false
}
