package nrql

import (
	"strconv"
	"strings"
)

// String re-emits the query as normalized NRQL: keywords upper-case, clauses
// in a fixed order (SELECT, FROM, JOIN, WHERE, FACET, ORDER BY, LIMIT, OFFSET,
// SINCE, UNTIL, TIMESERIES, COMPARE WITH, WITH TIMEZONE, EXTRAPOLATE), strings
// single-quoted, aliases always quoted, parentheses only where precedence
// needs them. Parsing the result yields an AST equal to q.
func (q *Query) String() string {
	var b strings.Builder
	writeQuery(&b, q)
	return b.String()
}

// ExprString renders a single expression as NRQL.
func ExprString(e Expr) string {
	var b strings.Builder
	writeExpr(&b, e, 0)
	return b.String()
}

func writeQuery(b *strings.Builder, q *Query) {
	b.WriteString("SELECT ")
	for i, it := range q.Select {
		if i > 0 {
			b.WriteString(", ")
		}
		writeExpr(b, it.Expr, 0)
		writeAlias(b, it.Alias)
	}
	b.WriteString(" FROM ")
	if q.FromSubquery != nil {
		b.WriteByte('(')
		writeQuery(b, q.FromSubquery)
		b.WriteByte(')')
	} else {
		for i, ev := range q.From {
			if i > 0 {
				b.WriteString(", ")
			}
			writeIdent(b, ev)
		}
	}
	for _, j := range q.Joins {
		b.WriteByte(' ')
		if j.Kind != "" {
			b.WriteString(j.Kind + " ")
		}
		b.WriteString("JOIN (")
		writeQuery(b, j.Subquery)
		b.WriteString(") ON ")
		writeExpr(b, j.On, 0)
	}
	if q.Where != nil {
		b.WriteString(" WHERE ")
		writeExpr(b, q.Where, 0)
	}
	if len(q.Facet) > 0 {
		b.WriteString(" FACET ")
		for i, f := range q.Facet {
			if i > 0 {
				b.WriteString(", ")
			}
			writeExpr(b, f.Expr, 0)
			writeAlias(b, f.Alias)
		}
	}
	if len(q.OrderBy) > 0 {
		b.WriteString(" ORDER BY ")
		for i, o := range q.OrderBy {
			if i > 0 {
				b.WriteString(", ")
			}
			writeExpr(b, o.Expr, 0)
			if o.Dir != "" {
				b.WriteString(" " + o.Dir)
			}
		}
	}
	if q.Limit != nil {
		if q.Limit.Max {
			b.WriteString(" LIMIT MAX")
		} else {
			b.WriteString(" LIMIT " + strconv.Itoa(q.Limit.N))
		}
	}
	if q.Offset != nil {
		b.WriteString(" OFFSET " + strconv.Itoa(*q.Offset))
	}
	if q.Since != nil {
		b.WriteString(" SINCE ")
		writeTimeSpec(b, q.Since)
	}
	if q.Until != nil {
		b.WriteString(" UNTIL ")
		writeTimeSpec(b, q.Until)
	}
	if ts := q.Timeseries; ts != nil {
		b.WriteString(" TIMESERIES")
		switch {
		case ts.Max:
			b.WriteString(" MAX")
		case ts.Interval != nil:
			b.WriteByte(' ')
			writeDuration(b, *ts.Interval)
		default:
			b.WriteString(" AUTO")
		}
		switch {
		case ts.SlideAuto:
			b.WriteString(" SLIDE BY AUTO")
		case ts.SlideBy != nil:
			b.WriteString(" SLIDE BY ")
			writeDuration(b, *ts.SlideBy)
		}
	}
	if q.CompareWith != nil {
		b.WriteString(" COMPARE WITH ")
		writeTimeSpec(b, q.CompareWith)
	}
	if q.Timezone != "" {
		b.WriteString(" WITH TIMEZONE ")
		writeString(b, q.Timezone, false)
	}
	if q.Extrapolate {
		b.WriteString(" EXTRAPOLATE")
	}
}

func writeAlias(b *strings.Builder, alias string) {
	if alias != "" {
		b.WriteString(" AS ")
		writeString(b, alias, false)
	}
}

func writeDuration(b *strings.Builder, d Duration) {
	b.WriteString(strconv.FormatFloat(d.Value, 'f', -1, 64))
	b.WriteByte(' ')
	b.WriteString(d.Unit)
	if d.Value != 1 {
		b.WriteByte('s')
	}
}

func writeTimeSpec(b *strings.Builder, t *TimeSpec) {
	switch t.Kind {
	case TimeAgo:
		for i, d := range t.Ago {
			if i > 0 {
				b.WriteString(" and ")
			}
			writeDuration(b, d)
		}
		b.WriteString(" ago")
	case TimeNamed:
		b.WriteString(t.Name)
	case TimeAbsolute:
		writeString(b, t.Text, false)
	case TimeEpoch:
		b.WriteString(t.Text)
	}
}

func writeString(b *strings.Builder, s string, raw bool) {
	if raw {
		q := "'"
		if strings.Contains(s, "'") {
			q = `"`
		}
		b.WriteString("r" + q + s + q)
		return
	}
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '\'' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('\'')
}

func isBareIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !isIdentStart(r) {
				return false
			}
		} else if !isIdentPart(r) {
			return false
		}
	}
	switch lowerASCII(s) {
	case "true", "false", "null":
		return false
	}
	return !isReserved(s)
}

func writeIdent(b *strings.Builder, s string) {
	if isBareIdent(s) {
		b.WriteString(s)
		return
	}
	b.WriteByte('`')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '`' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('`')
}

// Precedence levels, loosest to tightest.
const (
	precOr = iota + 1
	precAnd
	precNot
	precCmp
	precAdd
	precMul
	precUnary
	precAtom
)

func precOf(e Expr) int {
	switch n := e.(type) {
	case *Logical:
		if n.Op == "OR" {
			return precOr
		}
		return precAnd
	case *Not:
		return precNot
	case *Comparison, *In, *Is:
		return precCmp
	case *Binary:
		if n.Op == "+" || n.Op == "-" {
			return precAdd
		}
		return precMul
	case *Unary:
		return precUnary
	}
	return precAtom
}

// writeExpr writes e, parenthesizing it if it binds looser than min.
func writeExpr(b *strings.Builder, e Expr, min int) {
	if precOf(e) < min {
		b.WriteByte('(')
		writeExpr(b, e, 0)
		b.WriteByte(')')
		return
	}
	switch n := e.(type) {
	case *Ident:
		writeIdent(b, n.Name)
	case *Star:
		b.WriteByte('*')
	case *Number:
		b.WriteString(n.Text)
	case *String:
		writeString(b, n.Value, n.Raw)
	case *Bool:
		if n.Value {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case *Null:
		b.WriteString("NULL")
	case *Variable:
		b.WriteString("{{" + n.Name + "}}")
	case *Unary:
		b.WriteString(n.Op)
		writeExpr(b, n.X, precUnary)
	case *Binary:
		p := precOf(n)
		writeExpr(b, n.Left, p)
		b.WriteString(" " + n.Op + " ")
		writeExpr(b, n.Right, p+1)
	case *Comparison:
		writeExpr(b, n.Left, precAdd)
		b.WriteString(" " + n.Op + " ")
		writeExpr(b, n.Right, precAdd)
	case *Logical:
		p := precOf(n)
		for i, o := range n.Operands {
			if i > 0 {
				b.WriteString(" " + n.Op + " ")
			}
			writeExpr(b, o, p+1)
		}
	case *Not:
		b.WriteString("NOT ")
		writeExpr(b, n.X, precNot)
	case *In:
		writeExpr(b, n.X, precAdd)
		if n.Not {
			b.WriteString(" NOT")
		}
		b.WriteString(" IN (")
		if n.Subquery != nil {
			writeQuery(b, n.Subquery)
		}
		for i, v := range n.Values {
			if i > 0 {
				b.WriteString(", ")
			}
			writeExpr(b, v, 0)
		}
		b.WriteByte(')')
	case *Is:
		writeExpr(b, n.X, precAdd)
		b.WriteString(" IS ")
		if n.Not {
			b.WriteString("NOT ")
		}
		writeExpr(b, n.Value, 0)
	case *Call:
		b.WriteString(n.Name)
		b.WriteByte('(')
		for i, a := range n.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			writeExpr(b, a, 0)
		}
		b.WriteByte(')')
	case *WhereArg:
		b.WriteString("WHERE ")
		writeExpr(b, n.Cond, 0)
		writeAlias(b, n.Alias)
	case *NamedArg:
		b.WriteString(n.Name + ": ")
		writeExpr(b, n.Value, 0)
	case *DurationLit:
		writeDuration(b, n.Duration)
	}
}
