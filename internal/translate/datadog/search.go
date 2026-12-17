package datadog

import (
	"fmt"
	"regexp"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/nrql"
)

// Log and RUM monitors use Datadog's search syntax instead of metric scopes.

var plainSearchValue = regexp.MustCompile(`^[A-Za-z0-9_\-./@*]+$`)

type prec int

const (
	precAtom prec = iota
	precAnd
	precOr
)

// searchField resolves an NR attribute to a Datadog log/RUM field.
func (b *builder) searchField(ev *mapping.Event, name string) (field string, attr *mapping.Attribute, err error) {
	a, ok := ev.Attribute(name)
	if ok {
		if a.Unsupported != "" {
			return "", nil, cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s: %s", name, ev.Name, a.Unsupported)
		}
		f := a.Tag
		if f == "" {
			f = a.Metric
		}
		if f == "" {
			return "", nil, cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s has no Datadog field in the catalog", name, ev.Name)
		}
		return f, a, nil
	}
	if ev.PassthroughPrefix != "" {
		b.warn("attribute %q of %s is not in the catalog; passed through as %s%s (verify the facet exists)", name, ev.Name, ev.PassthroughPrefix, name)
		return ev.PassthroughPrefix + name, nil, nil
	}
	return "", nil, cannotFor(BlockerAttribute, ev.Name+"."+name, "attribute %q of %s is not in the mapping catalog", name, ev.Name)
}

func quoteSearch(v string) string {
	if plainSearchValue.MatchString(v) {
		return v
	}
	return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`
}

// mapValues applies the attribute's value map (e.g. level FATAL -> critical, emergency).
func (b *builder) mapValues(a *mapping.Attribute, v string) []string {
	if a != nil && len(a.Values) > 0 {
		if m, ok := a.Values[v]; ok {
			b.note("value %q mapped to Datadog %v by the catalog value map (review against the log pipeline's status remapper)", v, m)
			return m
		}
		if m, ok := a.Values[strings.ToUpper(v)]; ok {
			b.note("value %q mapped to Datadog %v by the catalog value map (review against the log pipeline's status remapper)", v, m)
			return m
		}
		b.note("value %q of a mapped attribute is not in the catalog value map; used as written", v)
	}
	return []string{v}
}

func fieldValues(field string, neg bool, vals []string) (string, prec) {
	s := ""
	if len(vals) == 1 {
		s = field + ":" + vals[0]
	} else {
		s = field + ":(" + strings.Join(vals, " OR ") + ")"
	}
	if neg {
		return "-" + s, precAtom
	}
	return s, precAtom
}

func (b *builder) searchExpr(e nrql.Expr, ev *mapping.Event) (string, prec, error) {
	switch x := e.(type) {
	case *nrql.Logical:
		parts := make([]string, 0, len(x.Operands))
		for _, o := range x.Operands {
			s, p, err := b.searchExpr(o, ev)
			if err != nil {
				return "", 0, err
			}
			if x.Op == "AND" && p == precOr || x.Op == "OR" && p == precAnd {
				s = "(" + s + ")"
			}
			parts = append(parts, s)
		}
		if x.Op == "AND" {
			return strings.Join(parts, " "), precAnd, nil
		}
		return strings.Join(parts, " OR "), precOr, nil
	case *nrql.Not:
		s, p, err := b.searchExpr(x.X, ev)
		if err != nil {
			return "", 0, err
		}
		if p == precAtom {
			if strings.HasPrefix(s, "-") {
				return s[1:], precAtom, nil
			}
			return "-" + s, precAtom, nil
		}
		return "-(" + s + ")", precAtom, nil
	case *nrql.Comparison:
		id, ok := x.Left.(*nrql.Ident)
		if !ok {
			return "", 0, cannot("comparison on an expression has no log/RUM search equivalent")
		}
		field, attr, err := b.searchField(ev, id.Name)
		if err != nil {
			return "", 0, err
		}
		lit, isLit := literalText(x.Right)
		if !isLit {
			return "", 0, cannot("comparison of %s with a non-literal", id.Name)
		}
		switch x.Op {
		case "=", "!=":
			vals := b.mapValues(attr, lit)
			if _, isNum := x.Right.(*nrql.Number); isNum && attr.Scaled() {
				vals = []string{fmtNum(attr.ToDD(x.Right.(*nrql.Number).Float()))}
			}
			for i := range vals {
				vals[i] = quoteSearch(vals[i])
			}
			s, p := fieldValues(field, x.Op == "!=", vals)
			return s, p, nil
		case "<", ">", "<=", ">=":
			n, isNum := x.Right.(*nrql.Number)
			if !isNum {
				return "", 0, cannot("%s %s a non-number has no search equivalent", id.Name, x.Op)
			}
			return fmt.Sprintf("%s:%s%s", field, x.Op, fmtNum(attr.ToDD(n.Float()))), precAtom, nil
		case "LIKE", "NOT LIKE":
			pat := strings.ReplaceAll(lit, "%", "*")
			if !plainSearchValue.MatchString(pat) {
				return "", 0, cannot("LIKE pattern %q is too complex for log/RUM search wildcards", lit)
			}
			s, p := fieldValues(field, x.Op == "NOT LIKE", []string{pat})
			return s, p, nil
		}
		return "", 0, cannot("operator %s on %s has no log/RUM search equivalent", x.Op, id.Name)
	case *nrql.In:
		id, ok := x.X.(*nrql.Ident)
		if !ok || x.Subquery != nil {
			return "", 0, cannot("IN with a subquery or expression has no log/RUM search equivalent")
		}
		field, attr, err := b.searchField(ev, id.Name)
		if err != nil {
			return "", 0, err
		}
		var vals []string
		for _, v := range x.Values {
			lit, isLit := literalText(v)
			if !isLit {
				return "", 0, cannot("IN value %s is not a literal", nrql.ExprString(v))
			}
			for _, m := range b.mapValues(attr, lit) {
				vals = append(vals, quoteSearch(m))
			}
		}
		s, p := fieldValues(field, x.Not, vals)
		return s, p, nil
	case *nrql.Is:
		id, ok := x.X.(*nrql.Ident)
		if !ok {
			return "", 0, cannot("IS on an expression has no log/RUM search equivalent")
		}
		field, _, err := b.searchField(ev, id.Name)
		if err != nil {
			return "", 0, err
		}
		switch v := x.Value.(type) {
		case *nrql.Null:
			if x.Not {
				return field + ":*", precAtom, nil
			}
			return "-" + field + ":*", precAtom, nil
		case *nrql.Bool:
			want := v.Value != x.Not
			return fmt.Sprintf("%s:%t", field, want), precAtom, nil
		}
	}
	return "", 0, cannot("WHERE term %s has no log/RUM search equivalent", nrql.ExprString(e))
}

func (b *builder) searchSignal(q *nrql.Query, ev *mapping.Event) (*signal, error) {
	var conds []string
	if ev.Query != "" {
		conds = append(conds, ev.Query)
	}
	if q.Where != nil {
		s, _, err := b.searchExpr(q.Where, ev)
		if err != nil {
			return nil, err
		}
		conds = append(conds, s)
	}
	var group []string
	for _, f := range q.Facet {
		id, ok := f.Expr.(*nrql.Ident)
		if !ok {
			return nil, cannotFor(BlockerNRQLClause, "FACET on an expression", "FACET %s is not a plain attribute", nrql.ExprString(f.Expr))
		}
		field, _, err := b.searchField(ev, id.Name)
		if err != nil {
			return nil, err
		}
		group = append(group, field)
	}
	call, ok := q.Select[0].Expr.(*nrql.Call)
	if !ok {
		return nil, cannotFor(BlockerNRQLClause, "SELECT is not a single aggregation function", "SELECT %s is not a single aggregation function", nrql.ExprString(q.Select[0].Expr))
	}
	sig := &signal{
		groupBy: group, source: string(ev.Kind), index: b.cat.Defaults.LogsIndex,
	}
	sig.monType = "log alert"
	if ev.Kind == mapping.KindRUM {
		sig.monType = "rum alert"
	} else {
		sig.source = "logs"
	}
	if err := b.searchAgg(call, ev, sig, &conds); err != nil {
		return nil, err
	}
	sig.search = strings.Join(conds, " ")
	if sig.search == "" {
		sig.search = "*"
	}
	return sig, nil
}

func (b *builder) searchAgg(call *nrql.Call, ev *mapping.Event, sig *signal, conds *[]string) error {
	agg, ok := b.cat.Aggregation(call.Name)
	if !ok {
		return cannotFor(BlockerFunction, call.Name, "function %s() is not in the mapping catalog", call.Name)
	}
	if !agg.Supports(ev.Kind) {
		return cannotFor(BlockerFunction, call.Name, "function %s() is not supported for %s data", call.Name, ev.Kind)
	}
	switch agg.Form {
	case mapping.FormUnsupported:
		return cannot("%s", agg.Reason)
	case mapping.FormRate, mapping.FormApdex:
		return cannot("%s() has no log/RUM monitor form", call.Name)
	case mapping.FormPercentage:
		return cannot("percentage() needs a ratio of two counts, and log/RUM monitors evaluate one query; build two log-based/RUM-based metrics and a ratio monitor")
	case mapping.FormFilter:
		if len(call.Args) != 2 {
			return cannot("filter() needs an aggregation and a WHERE condition")
		}
		inner, ok1 := call.Args[0].(*nrql.Call)
		wa, ok2 := call.Args[1].(*nrql.WhereArg)
		if !ok1 || !ok2 {
			return cannot("filter() arguments are not (aggregation, WHERE condition)")
		}
		s, p, err := b.searchExpr(wa.Cond, ev)
		if err != nil {
			return err
		}
		if p == precOr {
			s = "(" + s + ")"
		}
		*conds = append(*conds, s)
		return b.searchAgg(inner, ev, sig, conds)
	}

	// simple and percentile
	sig.conv = nil
	if strings.EqualFold(call.Name, "count") {
		if len(call.Args) != 1 {
			return cannot("count() needs exactly one argument")
		}
		if _, star := call.Args[0].(*nrql.Star); !star {
			return cannot("count(%s) counts non-null values; use count(*) with a WHERE", nrql.ExprString(call.Args[0]))
		}
		sig.rollup = `"count"`
		sig.additive = true
		sig.desc = "count of " + ev.Name
		return nil
	}
	rollup := agg.Rollup
	pct := agg.Percentile
	if agg.Form == mapping.FormPercentile {
		if pct == 0 {
			if len(call.Args) != 2 {
				return cannot("percentile() with %d arguments (several percentiles at once) has no single-monitor form", len(call.Args))
			}
			n, isNum := call.Args[1].(*nrql.Number)
			if !isNum || n.Float() != float64(int(n.Float())) {
				return cannot("percentile rank %s is not an integer", nrql.ExprString(call.Args[1]))
			}
			pct = int(n.Float())
		}
		found := false
		for _, p := range b.cat.Defaults.SearchPercentiles {
			if p == pct {
				found = true
			}
		}
		if !found {
			return cannot("p%d is not an available %s rollup %v", pct, ev.Kind, b.cat.Defaults.SearchPercentiles)
		}
		rollup = fmt.Sprintf("pc%d", pct)
	} else if len(call.Args) != 1 {
		return cannot("%s() needs exactly one argument", call.Name)
	}
	id, ok := call.Args[0].(*nrql.Ident)
	if !ok {
		return cannot("%s(%s) is not a plain attribute", call.Name, nrql.ExprString(call.Args[0]))
	}
	field, attr, err := b.searchField(ev, id.Name)
	if err != nil {
		return err
	}
	if rollup == "" {
		return cannot("function %s() has no log/RUM rollup", call.Name)
	}
	sig.rollup = fmt.Sprintf("%q, %q", rollup, field)
	sig.conv = attr.ToDD
	sig.additive = agg.Additive
	sig.desc = fmt.Sprintf("%s of %s", call.Name, id.Name)
	return nil
}
