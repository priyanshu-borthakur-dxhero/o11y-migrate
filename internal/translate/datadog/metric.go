package datadog

import (
	"fmt"
	"regexp"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/nrql"
)

// standard translates the query to a standard Datadog monitor signal, or
// returns a *cannotMap error when there is no such form.
func (b *builder) standard(q *nrql.Query) (*signal, error) {
	switch {
	case q.FromSubquery != nil:
		return nil, cannotFor(BlockerNRQLClause, "FROM subquery", "FROM (subquery) has no standard monitor equivalent")
	case len(q.Joins) > 0:
		return nil, cannotFor(BlockerNRQLClause, "JOIN", "JOIN has no standard monitor equivalent")
	case len(q.From) != 1:
		return nil, cannotFor(BlockerNRQLClause, "several event types in FROM", "querying several event types (%s) at once", strings.Join(q.From, ", "))
	case q.CompareWith != nil:
		return nil, cannotFor(BlockerNRQLClause, "COMPARE WITH", "COMPARE WITH has no standard monitor equivalent")
	case len(q.Select) != 1:
		return nil, cannot("%d SELECT items; a monitor evaluates one value", len(q.Select))
	}
	if strings.EqualFold(q.From[0], "Metric") {
		nq, err := b.normalizeMetricQuery(q)
		if err != nil {
			return nil, err
		}
		q = nq
	}
	if strings.EqualFold(q.From[0], "Span") {
		nq, err := b.normalizeSpanQuery(q)
		if err != nil {
			return nil, err
		}
		q = nq
	}
	ev, ok := b.cat.Event(q.From[0])
	if !ok {
		return nil, cannotFor(BlockerEventType, q.From[0], "event type %q is not in the mapping catalog", q.From[0])
	}
	switch ev.Kind {
	case mapping.KindAPM, mapping.KindInfra:
		return b.metricSignal(q, ev)
	case mapping.KindLogs, mapping.KindRUM:
		return b.searchSignal(q, ev)
	}
	return nil, cannot("event kind %q is not supported", ev.Kind)
}

// scopeTerm is one metric tag filter.
type scopeTerm struct {
	tag  string
	neg  bool
	in   bool // IN / NOT IN list
	vals []string
}

var tagValueRe = regexp.MustCompile(`^[A-Za-z0-9_\-:./*@]+$`)

func flattenAnd(e nrql.Expr) []nrql.Expr {
	if l, ok := e.(*nrql.Logical); ok && l.Op == "AND" {
		var out []nrql.Expr
		for _, o := range l.Operands {
			out = append(out, flattenAnd(o)...)
		}
		return out
	}
	return []nrql.Expr{e}
}

func literalText(e nrql.Expr) (string, bool) {
	switch v := e.(type) {
	case *nrql.String:
		return v.Value, true
	case *nrql.Number:
		return v.Text, true
	case *nrql.Bool:
		if v.Value {
			return "true", true
		}
		return "false", true
	}
	return "", false
}

func isErrorAttr(ev *mapping.Event, name string) bool {
	return ev.ErrorAttribute != "" && strings.EqualFold(ev.ErrorAttribute, name)
}

func isTrue(e nrql.Expr) bool {
	if v, ok := e.(*nrql.Bool); ok {
		return v.Value
	}
	if v, ok := e.(*nrql.String); ok {
		return strings.EqualFold(v.Value, "true")
	}
	return false
}

// metricAttr finds an attribute usable as a metric tag.
func (b *builder) metricTag(ev *mapping.Event, name string) (string, error) {
	a, ok := ev.Attribute(name)
	if !ok {
		return "", cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s is not in the mapping catalog", name, ev.Name)
	}
	if a.Unsupported != "" {
		return "", cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s: %s", name, ev.Name, a.Unsupported)
	}
	if a.Tag == "" {
		return "", cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s is a measure, not a tag, so it cannot filter or group a metric monitor", name, ev.Name)
	}
	if a.Warn != "" {
		b.warn("%s", a.Warn)
	}
	return a.Tag, nil
}

// whereTerms converts a WHERE expression into metric tag filters. errFlag is
// set when the condition contains "error IS true" (the errors metric).
// scopeTerms is the full scope of a query: the event's own scope_tags (e.g.
// K8sContainerSample is pod containers only: pod_name:*) and then the WHERE terms.
func (b *builder) scopeTerms(e nrql.Expr, ev *mapping.Event) ([]scopeTerm, bool, error) {
	terms, errFlag, err := b.whereTerms(e, ev)
	if err != nil || len(ev.ScopeTags) == 0 {
		return terms, errFlag, err
	}
	fixed := make([]scopeTerm, 0, len(ev.ScopeTags)+len(terms))
	for _, st := range ev.ScopeTags {
		tag, val, _ := strings.Cut(st, ":")
		fixed = append(fixed, scopeTerm{tag: tag, vals: []string{val}})
	}
	return append(fixed, terms...), errFlag, nil
}

func (b *builder) whereTerms(e nrql.Expr, ev *mapping.Event) (terms []scopeTerm, errFlag bool, err error) {
	if e == nil {
		return nil, false, nil
	}
	for _, t := range flattenAnd(e) {
		switch x := t.(type) {
		case *nrql.Logical:
			return nil, false, cannotFor(BlockerNRQLClause, "OR in WHERE", "OR in WHERE has no tag-scope equivalent")
		case *nrql.Not:
			return nil, false, cannotFor(BlockerNRQLClause, "NOT in WHERE", "NOT in WHERE has no tag-scope equivalent")
		case *nrql.Is:
			id, ok := x.X.(*nrql.Ident)
			if ok && isErrorAttr(ev, id.Name) {
				if bv, isBool := x.Value.(*nrql.Bool); isBool && bv.Value != x.Not {
					errFlag = true
					continue
				}
				return nil, false, cannot("%s IS %s has no metric equivalent (only error IS true does)", id.Name, nrql.ExprString(x.Value))
			}
			return nil, false, cannot("IS [NOT] NULL/TRUE/FALSE on %s has no tag-scope equivalent", nrql.ExprString(x.X))
		case *nrql.Comparison:
			id, ok := x.Left.(*nrql.Ident)
			if !ok {
				return nil, false, cannot("comparison on an expression has no tag-scope equivalent")
			}
			if isErrorAttr(ev, id.Name) && x.Op == "=" && isTrue(x.Right) {
				errFlag = true
				continue
			}
			val, lit := literalText(x.Right)
			if !lit {
				return nil, false, cannot("comparison of %s with a non-literal", id.Name)
			}
			tag, terr := b.metricTag(ev, id.Name)
			if terr != nil {
				return nil, false, terr
			}
			switch x.Op {
			case "=", "!=":
				if !tagValueRe.MatchString(val) {
					return nil, false, cannot("value %q cannot be written in a metric tag scope", val)
				}
				mapped := scopeValues(ev, id.Name, tag, val)
				terms = append(terms, scopeTerm{tag: tag, neg: x.Op == "!=", in: len(mapped) > 1, vals: mapped})
			case "LIKE", "NOT LIKE":
				pat := strings.ReplaceAll(val, "%", "*")
				if !tagValueRe.MatchString(pat) {
					return nil, false, cannot("LIKE pattern %q cannot be written as a tag wildcard", val)
				}
				pat = scopeValue(tag, pat)
				terms = append(terms, scopeTerm{tag: tag, neg: x.Op == "NOT LIKE", vals: []string{pat}})
			default:
				return nil, false, cannot("operator %s on %s has no tag-scope equivalent", x.Op, id.Name)
			}
		case *nrql.In:
			id, ok := x.X.(*nrql.Ident)
			if !ok || x.Subquery != nil {
				return nil, false, cannot("IN with a subquery or expression has no tag-scope equivalent")
			}
			tag, terr := b.metricTag(ev, id.Name)
			if terr != nil {
				return nil, false, terr
			}
			var vals []string
			for _, v := range x.Values {
				s, lit := literalText(v)
				if !lit || !tagValueRe.MatchString(s) {
					return nil, false, cannot("IN value %s cannot be written in a metric tag scope", nrql.ExprString(v))
				}
				vals = append(vals, scopeValues(ev, id.Name, tag, s)...)
			}
			terms = append(terms, scopeTerm{tag: tag, neg: x.Not, in: true, vals: vals})
		default:
			return nil, false, cannot("WHERE term %s has no tag-scope equivalent", nrql.ExprString(t))
		}
	}
	return terms, errFlag, nil
}

// scopeValue lowercases a tag value the way Datadog stores it. Datadog
// lowercases metric tag values at ingest (device "C:" is stored as "c:"), but the
// host tag keeps the case the host reported ("Crusader"), and its filters are
// case-sensitive, so host values are left alone.
func scopeValue(tag, v string) string {
	if tag == "host" {
		return v
	}
	return strings.ToLower(v)
}

// scopeValues is the Datadog tag value(s) of a New Relic value: the attribute's
// value map when it has an entry for it (K8sPodSample status "Running" ->
// pod_phase "running"; exact key first, then case-insensitive), else the value
// as scopeValue writes it.
func scopeValues(ev *mapping.Event, attr, tag, v string) []string {
	if a, ok := ev.Attribute(attr); ok && len(a.Values) > 0 {
		m, found := a.Values[v]
		if !found {
			for k, mv := range a.Values {
				if strings.EqualFold(k, v) {
					m, found = mv, true
					break
				}
			}
		}
		if found && len(m) > 0 {
			out := make([]string, len(m))
			for i, x := range m {
				out[i] = scopeValue(tag, x)
			}
			return out
		}
	}
	return []string{scopeValue(tag, v)}
}

func renderScope(terms []scopeTerm) string {
	if len(terms) == 0 {
		return "{*}"
	}
	useIn := false
	for _, t := range terms {
		if t.in {
			useIn = true
		}
	}
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		switch {
		case t.in && t.neg:
			parts = append(parts, fmt.Sprintf("%s NOT IN (%s)", t.tag, strings.Join(t.vals, ",")))
		case t.in:
			parts = append(parts, fmt.Sprintf("%s IN (%s)", t.tag, strings.Join(t.vals, ",")))
		case t.neg:
			parts = append(parts, "!"+t.tag+":"+t.vals[0])
		default:
			parts = append(parts, t.tag+":"+t.vals[0])
		}
	}
	sep := ","
	if useIn {
		sep = " AND "
	}
	return "{" + strings.Join(parts, sep) + "}"
}

// apmOperation picks the <op> of trace.<op>.hits from the service filter.
func (b *builder) apmOperation(terms []scopeTerm, ev *mapping.Event) (string, error) {
	if ev != nil && ev.Operation != "" {
		return ev.Operation, nil // e.g. outbound HTTP client calls are always http.request
	}
	ops := map[string]bool{}
	var op string
	found := false
	for _, t := range terms {
		if t.tag != "service" || t.neg {
			continue
		}
		for _, v := range t.vals {
			found = true
			o := b.cat.Operation(v)
			if !ops[o] {
				ops[o] = true
				op = o
			}
		}
	}
	if len(ops) > 1 {
		return "", cannot("the filtered services use different APM operation names; one monitor query needs one")
	}
	if !found {
		op = b.cat.APM.DefaultOperation
		b.note("no service filter; APM operation defaults to %q (apm.default_operation)", op)
	}
	return op, nil
}

// facetTags maps FACET expressions to metric group-by tags.
func (b *builder) facetTags(q *nrql.Query, ev *mapping.Event) ([]string, error) {
	var out []string
	for _, f := range q.Facet {
		id, ok := f.Expr.(*nrql.Ident)
		if !ok {
			return nil, cannotFor(BlockerNRQLClause, "FACET on an expression", "FACET %s is not a plain attribute", nrql.ExprString(f.Expr))
		}
		tag, err := b.metricTag(ev, id.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, tag)
	}
	return out, nil
}

func groupSuffix(g []string) string {
	if len(g) == 0 {
		return ""
	}
	return " by {" + strings.Join(g, ",") + "}"
}

func (b *builder) metricSignal(q *nrql.Query, ev *mapping.Event) (*signal, error) {
	terms, errFlag, err := b.scopeTerms(q.Where, ev)
	if err != nil {
		return nil, err
	}
	group, err := b.facetTags(q, ev)
	if err != nil {
		return nil, err
	}
	call, ok := q.Select[0].Expr.(*nrql.Call)
	if !ok {
		return nil, cannotFor(BlockerNRQLClause, "SELECT is not a single aggregation function", "SELECT %s is not a single aggregation function", nrql.ExprString(q.Select[0].Expr))
	}
	return b.metricAgg(call, ev, terms, errFlag, group)
}

func (b *builder) metricAgg(call *nrql.Call, ev *mapping.Event, terms []scopeTerm, errFlag bool, group []string) (*signal, error) {
	agg, ok := b.cat.Aggregation(call.Name)
	if !ok {
		return nil, cannotFor(BlockerFunction, call.Name, "function %s() is not in the mapping catalog", call.Name)
	}
	if !agg.Supports(ev.Kind) {
		return nil, cannotFor(BlockerFunction, call.Name, "function %s() is not supported for %s data", call.Name, ev.Kind)
	}
	switch agg.Form {
	case mapping.FormUnsupported:
		return nil, cannot("%s", agg.Reason)
	case mapping.FormFilter:
		if len(call.Args) != 2 {
			return nil, cannot("filter() needs an aggregation and a WHERE condition")
		}
		inner, ok1 := call.Args[0].(*nrql.Call)
		wa, ok2 := call.Args[1].(*nrql.WhereArg)
		if !ok1 || !ok2 {
			return nil, cannot("filter() arguments are not (aggregation, WHERE condition)")
		}
		cterms, cerr, err := b.whereTerms(wa.Cond, ev)
		if err != nil {
			return nil, err
		}
		return b.metricAgg(inner, ev, append(append([]scopeTerm{}, terms...), cterms...), errFlag || cerr, group)
	case mapping.FormPercentage:
		return b.metricPercentage(call, agg, ev, terms, errFlag, group)
	}

	switch ev.Kind {
	case mapping.KindAPM:
		return b.apmAgg(call, agg, ev, terms, errFlag, group)
	case mapping.KindInfra:
		return b.infraAgg(call, agg, ev, terms, errFlag, group)
	}
	return nil, cannot("event kind %q", ev.Kind)
}

func isCountStar(e nrql.Expr) bool {
	c, ok := e.(*nrql.Call)
	if !ok || !strings.EqualFold(c.Name, "count") {
		return false
	}
	if len(c.Args) != 1 {
		return false
	}
	_, star := c.Args[0].(*nrql.Star)
	return star
}

func (b *builder) metricPercentage(call *nrql.Call, agg *mapping.Aggregation, ev *mapping.Event, terms []scopeTerm, errFlag bool, group []string) (*signal, error) {
	if ev.Kind != mapping.KindAPM {
		return nil, cannot("percentage() on %s data has no single-query monitor form", ev.Kind)
	}
	if len(call.Args) != 2 || !isCountStar(call.Args[0]) {
		return nil, cannot("only percentage(count(*), WHERE ...) is supported")
	}
	wa, ok := call.Args[1].(*nrql.WhereArg)
	if !ok {
		return nil, cannot("percentage() needs a WHERE condition")
	}
	if ev.ErrorsOnly || errFlag {
		return nil, cannot("percentage() over an errors-only selection")
	}
	cterms, cerr, err := b.whereTerms(wa.Cond, ev)
	if err != nil {
		return nil, err
	}
	op, err := b.apmOperation(terms, ev)
	if err != nil {
		return nil, err
	}
	numMetric := mapping.MetricName(ev.CountMetric, op)
	if cerr {
		if ev.ErrorsMetric == "" {
			return nil, cannot("event %s has no errors metric", ev.Name)
		}
		numMetric = mapping.MetricName(ev.ErrorsMetric, op)
		b.errorDefinitionWarn(ev)
	}
	numTerms := append(append([]scopeTerm{}, terms...), cterms...)
	num := fmt.Sprintf("sum:%s%s%s.as_count()", numMetric, renderScope(numTerms), groupSuffix(group))
	den := fmt.Sprintf("sum:%s%s%s.as_count()", mapping.MetricName(ev.CountMetric, op), renderScope(terms), groupSuffix(group))
	return &signal{
		monType:  "query alert",
		timeAgg:  "avg",
		body:     fmt.Sprintf("%s / %s * 100", num, den),
		ratioNum: num, ratioDen: den,
		desc: "percentage of " + ev.Name,
	}, nil
}

func (b *builder) apmAgg(call *nrql.Call, agg *mapping.Aggregation, ev *mapping.Event, terms []scopeTerm, errFlag bool, group []string) (*signal, error) {
	op, err := b.apmOperation(terms, ev)
	if err != nil {
		return nil, err
	}
	scope := renderScope(terms)
	gs := groupSuffix(group)
	durAttr := ev.DurationAttribute
	checkDuration := func(e nrql.Expr) error {
		id, ok := e.(*nrql.Ident)
		if !ok || durAttr == "" || !strings.EqualFold(id.Name, durAttr) {
			return cannot("%s() on %s is only supported for %s", call.Name, ev.Name, durAttr)
		}
		if errFlag {
			return cannot("%s() restricted to errors has no metric equivalent", call.Name)
		}
		return nil
	}
	durMetric := func() string {
		a, _ := ev.Attribute(durAttr)
		if a == nil || a.Metric == "" {
			return ""
		}
		return mapping.MetricName(a.Metric, op)
	}

	switch agg.Form {
	case mapping.FormSimple:
		if strings.EqualFold(call.Name, "count") {
			if len(call.Args) != 1 {
				return nil, cannot("count() needs exactly one argument")
			}
			if _, star := call.Args[0].(*nrql.Star); !star {
				return nil, cannot("count(%s) counts non-null values, which has no metric equivalent", nrql.ExprString(call.Args[0]))
			}
			tmpl := ev.CountMetric
			if ev.ErrorsOnly || errFlag {
				if ev.ErrorsMetric == "" {
					return nil, cannot("event %s has no errors metric", ev.Name)
				}
				tmpl = ev.ErrorsMetric
				b.errorDefinitionWarn(ev)
				b.errorDefinitionWarn(ev)
			}
			body := fmt.Sprintf("sum:%s%s%s.as_count()", mapping.MetricName(tmpl, op), scope, gs)
			return &signal{monType: "query alert", timeAgg: agg.Time, body: body, anomalyBody: body, additive: true, desc: "count of " + ev.Name}, nil
		}
		if len(call.Args) != 1 {
			return nil, cannot("%s() needs exactly one argument", call.Name)
		}
		if err := checkDuration(call.Args[0]); err != nil {
			return nil, err
		}
		m := durMetric()
		if m == "" {
			return nil, cannot("no duration metric for event %s", ev.Name)
		}
		body := fmt.Sprintf("%s:%s%s%s", agg.Space, m, scope, gs)
		sig := &signal{monType: "query alert", timeAgg: agg.Time, body: body, anomalyBody: body, desc: call.Name + " of " + durAttr}
		if agg.Space == "avg" && strings.HasPrefix(m, "trace.") && ev.CountMetric != "" {
			// The duration metric is a distribution: sum: is the sum of the
			// durations and the .hits count metric is the number of calls.
			sig.weightedSum = fmt.Sprintf("sum:%s%s%s", m, scope, gs)
			sig.weightedHits = fmt.Sprintf("sum:%s%s%s.as_count()", mapping.MetricName(ev.CountMetric, op), scope, gs)
		}
		return sig, nil
	case mapping.FormPercentile:
		pct := agg.Percentile
		if pct == 0 {
			if len(call.Args) != 2 {
				return nil, cannot("percentile() with %d arguments (several percentiles at once) has no single-monitor form", len(call.Args))
			}
			n, ok := call.Args[1].(*nrql.Number)
			if !ok {
				return nil, cannot("percentile rank is not a number")
			}
			f := n.Float()
			if f != float64(int(f)) {
				return nil, cannot("percentile %s is not available on trace metrics", n.Text)
			}
			pct = int(f)
		} else if len(call.Args) != 1 {
			return nil, cannot("%s() needs exactly one argument", call.Name)
		}
		if err := checkDuration(call.Args[0]); err != nil {
			return nil, err
		}
		okp := false
		for _, p := range b.cat.APM.Percentiles {
			if p == pct {
				okp = true
			}
		}
		if !okp {
			return nil, cannot("p%d is not one of the percentile aggregators on trace metrics %v", pct, b.cat.APM.Percentiles)
		}
		m := durMetric()
		if m == "" {
			return nil, cannot("no duration metric for event %s", ev.Name)
		}
		body := fmt.Sprintf("p%d:%s%s%s", pct, m, scope, gs)
		return &signal{monType: "query alert", timeAgg: "percentile", body: body, anomalyBody: body, desc: fmt.Sprintf("p%d of %s", pct, durAttr)}, nil
	case mapping.FormRate:
		if len(call.Args) != 2 || !isCountStar(call.Args[0]) {
			return nil, cannot("only rate(count(*), <duration>) is supported")
		}
		d, ok := call.Args[1].(*nrql.DurationLit)
		if !ok {
			return nil, cannot("rate() needs a duration such as 1 minute")
		}
		std, ok := d.Duration.Std()
		if !ok || std <= 0 {
			return nil, cannot("rate() unit %s has no fixed length", d.Unit)
		}
		secs := std.Seconds()
		tmpl := ev.CountMetric
		if ev.ErrorsOnly || errFlag {
			tmpl = ev.ErrorsMetric
		}
		if tmpl == "" {
			return nil, cannot("event %s has no errors metric", ev.Name)
		}
		body := fmt.Sprintf("sum:%s%s%s.as_rate()", mapping.MetricName(tmpl, op), scope, gs)
		b.note("rate(count(*), %s) becomes .as_rate() (per second); thresholds are divided by %s", nrql.ExprString(d), fmtNum(secs))
		return &signal{monType: "query alert", timeAgg: agg.Time, body: body, anomalyBody: body,
			conv: func(v float64) float64 { return v / secs }, desc: "request rate"}, nil
	case mapping.FormApdex:
		if ev.ApdexMetric == "" {
			return nil, cannot("event %s has no apdex metric", ev.Name)
		}
		if len(call.Args) < 1 || len(call.Args) > 2 {
			return nil, cannot("apdex() arguments not understood")
		}
		if err := checkDuration(call.Args[0]); err != nil {
			return nil, err
		}
		t := 0.5
		if len(call.Args) == 2 {
			na, ok := call.Args[1].(*nrql.NamedArg)
			if !ok || !strings.EqualFold(na.Name, "t") {
				return nil, cannot("apdex() second argument must be t: <seconds>")
			}
			n, ok := na.Value.(*nrql.Number)
			if !ok {
				return nil, cannot("apdex() t is not a number")
			}
			t = n.Float()
		}
		body := fmt.Sprintf("avg:%s%s%s", mapping.MetricName(ev.ApdexMetric, op), scope, gs)
		b.warn("apdex T=%ss cannot be put in the monitor query: Datadog computes trace.%s.apdex from the per-service Apdex threshold in Service Settings (default 0.5s); set it to %ss before relying on this monitor", fmtNum(t), op, fmtNum(t))
		return &signal{monType: "query alert", timeAgg: agg.Time, body: body, anomalyBody: body, desc: "apdex"}, nil
	}
	return nil, cannot("function %s() has no APM metric form", call.Name)
}

func (b *builder) infraAgg(call *nrql.Call, agg *mapping.Aggregation, ev *mapping.Event, terms []scopeTerm, errFlag bool, group []string) (*signal, error) {
	if errFlag {
		return nil, cannot("error IS true on host data")
	}
	scope := renderScope(terms)
	gs := groupSuffix(group)
	if agg.Form != mapping.FormSimple {
		return nil, cannot("function %s() is not supported on host metrics", call.Name)
	}
	if len(call.Args) != 1 {
		return nil, cannot("%s() needs exactly one argument", call.Name)
	}
	if _, star := call.Args[0].(*nrql.Star); star {
		if !strings.EqualFold(call.Name, "count") || ev.HeartbeatMetric == "" {
			return nil, cannot("%s(*) on %s has no host-metric equivalent", call.Name, ev.Name)
		}
		body := fmt.Sprintf("avg:%s%s%s", ev.HeartbeatMetric, scope, gs)
		b.note("count(*) of %s samples is modelled as the Agent heartbeat %s; the monitor fires through no-data handling when the host stops reporting", ev.Name, ev.HeartbeatMetric)
		return &signal{
			monType: "query alert", timeAgg: "avg", body: body, heartbeat: true, desc: "agent heartbeat",
			check: func(cmp string, v float64) error {
				if (cmp == "<" && v <= 1) || (cmp == "<=" && v < 1) || (cmp == "==" && v == 0) {
					return nil
				}
				return cannot("count(*) of %s only maps to a heartbeat when alerting on absence (below 1)", ev.Name)
			},
		}, nil
	}
	id, ok := call.Args[0].(*nrql.Ident)
	if !ok {
		return nil, cannot("%s(%s) is not a plain attribute", call.Name, nrql.ExprString(call.Args[0]))
	}
	attr, ok := ev.Attribute(id.Name)
	if !ok {
		return nil, cannotFor(BlockerAttribute, ev.Name+"."+id.Name, "attribute %q of %s is not in the mapping catalog", id.Name, ev.Name)
	}
	if attr.Unsupported != "" {
		return nil, cannotFor(BlockerAttribute, ev.Name+"."+id.Name, "attribute %q of %s: %s", id.Name, ev.Name, attr.Unsupported)
	}
	if !attr.IsMeasure() {
		return nil, cannotFor(BlockerAttribute, ev.Name+"."+id.Name, "attribute %q of %s is a tag, not a measure", id.Name, ev.Name)
	}
	if ops := attr.Operands(); len(ops) > 0 {
		return b.multiMetricAgg(call, agg, id.Name, attr, ops, scope, gs)
	}
	// attr.Space pins the space aggregator (a metric split per namespace/deployment
	// series is summed, whatever the function); the function still drives the time
	// aggregator, so it is not swapped by a decreasing transform either.
	space := agg.Space
	if attr.Space != "" {
		space = attr.Space
		if space != agg.Space {
			b.note("%s(%s) aggregates %s across series with %s: (catalog space), not %s:; the %s function still sets the time aggregation", call.Name, id.Name, attr.Metric, space, agg.Space, call.Name)
		}
	}
	// A decreasing transform (100 - idle) turns the New Relic maximum into the
	// minimum of the Datadog metric and the reverse, so the space aggregator is
	// swapped. The monitor's outer time aggregator is applied to the transformed
	// series, so it keeps the New Relic function; the rollup inside the metric
	// query is swapped by the callers (see signal.decreasing).
	decreasing := attr.Decreasing && attr.Expr != ""
	if decreasing && attr.Space == "" {
		if sw := flipExtreme(space); sw != space {
			space = sw
			b.note("%s(%s) is %s over %s, a decreasing transform, so the metric is aggregated with %s: instead of %s:", call.Name, id.Name, strings.ReplaceAll(attr.Expr, "{m}", attr.Metric), attr.Metric, space, agg.Space)
		}
	}
	if agg.Space == "max" || agg.Space == "min" {
		b.warn("%s", warnSampledPeak)
	}
	m := fmt.Sprintf("%s:%s%s%s", space, attr.Metric, scope, gs)
	body := m
	anomaly := m
	if attr.Expr != "" {
		body = strings.ReplaceAll(attr.Expr, "{m}", m)
		anomaly = "" // anomalies() cannot wrap arithmetic
	}
	return &signal{
		monType: "query alert", timeAgg: agg.Time, body: body, anomalyBody: anomaly,
		conv: attr.ToDD, desc: fmt.Sprintf("%s of %s", call.Name, id.Name),
		operands: []operand{{name: "m", query: m}}, exprTmpl: attr.Expr, decreasing: decreasing,
		unitScale: unitScale(attr),
	}, nil
}

// unitScale is the factor from a New Relic value to the Datadog value of an
// attribute (0 when they share a unit).
func unitScale(a *mapping.Attribute) float64 {
	if !a.Scaled() {
		return 0
	}
	return a.ToDD(1)
}

// multiMetricAgg builds the signal of an attribute that is an arithmetic of
// several metrics (memoryUsedBytes = total - usable). Every operand is queried
// with the same space aggregator, scope and group-by. avg and sum distribute
// over the arithmetic, so the result is exact. max and min do not (the maximum
// of a difference is not the difference of the maxima), so they are refused
// rather than translated into a plausible but wrong number.
func (b *builder) multiMetricAgg(call *nrql.Call, agg *mapping.Aggregation, attrName string, attr *mapping.Attribute, ops []mapping.Operand, scope, gs string) (*signal, error) {
	if agg.Space != "avg" && agg.Space != "sum" {
		metrics := make([]string, len(ops))
		for i, o := range ops {
			metrics[i] = o.Metric
		}
		return nil, cannot("%s(%s) is %s over several metrics (%s); the %s of a combination is not the combination of the per-metric %ss, so Datadog cannot compute it exactly: use average() or latest(), or review this query manually",
			call.Name, attrName, attr.Expr, strings.Join(metrics, ", "), agg.Space, agg.Space)
	}
	sig := &signal{
		monType: "query alert", timeAgg: agg.Time, exprTmpl: attr.Expr,
		conv: attr.ToDD, desc: fmt.Sprintf("%s of %s", call.Name, attrName),
	}
	space := agg.Space
	if attr.Space != "" {
		space = attr.Space // catalog space aggregator; the function still sets the time aggregation
	}
	for _, o := range ops {
		sig.operands = append(sig.operands, operand{name: o.Name, query: fmt.Sprintf("%s:%s%s%s", space, o.Metric, scope, gs)})
	}
	sig.body = sig.expand(func(o operand) string { return o.query })
	// anomalyBody stays empty: anomalies() cannot wrap arithmetic.
	return sig, nil
}

// warnSampledPeak is the reason of a max() or min() over an infrastructure
// gauge. The internal/validate package recognises it (explainRules) by the text
// "peaks of a sampled gauge depend on"; keep the two in step.
const warnSampledPeak = "peaks of a sampled gauge depend on the agent's sample interval (New Relic samples infrastructure every 5-10 s, the Datadog Agent every 15 s and reports the average of each interval), so short spikes read lower in Datadog; compare with average() or widen the window"

// flipExtreme swaps max and min; any other aggregator is returned unchanged.
func flipExtreme(agg string) string {
	switch agg {
	case "max":
		return "min"
	case "min":
		return "max"
	}
	return agg
}

// errorDefinitionWarn explains the most common silent difference: New Relic
// counts any request it flags as an error (4xx included, by default), while the
// Datadog tracer flags only 5xx. The error rate can therefore differ a lot.
func (b *builder) errorDefinitionWarn(ev *mapping.Event) {
	if ev.Name == eventHTTPClient {
		b.warn("Datadog marks outbound HTTP client spans as errors by status code per DD_TRACE_HTTP_CLIENT_ERROR_STATUSES (Java default 400-499), so 5xx responses on client calls are not counted unless configured; New Relic's condition here is statusCode >= 400")
		return
	}
	b.warn("error definitions differ: Datadog's tracer marks only HTTP 5xx as errors by default (DD_TRACE_HTTP_SERVER_ERROR_STATUSES=400-599 adds 4xx), while New Relic also counts what the agent flagged, so this error count/rate can be lower in Datadog")
}
