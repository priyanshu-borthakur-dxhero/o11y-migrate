package datadog

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
)

// This file turns the NRQL of one widget into Datadog formula-request queries.
// It reuses builder.standard (the alert path) for every aggregation, so a
// widget and a monitor over the same NRQL cannot disagree: one NRQL SELECT item
// becomes one single-select, compare-free query that standard() understands,
// and the resulting signal is rendered as a dashboard query instead of a
// monitor query.

// wquery is one named Datadog query of a widget request.
type wquery struct {
	Name string

	// metrics data source
	Metric       string
	Aggregator   string // scalar time aggregation: sum|avg|min|max|last
	RollupMethod string // sum|avg|min|max for TIMESERIES <n> rollups

	// Percentile marks a pNN:<trace metric> query (a Datadog distribution
	// metric); query_table widgets give it the scalar "percentile" aggregator.
	Percentile bool

	// events data source (logs, rum)
	Events *eventQuery
}

type eventQuery struct {
	Source  string // logs | rum
	Search  string
	Agg     string
	Metric  string
	GroupBy []string
	Index   string
}

// series is one Datadog formula: a New Relic SELECT item (or one percentile of
// several) as an expression over the query names.
type series struct {
	Formula string
	Alias   string
	Label   string // NRQL text of the SELECT item, the fallback name
}

// wctx is the per-widget translation state.
type wctx struct {
	b    *builder
	cat  *mapping.Catalog
	vars []string // sentinel index -> New Relic variable name

	queries []wquery
	series  []series
	starts  []int // per SELECT item: index of its first series

	// latest is set when an expression uses latest(); percentile when a
	// percentile query was added (both matter for scalar widgets).
	latest     bool
	percentile bool

	// plainAverage makes average() of a trace distribution a plain avg: query
	// instead of the weighted mean (histogram heatmaps read the metric itself).
	plainAverage bool

	// varPrefix maps a New Relic variable name to the Datadog tag prefix of
	// its template variable.
	varPrefix map[string]string
	// varDD maps a New Relic variable name to the Datadog template variable
	// name (differs only when the name had to be sanitized).
	varDD map[string]string
}

func newWctx(cat *mapping.Catalog) *wctx {
	b := &builder{cat: cat}
	b.res = Result{Status: StatusAuto, Reasons: []string{}}
	return &wctx{b: b, cat: cat}
}

const sentinelPrefix = "zzo11yvar"

func (c *wctx) sentinel(name string) string {
	for i, v := range c.vars {
		if v == name {
			return fmt.Sprintf("%s%dzz", sentinelPrefix, i)
		}
	}
	c.vars = append(c.vars, name)
	return fmt.Sprintf("%s%dzz", sentinelPrefix, len(c.vars)-1)
}

var sentinelRe = regexp.MustCompile(sentinelPrefix + `(\d+)zz`)

// restoreText replaces sentinels in a New Relic-facing text with {{name}}.
func (c *wctx) restoreText(s string) string {
	return sentinelRe.ReplaceAllStringFunc(s, func(m string) string {
		i, _ := strconv.Atoi(sentinelRe.FindStringSubmatch(m)[1])
		if i < len(c.vars) {
			return "{{" + c.vars[i] + "}}"
		}
		return m
	})
}

// mapExpr rebuilds e bottom-up, applying f to every node.
func mapExpr(e nrql.Expr, f func(nrql.Expr) nrql.Expr) nrql.Expr {
	switch x := e.(type) {
	case nil:
		return nil
	case *nrql.Unary:
		return f(&nrql.Unary{Op: x.Op, X: mapExpr(x.X, f)})
	case *nrql.Binary:
		return f(&nrql.Binary{Op: x.Op, Left: mapExpr(x.Left, f), Right: mapExpr(x.Right, f)})
	case *nrql.Comparison:
		return f(&nrql.Comparison{Op: x.Op, Left: mapExpr(x.Left, f), Right: mapExpr(x.Right, f)})
	case *nrql.Logical:
		ops := make([]nrql.Expr, len(x.Operands))
		for i, o := range x.Operands {
			ops[i] = mapExpr(o, f)
		}
		return f(&nrql.Logical{Op: x.Op, Operands: ops})
	case *nrql.Not:
		return f(&nrql.Not{X: mapExpr(x.X, f)})
	case *nrql.In:
		vals := make([]nrql.Expr, len(x.Values))
		for i, v := range x.Values {
			vals[i] = mapExpr(v, f)
		}
		return f(&nrql.In{X: mapExpr(x.X, f), Not: x.Not, Values: vals, Subquery: x.Subquery})
	case *nrql.Is:
		return f(&nrql.Is{X: mapExpr(x.X, f), Not: x.Not, Value: x.Value})
	case *nrql.Call:
		args := make([]nrql.Expr, len(x.Args))
		for i, a := range x.Args {
			args[i] = mapExpr(a, f)
		}
		return f(&nrql.Call{Name: x.Name, Args: args})
	case *nrql.WhereArg:
		return f(&nrql.WhereArg{Cond: mapExpr(x.Cond, f), Alias: x.Alias})
	case *nrql.NamedArg:
		return f(&nrql.NamedArg{Name: x.Name, Value: mapExpr(x.Value, f)})
	}
	return f(e)
}

// substitute replaces {{variables}} with sentinel strings the standard
// builders accept as literals. "x IN ({{v}})" becomes "x = {{v}}" so the
// Datadog template variable expands as a single tag filter.
func (c *wctx) substitute(q *nrql.Query) *nrql.Query {
	f := func(e nrql.Expr) nrql.Expr {
		switch x := e.(type) {
		case *nrql.Variable:
			return &nrql.String{Value: c.sentinel(x.Name)}
		case *nrql.In:
			if len(x.Values) == 1 && x.Subquery == nil {
				if s, ok := x.Values[0].(*nrql.String); ok && strings.HasPrefix(s.Value, sentinelPrefix) {
					op := "="
					if x.Not {
						op = "!="
					}
					return &nrql.Comparison{Op: op, Left: x.X, Right: s}
				}
			}
		}
		return e
	}
	cp := *q
	cp.Where = mapExpr(q.Where, f)
	cp.Select = make([]nrql.SelectItem, len(q.Select))
	for i, it := range q.Select {
		cp.Select[i] = nrql.SelectItem{Expr: mapExpr(it.Expr, f), Alias: it.Alias}
	}
	cp.Facet = make([]nrql.FacetItem, len(q.Facet))
	for i, it := range q.Facet {
		cp.Facet[i] = nrql.FacetItem{Expr: mapExpr(it.Expr, f), Alias: it.Alias}
	}
	return &cp
}

// variableNames lists the {{variables}} an NRQL string references.
var varRefRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\-]+)\s*\}\}`)

func variableRefs(nrqlText string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range varRefRe.FindAllStringSubmatch(nrqlText, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func and(a, b nrql.Expr) nrql.Expr {
	if a == nil {
		return b
	}
	var ops []nrql.Expr
	ops = append(ops, flattenAnd(a)...)
	ops = append(ops, flattenAnd(b)...)
	return &nrql.Logical{Op: "AND", Operands: ops}
}

// compileSelects translates every SELECT item of q. starts[i] is the index of
// the first series of item i.
func (c *wctx) compileSelects(q *nrql.Query) (starts []int, err error) {
	if q.FromSubquery != nil || len(q.Joins) > 0 {
		return nil, cannotFor(BlockerNRQLClause, "FROM subquery / JOIN", "FROM (subquery) / JOIN has no standard dashboard query form")
	}
	if len(q.From) != 1 {
		return nil, cannotFor(BlockerNRQLClause, "several event types in FROM", "querying several event types (%s) at once", strings.Join(q.From, ", "))
	}
	for _, it := range q.Select {
		starts = append(starts, len(c.series))
		ss, err := c.compileItem(q, it)
		if err != nil {
			return nil, err
		}
		for i := range ss {
			ss[i].Label = nrql.ExprString(it.Expr)
		}
		c.series = append(c.series, ss...)
	}
	return starts, nil
}

func (c *wctx) compileItem(q *nrql.Query, it nrql.SelectItem) ([]series, error) {
	switch e := it.Expr.(type) {
	case *nrql.Call:
		return c.compileCall(q, e, it.Alias)
	case *nrql.Binary:
		f, err := c.compileValue(q, e)
		if err != nil {
			return nil, err
		}
		return []series{{Formula: f, Alias: it.Alias}}, nil
	}
	return nil, cannotFor(BlockerNRQLClause, "SELECT is not a single aggregation function", "SELECT %s is not an aggregation function", nrql.ExprString(it.Expr))
}

func (c *wctx) compileValue(q *nrql.Query, e nrql.Expr) (string, error) {
	switch x := e.(type) {
	case *nrql.Number:
		return fmtNum(x.Float()), nil
	case *nrql.Binary:
		if x.Op == "%" {
			return "", cannot("the %% operator has no Datadog formula equivalent")
		}
		l, err := c.compileValue(q, x.Left)
		if err != nil {
			return "", err
		}
		r, err := c.compileValue(q, x.Right)
		if err != nil {
			return "", err
		}
		return "(" + l + " " + x.Op + " " + r + ")", nil
	case *nrql.Call:
		ss, err := c.compileCall(q, x, "")
		if err != nil {
			return "", err
		}
		if len(ss) != 1 {
			return "", cannot("%s() returns several values and cannot be used inside an expression", x.Name)
		}
		return ss[0].Formula, nil
	}
	return "", cannot("expression %s has no Datadog formula equivalent", nrql.ExprString(e))
}

func (c *wctx) compileCall(q *nrql.Query, call *nrql.Call, alias string) ([]series, error) {
	switch {
	case strings.EqualFold(call.Name, "percentage"):
		f, err := c.percentage(q, call)
		if err != nil {
			return nil, err
		}
		return []series{{Formula: f, Alias: alias}}, nil
	case strings.EqualFold(call.Name, "percentile") && len(call.Args) > 2:
		var out []series
		for _, a := range call.Args[1:] {
			n, ok := a.(*nrql.Number)
			if !ok {
				return nil, cannot("percentile rank %s is not a number", nrql.ExprString(a))
			}
			one := &nrql.Call{Name: call.Name, Args: []nrql.Expr{call.Args[0], n}}
			ss, err := c.single(q, one)
			if err != nil {
				return nil, err
			}
			label := "p" + n.Text
			if alias != "" {
				label = alias + " " + label
			}
			ss[0].Alias = label
			out = append(out, ss...)
		}
		return out, nil
	case strings.EqualFold(call.Name, "latest"):
		return c.latestCall(q, call, alias)
	}
	ss, err := c.single(q, call)
	if err != nil {
		return nil, err
	}
	ss[0].Alias = alias
	return ss, nil
}

// latestCall maps latest(x) to the average query read with the "last" time
// aggregation (exact for scalar widgets, an approximation per bucket for
// timeseries).
func (c *wctx) latestCall(q *nrql.Query, call *nrql.Call, alias string) ([]series, error) {
	if len(call.Args) != 1 {
		return nil, cannot("latest() needs one argument")
	}
	if _, ok := call.Args[0].(*nrql.Ident); !ok {
		return nil, cannot("latest(%s) is not a plain attribute", nrql.ExprString(call.Args[0]))
	}
	avg := &nrql.Call{Name: "average", Args: call.Args}
	ss, err := c.single(q, avg)
	if err != nil {
		var cm *cannotMap
		if errors.As(err, &cm) {
			return nil, cannot("latest(%s): %s", nrql.ExprString(call.Args[0]), cm.why)
		}
		return nil, err
	}
	ss[0].Alias = alias
	c.latest = true
	c.markLatest(ss[0].Formula)
	return ss, nil
}

func (c *wctx) markLatest(formula string) {
	refs := map[string]bool{}
	for _, r := range queryRefRe.FindAllString(formula, -1) {
		refs[r] = true
	}
	for i := range c.queries {
		if refs[c.queries[i].Name] && c.queries[i].Metric != "" {
			c.queries[i].Aggregator = "last"
		}
	}
}

// percentage(count(*), WHERE cond) = 100 * count(WHERE where AND cond) / count(WHERE where).
func (c *wctx) percentage(q *nrql.Query, call *nrql.Call) (string, error) {
	if len(call.Args) != 2 || !isCountStar(call.Args[0]) {
		return "", cannot("only percentage(count(*), WHERE ...) is supported")
	}
	wa, ok := call.Args[1].(*nrql.WhereArg)
	if !ok {
		return "", cannot("percentage() needs a WHERE condition")
	}
	// Span client calls: the error condition becomes "error IS true" on the
	// HttpClientCall event, then the generic path below does the rest.
	if nq, nc, isClient, err := c.b.clientSpanPercentage(q, call); err != nil {
		return "", err
	} else if isClient {
		q, wa = nq, nc.(*nrql.Call).Args[1].(*nrql.WhereArg)
	}
	count := &nrql.Call{Name: "count", Args: []nrql.Expr{&nrql.Star{}}}
	numQ := *q
	numQ.Where = and(q.Where, wa.Cond)
	num, err := c.single(&numQ, count)
	if err != nil {
		return "", err
	}
	den, err := c.single(q, count)
	if err != nil {
		return "", err
	}
	return "(" + num[0].Formula + " / " + den[0].Formula + " * 100)", nil
}

// single runs the alert-path builder for one aggregation and registers the
// resulting query.
func (c *wctx) single(q *nrql.Query, call *nrql.Call) ([]series, error) {
	if sig, ok, err := c.infraUnique(q, call); ok || err != nil {
		if err != nil {
			return nil, err
		}
		return []series{{Formula: sig}}, nil
	}
	qq := *q
	qq.Select = []nrql.SelectItem{{Expr: call}}
	qq.CompareWith = nil
	sig, err := c.b.standard(&qq)
	if err != nil {
		return nil, err
	}
	return []series{{Formula: c.addSignal(sig)}}, nil
}

// infraUnique handles uniqueCount(<tag attribute>) over infrastructure samples
// (hostname of a host sample, podName of a container sample): the number of
// groups of the tag that report a metric every entity of the table has. The
// metric is the event's unique_metric (container.cpu.usage), else its
// heartbeat_metric (the Agent heartbeat). The query is grouped by the tag and
// count_not_null counts its series. An event with entity_attribute /
// entity_count_metric counts that attribute with entityCount instead (exact, and
// it works with a FACET).
func (c *wctx) infraUnique(q *nrql.Query, call *nrql.Call) (string, bool, error) {
	if !strings.EqualFold(call.Name, "uniqueCount") && !strings.EqualFold(call.Name, "uniques") {
		return "", false, nil
	}
	if len(q.From) != 1 || len(call.Args) != 1 {
		return "", false, nil
	}
	ev, ok := c.cat.Event(q.From[0])
	if !ok || ev.Kind != mapping.KindInfra {
		return "", false, nil
	}
	id, ok := call.Args[0].(*nrql.Ident)
	if !ok {
		return "", false, nil
	}
	if ev.EntityCountMetric != "" && strings.EqualFold(id.Name, ev.EntityAttribute) {
		return c.entityCount(q, call, ev)
	}
	presence, what, seen := ev.UniqueMetric, "", ""
	if presence == "" {
		presence, what, seen = ev.HeartbeatMetric, "the Agent heartbeat ", "hosts"
	}
	if presence == "" {
		return "", false, nil
	}
	tag, err := c.b.metricTag(ev, id.Name)
	if err != nil {
		return "", true, err
	}
	if len(q.Facet) > 0 {
		// The query is grouped by the counted tag, so a FACET would have no group
		// of its own: count_not_null would still count every group of the tag.
		return "", true, cannot("%s(%s) of %s with FACET has no Datadog formula form (count_not_null counts every %s series, not one count per facet value)", call.Name, id.Name, ev.Name, tag)
	}
	terms, _, err := c.b.scopeTerms(q.Where, ev)
	if err != nil {
		return "", true, err
	}
	name := fmt.Sprintf("query%d", len(c.queries)+1)
	c.queries = append(c.queries, wquery{
		Name:       name,
		Metric:     fmt.Sprintf("avg:%s%s by {%s}", presence, renderScope(terms), tag),
		Aggregator: "avg", RollupMethod: "avg",
	})
	if seen == "" {
		seen = tag + " groups"
	}
	c.b.warn("%s(%s) of %s is computed as the number of %s groups reporting %s%s (count_not_null); it counts %s seen, not distinct values of a New Relic attribute", call.Name, id.Name, ev.Name, tag, what, presence, seen)
	return "count_not_null(" + name + ")", true, nil
}

// entityCount handles uniqueCount(<entity_attribute>) of an event whose
// entity_count_metric reports 1 per entity (kubernetes_state.pod.status_phase: 1
// per pod): sum:<metric>{scope} by {FACET tags} is the number of entities per
// facet value, so unlike the count_not_null form it works with a FACET. Several
// samples of one entity in the window count once because the sum is taken across
// series at each point and the window keeps the maximum.
func (c *wctx) entityCount(q *nrql.Query, call *nrql.Call, ev *mapping.Event) (string, bool, error) {
	terms, errFlag, err := c.b.scopeTerms(q.Where, ev)
	if err != nil {
		return "", true, err
	}
	if errFlag {
		return "", true, cannot("error IS true on %s data", ev.Kind)
	}
	group, err := c.b.facetTags(q, ev)
	if err != nil {
		return "", true, err
	}
	name := c.nextQueryName()
	c.queries = append(c.queries, wquery{
		Name:       name,
		Metric:     fmt.Sprintf("sum:%s%s%s", ev.EntityCountMetric, renderScope(terms), groupSuffix(group)),
		Aggregator: "max", RollupMethod: "max",
	})
	c.b.note("%s(%s) of %s is the sum of %s, which reports 1 per entity, read with the maximum over the window; an entity that came and went inside the window is not counted separately", call.Name, ev.EntityAttribute, ev.Name, ev.EntityCountMetric)
	return name, true, nil
}

var scaleNoteRe = regexp.MustCompile(`thresholds are divided by (\S+)`)

// addSignal registers the query of a standard signal and returns the formula
// that reproduces the New Relic value (in New Relic units).
func (c *wctx) addSignal(sig *signal) string {
	formula := ""
	switch sig.monType {
	case "log alert", "rum alert":
		name := c.nextQueryName()
		wq := wquery{Name: name}
		ev := &eventQuery{Source: sig.source, Search: sig.search, Index: sig.index, GroupBy: sig.groupBy}
		parts := strings.Split(sig.rollup, ", ")
		for i := range parts {
			if u, err := strconv.Unquote(parts[i]); err == nil {
				parts[i] = u
			}
		}
		ev.Agg = parts[0]
		if len(parts) > 1 {
			ev.Metric = parts[1]
		}
		wq.Events = ev
		c.queries = append(c.queries, wq)
		formula = name
	default:
		if sig.weightedSum != "" && !c.plainAverage {
			return c.addWeightedMean(sig)
		}
		// A signal has one metric query, or several when the attribute is an
		// arithmetic of metrics; each gets the same aggregator and rollup method.
		operands := sig.operands
		if len(operands) == 0 {
			operands = []operand{{name: "m", query: sig.body}}
		}
		names := map[string]string{}
		for _, o := range operands {
			wq := wquery{Name: c.nextQueryName(), Metric: o.query}
			switch sig.timeAgg {
			case "sum":
				wq.Aggregator, wq.RollupMethod = "sum", "sum"
			case "min", "max":
				// The aggregator and rollup act on the metric before the formula's
				// transform: a decreasing transform swaps them.
				ext := sig.timeAgg
				if sig.decreasing {
					ext = flipExtreme(ext)
				}
				wq.Aggregator, wq.RollupMethod = ext, ext
			default: // avg, percentile
				wq.Aggregator, wq.RollupMethod = "avg", "avg"
			}
			if sig.timeAgg == "percentile" {
				c.percentile = true
				wq.Percentile = true
			}
			c.queries = append(c.queries, wq)
			names[o.name] = wq.Name
		}
		formula = names[operands[0].name]
		if sig.exprTmpl != "" {
			formula = "(" + sig.expand(func(o operand) string { return names[o.name] }) + ")"
		}
	}
	if sig.conv != nil {
		if f := sig.conv(1); f > 0 && f != 1 {
			if f > 1 {
				formula = fmt.Sprintf("(%s / %s)", formula, fmtNum(f))
			} else {
				formula = fmt.Sprintf("(%s * %s)", formula, fmtNum(1/f))
			}
		}
	}
	if sig.heartbeat {
		c.b.warn("count(*) of a host sample table is shown as the Agent heartbeat (datadog.agent.running), which is 1 per reporting host, not a count of samples")
	}
	for i, r := range c.b.res.Reasons {
		if scaleNoteRe.MatchString(r) {
			c.b.res.Reasons[i] = scaleNoteRe.ReplaceAllString(r, "the dashboard formula multiplies the per-second value by $1 so it reads per minute like New Relic")
		}
	}
	return formula
}

// nextQueryName names the next query of the widget (query1, query2, ...).
func (c *wctx) nextQueryName() string { return fmt.Sprintf("query%d", len(c.queries)+1) }

// addWeightedMean registers the two queries of a request-weighted mean (sum of
// the durations, number of calls) and returns the formula that divides them.
// Both are summed over the window (scalar widgets) or the rollup interval
// (timeseries), so every point is sum / hits of that period.
func (c *wctx) addWeightedMean(sig *signal) string {
	sum := fmt.Sprintf("query%d", len(c.queries)+1)
	hits := fmt.Sprintf("query%d", len(c.queries)+2)
	c.queries = append(c.queries,
		wquery{Name: sum, Metric: sig.weightedSum, Aggregator: "sum", RollupMethod: "sum"},
		wquery{Name: hits, Metric: sig.weightedHits, Aggregator: "sum", RollupMethod: "sum"})
	c.b.note("average(duration) is the request-weighted mean, as in New Relic: the sum of the durations divided by the number of calls (formula %s / %s); an avg: query would average the per-interval averages instead", sum, hits)
	return "(" + sum + " / " + hits + ")"
}

// ---- rendering ---------------------------------------------------------------

// renderQueries renders the queries of the widget. interval is the TIMESERIES
// bucket (nil for AUTO or scalar widgets); limit is the FACET limit applied to
// event group-bys; sortAgg orders them. scalar adds the time aggregator.
func (c *wctx) renderQueries(interval *nrql.Duration, scalar bool, limit *int) []map[string]any {
	out := make([]map[string]any, 0, len(c.queries))
	var secs int64
	if interval != nil {
		if d, ok := interval.Std(); ok && d > 0 {
			secs = int64(d.Seconds())
		} else if interval != nil {
			c.b.warn("TIMESERIES %s has no fixed length; Datadog's automatic rollup is used", nrql.ExprString(&nrql.DurationLit{Duration: *interval}))
		}
	}
	for _, q := range c.queries {
		m := map[string]any{"name": q.Name}
		if q.Events == nil {
			query := q.Metric
			if secs > 0 && !scalar {
				query += fmt.Sprintf(".rollup(%s, %d)", q.RollupMethod, secs)
			}
			m["data_source"] = "metrics"
			m["query"] = c.fix(query)
			if scalar && q.Aggregator != "" {
				m["aggregator"] = q.Aggregator
			}
			out = append(out, m)
			continue
		}
		e := q.Events
		m["data_source"] = e.Source
		m["search"] = map[string]any{"query": c.fix(e.Search)}
		comp := map[string]any{"aggregation": e.Agg}
		if e.Metric != "" {
			comp["metric"] = e.Metric
		}
		if secs > 0 && !scalar {
			comp["interval"] = secs * 1000
		}
		m["compute"] = comp
		if e.Source == "logs" && e.Index != "" {
			m["indexes"] = []string{e.Index}
		}
		if len(e.GroupBy) > 0 {
			var gb []map[string]any
			for _, f := range e.GroupBy {
				g := map[string]any{"facet": f}
				sort := map[string]any{"aggregation": e.Agg, "order": "desc"}
				if e.Metric != "" {
					sort["metric"] = e.Metric
				}
				g["sort"] = sort
				if limit != nil {
					g["limit"] = *limit
				}
				gb = append(gb, g)
			}
			m["group_by"] = gb
		}
		out = append(out, m)
	}
	return out
}

// fix turns variable sentinels into Datadog template-variable references.
// Variables are rewritten by the dashboard translator (it knows each
// variable's tag); anything left over uses the ".value" form.
func (c *wctx) fix(s string) string {
	for i, nr := range c.vars {
		name := nr
		if d, ok := c.varDD[nr]; ok {
			name = d
		}
		sent := fmt.Sprintf("%s%dzz", sentinelPrefix, i)
		if p := c.varPrefix[nr]; p != "" {
			s = strings.ReplaceAll(s, p+":"+sent, "$"+name)
		}
		if strings.Contains(s, sent) {
			c.b.warn("template variable {{%s}} is used where its Datadog prefix %q does not match the filtered tag, so the %s.value form is used; check the filter", nr, c.varPrefix[nr], "$"+name)
			s = strings.ReplaceAll(s, sent, "$"+name+".value")
		}
	}
	return s
}

// shiftFormula wraps every query reference of f with a time shift.
var queryRefRe = regexp.MustCompile(`query\d+`)

func (c *wctx) shiftFormula(f string, d nrql.Duration) (string, bool) {
	std, ok := d.Std()
	var wrap func(string) string
	switch {
	case d.Unit == "month" && d.Value == float64(int(d.Value)):
		n := int(d.Value)
		wrap = func(q string) string { return fmt.Sprintf(`calendar_shift(%s, "-%dmo", "UTC")`, q, n) }
	case ok && std == 3600*1e9:
		wrap = func(q string) string { return "hour_before(" + q + ")" }
	case ok && std%(24*3600*1e9) == 0 && std > 0:
		n := int64(std / (24 * 3600 * 1e9))
		wrap = func(q string) string { return fmt.Sprintf(`calendar_shift(%s, "-%dd", "UTC")`, q, n) }
	case ok && std > 0:
		secs := int64(std.Seconds())
		c.b.warn("COMPARE WITH %s uses timeshift(query, -%d), which is not one of the documented calendar_shift/hour_before forms; check the widget renders", nrql.ExprString(&nrql.DurationLit{Duration: d}), secs)
		wrap = func(q string) string { return fmt.Sprintf("timeshift(%s, -%d)", q, secs) }
	default:
		return "", false
	}
	return queryRefRe.ReplaceAllStringFunc(f, wrap), true
}

// ---- time --------------------------------------------------------------------

var durationSeconds = map[string]int64{
	"second": 1, "minute": 60, "hour": 3600, "day": 86400, "week": 7 * 86400,
}

// agoSeconds sums a "N units ago" spec. ok is false for calendar units.
func agoSeconds(ts *nrql.TimeSpec) (int64, bool) {
	if ts == nil || ts.Kind != nrql.TimeAgo {
		return 0, false
	}
	var total float64
	for _, d := range ts.Ago {
		if d.Unit == "millisecond" {
			total += d.Value / 1000
			continue
		}
		s, ok := durationSeconds[d.Unit]
		if !ok {
			return 0, false
		}
		total += d.Value * float64(s)
	}
	return int64(total + 0.5), true
}

// liveSpan converts SINCE "N units ago" to a Datadog live span.
func liveSpan(ts *nrql.TimeSpec) (map[string]any, bool) {
	if ts == nil || ts.Kind != nrql.TimeAgo || len(ts.Ago) == 0 {
		return nil, false
	}
	if secs, ok := agoSeconds(ts); ok && secs > 0 {
		switch {
		case secs%(7*86400) == 0:
			return map[string]any{"type": "live", "unit": "week", "value": secs / (7 * 86400)}, true
		case secs%86400 == 0:
			return map[string]any{"type": "live", "unit": "day", "value": secs / 86400}, true
		case secs%3600 == 0:
			return map[string]any{"type": "live", "unit": "hour", "value": secs / 3600}, true
		default:
			return map[string]any{"type": "live", "unit": "minute", "value": (secs + 59) / 60}, true
		}
	}
	if len(ts.Ago) == 1 {
		d := ts.Ago[0]
		months := d.Value
		switch d.Unit {
		case "month":
		case "quarter":
			months *= 3
		case "year":
			months *= 12
		default:
			return nil, false
		}
		if months == float64(int(months)) && months > 0 {
			return map[string]any{"type": "live", "unit": "month", "value": int(months)}, true
		}
	}
	return nil, false
}

// ---- DDSQL -------------------------------------------------------------------

// ddsqlDraft drafts DDSQL for the original query q (variables are not
// supported: DDSQL has no dashboard template variables).
func (c *wctx) ddsqlDraft(q *nrql.Query, text string) (string, error) {
	if len(variableRefs(text)) > 0 {
		return "", errors.New("the query uses dashboard template variables, which DDSQL drafts cannot reference")
	}
	g := &sqlGen{b: c.b, cols: map[string]*ddCol{}}
	qq := *q
	if qq.CompareWith != nil {
		qq.CompareWith = nil
		c.b.warn("COMPARE WITH was dropped from the DDSQL draft")
	}
	sql, err := g.query(&qq)
	if err != nil {
		return "", err
	}
	return sql, nil
}

// widgetTitleOrID labels a widget in drafts.
func widgetTitleOrID(w model.Widget) string {
	if strings.TrimSpace(w.Title) != "" {
		return w.Title
	}
	return "widget " + w.ID
}
