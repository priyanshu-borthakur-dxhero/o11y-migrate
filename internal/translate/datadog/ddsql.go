package datadog

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
)

// DDSQL fallback. When an NRQL query has no standard monitor form (subquery,
// JOIN, a function or attribute the catalog cannot express) the tool drafts a
// DDSQL query using the mapping in PLAN.md:
//
//	FROM Transaction/Span -> dd.spans(...)      FROM Log -> dd.logs(...)
//	FROM PageView/...     -> dd.rum(...)        FACET -> GROUP BY
//	percentile(x, 95)     -> APPROX_PERCENTILE(0.95) WITHIN GROUP (ORDER BY x)
//	uniqueCount(x)        -> COUNT(DISTINCT x)  subquery/JOIN -> derived table / JOIN
//
// ASSUMPTIONS: the DDSQL spec (ddsql_get_spec, 2026-12-10) documents dd.logs
// and dd.metrics_*; the spans and RUM table-function names (dd.spans, dd.rum)
// come from PLAN.md and are unverified. The spec lists no CASE, FILTER or
// WITH, so filter() and percentage() are not drafted. Drafts are reviewed by a
// human and added by hand (no DDSQL API/Terraform support was confirmed).

var simpleIdent = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

type ddCol struct {
	dd      string // Datadog attribute name passed in columns =>
	numeric bool
}

type sqlGen struct {
	b      *builder
	cols   map[string]*ddCol // keyed by DD attribute name
	order  []string
	ev     *mapping.Event // nil for derived-table sources
	nested int
}

func ddIdent(s string) string {
	if simpleIdent.MatchString(s) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func sqlString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (g *sqlGen) column(name string, numeric bool) string {
	dd := name
	if g.ev != nil {
		if a, ok := g.ev.Attribute(name); ok && a.DDSQL != "" {
			dd = a.DDSQL
			if a.Scaled() {
				g.b.note("DDSQL column %s is stored in Datadog units (%s * %s of the NR unit); review literals and thresholds", dd, fmtNum(a.Multiply), fmtNum(a.Divide))
			}
		} else if g.ev.PassthroughPrefix != "" || g.ev.DDSQL.Function != "" {
			dd = "@" + name
			g.b.note("attribute %q of %s is not in the catalog; drafted as column %q (verify the facet exists)", name, g.ev.Name, dd)
		}
	}
	if c, ok := g.cols[dd]; ok {
		c.numeric = c.numeric || numeric
	} else {
		g.cols[dd] = &ddCol{dd: dd, numeric: numeric}
		g.order = append(g.order, dd)
	}
	return ddIdent(dd)
}

func (g *sqlGen) expr(e nrql.Expr, numeric bool) (string, error) {
	switch x := e.(type) {
	case *nrql.Ident:
		return g.column(x.Name, numeric), nil
	case *nrql.Star:
		return "*", nil
	case *nrql.Number:
		return x.Text, nil
	case *nrql.String:
		return sqlString(x.Value), nil
	case *nrql.Bool:
		if x.Value {
			return "TRUE", nil
		}
		return "FALSE", nil
	case *nrql.Null:
		return "NULL", nil
	case *nrql.Variable:
		return "", fmt.Errorf("template variable {{%s}}", x.Name)
	case *nrql.Unary:
		s, err := g.expr(x.X, true)
		return "-" + s, err
	case *nrql.Binary:
		if x.Op == "%" {
			return "", errors.New("the % operator is not in the DDSQL spec")
		}
		l, err := g.expr(x.Left, true)
		if err != nil {
			return "", err
		}
		r, err := g.expr(x.Right, true)
		if err != nil {
			return "", err
		}
		return "(" + l + " " + x.Op + " " + r + ")", nil
	case *nrql.Comparison:
		_, rNum := x.Right.(*nrql.Number)
		l, err := g.expr(x.Left, rNum)
		if err != nil {
			return "", err
		}
		r, err := g.expr(x.Right, false)
		if err != nil {
			return "", err
		}
		switch x.Op {
		case "!=":
			return l + " <> " + r, nil
		case "RLIKE":
			return "REGEXP_LIKE(" + l + ", " + r + ")", nil
		case "NOT RLIKE":
			return "NOT REGEXP_LIKE(" + l + ", " + r + ")", nil
		}
		return l + " " + x.Op + " " + r, nil
	case *nrql.Logical:
		parts := make([]string, 0, len(x.Operands))
		for _, o := range x.Operands {
			s, err := g.expr(o, false)
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		return "(" + strings.Join(parts, " "+x.Op+" ") + ")", nil
	case *nrql.Not:
		s, err := g.expr(x.X, false)
		return "NOT (" + s + ")", err
	case *nrql.In:
		l, err := g.expr(x.X, false)
		if err != nil {
			return "", err
		}
		op := " IN "
		if x.Not {
			op = " NOT IN "
		}
		if x.Subquery != nil {
			sub, err := g.subquery(x.Subquery)
			if err != nil {
				return "", err
			}
			return l + op + "(" + sub + ")", nil
		}
		vals := make([]string, 0, len(x.Values))
		for _, v := range x.Values {
			s, err := g.expr(v, false)
			if err != nil {
				return "", err
			}
			vals = append(vals, s)
		}
		return l + op + "(" + strings.Join(vals, ", ") + ")", nil
	case *nrql.Is:
		l, err := g.expr(x.X, false)
		if err != nil {
			return "", err
		}
		switch v := x.Value.(type) {
		case *nrql.Null:
			if x.Not {
				return l + " IS NOT NULL", nil
			}
			return l + " IS NULL", nil
		case *nrql.Bool:
			want := v.Value != x.Not
			if want {
				return l + " = TRUE", nil
			}
			return l + " = FALSE", nil
		}
		return "", errors.New("IS operand")
	case *nrql.Call:
		return g.call(x)
	}
	return "", fmt.Errorf("expression %s", nrql.ExprString(e))
}

func (g *sqlGen) call(c *nrql.Call) (string, error) {
	agg, ok := g.b.cat.Aggregation(c.Name)
	if !ok || agg.DDSQL == "" {
		switch {
		case ok && agg.Form == mapping.FormFilter, ok && agg.Form == mapping.FormPercentage:
			return "", fmt.Errorf("%s() needs CASE/FILTER or a CTE, which the DDSQL spec does not list", c.Name)
		case ok && agg.Reason != "":
			return "", errors.New(agg.Reason)
		}
		return "", fmt.Errorf("function %s() has no DDSQL template in the catalog", c.Name)
	}
	if agg.Form == mapping.FormPercentile {
		p := float64(agg.Percentile)
		args := c.Args
		if agg.Percentile == 0 {
			if len(c.Args) != 2 {
				return "", fmt.Errorf("percentile() with %d arguments", len(c.Args))
			}
			n, isNum := c.Args[1].(*nrql.Number)
			if !isNum {
				return "", errors.New("percentile rank is not a number")
			}
			p = n.Float()
			args = c.Args[:1]
		}
		x, err := g.expr(args[0], true)
		if err != nil {
			return "", err
		}
		s := strings.ReplaceAll(agg.DDSQL, "{p}", fmtNum(p/100))
		return strings.ReplaceAll(s, "{x}", x), nil
	}
	if len(c.Args) != 1 {
		return "", fmt.Errorf("%s() needs exactly one argument", c.Name)
	}
	numeric := !strings.EqualFold(c.Name, "count") && !strings.EqualFold(c.Name, "uniqueCount") && !strings.EqualFold(c.Name, "uniques")
	x, err := g.expr(c.Args[0], numeric)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(agg.DDSQL, "{x}", x), nil
}

func (g *sqlGen) subquery(q *nrql.Query) (string, error) {
	sub := &sqlGen{b: g.b, cols: map[string]*ddCol{}, nested: g.nested + 1}
	s, err := sub.query(q)
	return strings.ReplaceAll(s, "\n", "\n  "), err
}

// query renders one SELECT.
func (g *sqlGen) query(q *nrql.Query) (string, error) {
	var from string
	var fn *mapping.DDSQLSource
	switch {
	case q.FromSubquery != nil:
		sub, err := g.subquery(q.FromSubquery)
		if err != nil {
			return "", err
		}
		from = fmt.Sprintf("(%s) AS sub%d", sub, g.nested)
	case len(q.From) == 1:
		ev, ok := g.b.cat.Event(q.From[0])
		if !ok {
			return "", fmt.Errorf("event type %q is not in the mapping catalog", q.From[0])
		}
		if ev.DDSQL.Function == "" {
			return "", fmt.Errorf("event type %q has no DDSQL source in the catalog", q.From[0])
		}
		g.ev = ev
		fn = &ev.DDSQL
	default:
		return "", fmt.Errorf("querying several event types (%s)", strings.Join(q.From, ", "))
	}
	if q.CompareWith != nil {
		return "", errors.New("COMPARE WITH")
	}

	var sel []string
	for i, it := range q.Select {
		s, err := g.expr(it.Expr, false)
		if err != nil {
			return "", err
		}
		alias := it.Alias
		if alias == "" && len(q.Select) == 1 && len(q.Facet) == 0 && g.nested == 0 {
			alias = "value"
		}
		if alias != "" {
			s += " AS " + ddIdent(alias)
		}
		_ = i
		sel = append(sel, s)
	}
	var groups []string
	for _, f := range q.Facet {
		if c, ok := f.Expr.(*nrql.Call); ok && strings.EqualFold(c.Name, "cases") {
			return "", errors.New("FACET CASES() needs CASE, which the DDSQL spec does not list")
		}
		s, err := g.expr(f.Expr, false)
		if err != nil {
			return "", err
		}
		groups = append(groups, s)
	}
	var joins []string
	for i, j := range q.Joins {
		sub, err := g.subquery(j.Subquery)
		if err != nil {
			return "", err
		}
		on, err := g.expr(j.On, false)
		if err != nil {
			return "", err
		}
		kind := "JOIN"
		switch j.Kind {
		case "INNER":
			kind = "INNER JOIN"
		case "LEFT":
			kind = "LEFT JOIN"
		}
		joins = append(joins, fmt.Sprintf("%s (%s) AS j%d ON %s", kind, sub, i+1, on))
		g.b.note("JOIN ... ON %s is drafted unqualified; qualify the columns with the table aliases (sub/j1..) when reviewing", nrql.ExprString(j.On))
	}
	var where string
	if q.Where != nil {
		w, err := g.expr(q.Where, false)
		if err != nil {
			return "", err
		}
		where = w
	}

	if fn != nil {
		// Event-platform table function: columns first, then AS (...) schema.
		var colArgs, schema []string
		for _, dd := range g.order {
			c := g.cols[dd]
			colArgs = append(colArgs, sqlString(dd))
			typ := "VARCHAR"
			if c.numeric {
				typ = "DECIMAL"
			}
			schema = append(schema, ddIdent(dd)+" "+typ)
		}
		args := "columns => ARRAY[" + strings.Join(colArgs, ", ") + "]"
		if fn.Filter != "" {
			args += ", filter => " + sqlString(fn.Filter)
		}
		from = fmt.Sprintf("%s(%s) AS (%s)", fn.Function, args, strings.Join(schema, ", "))
	}

	cols := append(append([]string{}, groups...), sel...)
	var sb strings.Builder
	sb.WriteString("SELECT " + strings.Join(cols, ", "))
	sb.WriteString("\nFROM " + from)
	for _, j := range joins {
		sb.WriteString("\n" + j)
	}
	if where != "" {
		sb.WriteString("\nWHERE " + where)
	}
	if len(groups) > 0 {
		sb.WriteString("\nGROUP BY " + strings.Join(groups, ", "))
	}
	return sb.String(), nil
}

// ddsqlFallback tries to draft DDSQL after the standard path said why not.
func (b *builder) ddsqlFallback(q *nrql.Query, crit, warn *model.Threshold, w window, cm *cannotMap) {
	why := cm.why
	g := &sqlGen{b: b, cols: map[string]*ddCol{}}
	sql, err := g.query(q)
	if err != nil {
		b.blockErr(cm)
		b.manual("no standard Datadog monitor form (%s) and no DDSQL draft either (%v)", why, err)
		return
	}
	cmp, ok := comparator(crit.Operator)
	if !ok {
		b.manual("unknown threshold operator %q", crit.Operator)
		return
	}
	b.res.Reasons = append(b.res.Reasons, PrefixDDSQL+"no standard Datadog monitor form ("+why+"); drafted as DDSQL")
	header := []string{
		fmt.Sprintf("-- Draft generated by o11y-migrate from New Relic condition %s %q. Not validated against Datadog.", b.rule.ID, b.rule.Name),
		"-- NRQL: " + strings.ReplaceAll(b.rule.NRQL, "\n", " "),
		fmt.Sprintf("-- Alert: evaluate over the last %s; critical when value %s %s (New Relic units, review scale).", w.Search(), cmp, fmtNum(crit.Value)),
	}
	if warn != nil {
		if wc, ok := comparator(warn.Operator); ok {
			header = append(header, fmt.Sprintf("-- Warning when value %s %s.", wc, fmtNum(warn.Value)))
		}
	}
	b.res.DDSQL = strings.Join(header, "\n") + "\n" + sql + "\n"
	b.res.DDSQLPlacement = DDSQLPlacementText
	m := &b.res.Monitor
	m.Type = "ddsql alert"
	m.Query = ""
	m.Options.Thresholds.Critical = fptr(crit.Value)
	if warn != nil {
		if wc, ok := comparator(warn.Operator); ok && wc == cmp && cmp != "==" && cmp != "!=" {
			m.Options.Thresholds.Warning = fptr(warn.Value)
		} else {
			b.warn("WARNING term dropped from the DDSQL draft (different operator or equality comparison)")
		}
	}
	b.note("DDSQL draft thresholds are the New Relic values, not converted; the draft is deployed by hand")
}
