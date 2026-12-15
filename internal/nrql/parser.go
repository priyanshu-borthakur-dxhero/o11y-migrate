package nrql

import (
	"fmt"
	"strconv"
	"strings"
)

const maxDepth = 100

// reserved words cannot be used as bare attribute or event-type names (wrap
// them in backticks). Function names are never reserved.
var reserved = map[string]bool{
	"select": true, "from": true, "where": true, "facet": true, "limit": true,
	"since": true, "until": true, "timeseries": true, "compare": true, "with": true,
	"order": true, "offset": true, "as": true, "and": true, "or": true, "not": true,
	"like": true, "rlike": true, "in": true, "is": true, "join": true, "extrapolate": true,
}

// clauseKeywords can legitimately follow a clause operand.
var clauseKeywords = map[string]bool{
	"select": true, "from": true, "join": true, "inner": true, "left": true, "where": true,
	"facet": true, "order": true, "limit": true, "offset": true, "since": true,
	"until": true, "timeseries": true, "compare": true, "with": true,
	"extrapolate": true, "lookup": true,
}

func isReserved(word string) bool { return reserved[lowerASCII(word)] }

// Parse parses one NRQL query.
//
// On failure the returned *Query is nil and err is either a *Error (syntax
// error, with Line and Col) or an *UnsupportedError (valid NRQL this package
// does not model). Parse never panics.
func Parse(src string) (q *Query, err error) {
	defer func() {
		if r := recover(); r != nil {
			q = nil
			switch e := r.(type) {
			case *Error:
				err = e
			case *UnsupportedError:
				err = e
			default:
				err = &Error{Line: 1, Col: 1, Msg: fmt.Sprintf("internal parser error: %v", r)}
			}
		}
	}()
	p := &parser{src: src, toks: lex(src)}
	q = p.parseQuery(false)
	if p.cur().isPunct(";") {
		p.advance()
	}
	if t := p.cur(); t.kind != tEOF {
		p.fail(t, "unexpected %s after end of query", p.describe(t))
	}
	return q, nil
}

type parser struct {
	src   string
	toks  []token
	pos   int
	depth int
}

func (p *parser) cur() token { return p.toks[p.pos] }

func (p *parser) peek(n int) token {
	i := p.pos + n
	if i >= len(p.toks) {
		i = len(p.toks) - 1
	}
	return p.toks[i]
}

func (p *parser) advance() token {
	t := p.toks[p.pos]
	if t.kind != tEOF {
		p.pos++
	}
	return t
}

func (p *parser) acceptKw(kw string) bool {
	if p.cur().isKw(kw) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) acceptPunct(s string) bool {
	if p.cur().isPunct(s) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) expectKw(kw string) token {
	t := p.cur()
	if !t.isKw(kw) {
		p.fail(t, "expected %s, found %s", kw, p.describe(t))
	}
	return p.advance()
}

func (p *parser) expectPunct(s string) token {
	t := p.cur()
	if !t.isPunct(s) {
		p.fail(t, "expected '%s', found %s", s, p.describe(t))
	}
	return p.advance()
}

func (p *parser) describe(t token) string {
	if t.kind == tEOF {
		return "end of input"
	}
	return "'" + p.src[t.off:t.end] + "'"
}

func (p *parser) fail(t token, format string, args ...any) {
	panic(syntaxErr(p.src, t.off, format, args...))
}

func (p *parser) unsupported(t token, construct, reason string) {
	panic(unsupportedErr(p.src, t.off, construct, reason))
}

func (p *parser) enter(t token) {
	p.depth++
	if p.depth > maxDepth {
		p.fail(t, "query is nested too deeply")
	}
}

func (p *parser) leave() { p.depth-- }

// ---------------------------------------------------------------- queries

func (p *parser) parseQuery(nested bool) *Query {
	p.enter(p.cur())
	defer p.leave()

	q := &Query{}
	first := p.cur()
	switch {
	case first.isKw("SELECT"):
		p.advance()
		q.Select = p.parseSelectList()
		if t := p.cur(); !t.isKw("FROM") {
			p.fail(t, "expected FROM, found %s", p.describe(t))
		}
	case first.isKw("FROM"):
	case first.isKw("SHOW"):
		p.unsupported(first, "SHOW", "SHOW statements (event types, attributes) are not queries")
	default:
		p.fail(first, "expected SELECT or FROM, found %s", p.describe(first))
	}

	for {
		t := p.cur()
		if t.kind == tEOF || t.isPunct(";") || (nested && t.isPunct(")")) {
			break
		}
		p.parseClause(q, t)
	}

	if t := p.cur(); q.Select == nil {
		p.fail(t, "missing SELECT clause")
	} else if q.From == nil && q.FromSubquery == nil {
		p.fail(t, "missing FROM clause")
	}
	return q
}

func (p *parser) parseClause(q *Query, t token) {
	dup := func(name string, present bool) {
		if present {
			p.fail(t, "duplicate %s clause", name)
		}
	}
	switch {
	case t.isKw("SELECT"):
		dup("SELECT", q.Select != nil)
		p.advance()
		q.Select = p.parseSelectList()

	case t.isKw("FROM"):
		dup("FROM", q.From != nil || q.FromSubquery != nil)
		p.advance()
		p.parseFrom(q)

	case t.isKw("JOIN"), (t.isKw("INNER") || t.isKw("LEFT")) && p.peek(1).isKw("JOIN"):
		q.Joins = append(q.Joins, p.parseJoin())

	case t.isKw("WHERE"):
		dup("WHERE", q.Where != nil)
		p.advance()
		q.Where = p.parseExpr()

	case t.isKw("FACET"):
		dup("FACET", q.Facet != nil)
		p.advance()
		q.Facet = p.parseFacetList()

	case t.isKw("ORDER"):
		dup("ORDER BY", q.OrderBy != nil)
		p.advance()
		p.expectKw("BY")
		q.OrderBy = p.parseOrderBy()

	case t.isKw("LIMIT"):
		dup("LIMIT", q.Limit != nil)
		p.advance()
		if p.acceptKw("MAX") {
			q.Limit = &Limit{Max: true}
		} else {
			q.Limit = &Limit{N: p.parseInt("LIMIT")}
		}

	case t.isKw("OFFSET"):
		dup("OFFSET", q.Offset != nil)
		p.advance()
		n := p.parseInt("OFFSET")
		q.Offset = &n

	case t.isKw("SINCE"):
		dup("SINCE", q.Since != nil)
		p.advance()
		q.Since = p.parseTimeSpec()

	case t.isKw("UNTIL"):
		dup("UNTIL", q.Until != nil)
		p.advance()
		q.Until = p.parseTimeSpec()

	case t.isKw("TIMESERIES"):
		dup("TIMESERIES", q.Timeseries != nil)
		p.advance()
		q.Timeseries = p.parseTimeseries()

	case t.isKw("COMPARE"):
		dup("COMPARE WITH", q.CompareWith != nil)
		p.advance()
		p.expectKw("WITH")
		q.CompareWith = p.parseTimeSpec()

	case t.isKw("WITH"):
		p.advance()
		n := p.cur()
		switch {
		case n.isKw("TIMEZONE"):
			dup("WITH TIMEZONE", q.Timezone != "")
			p.advance()
			s := p.cur()
			if s.kind != tString || s.text == "" {
				p.fail(s, "expected a quoted time zone name after TIMEZONE, found %s", p.describe(s))
			}
			p.advance()
			q.Timezone = s.text
		case n.isKw("METRIC_FORMAT"):
			p.unsupported(t, "WITH METRIC_FORMAT", "metric-format queries are not supported")
		default:
			p.fail(n, "expected TIMEZONE after WITH, found %s", p.describe(n))
		}

	case t.isKw("EXTRAPOLATE"):
		dup("EXTRAPOLATE", q.Extrapolate)
		p.advance()
		q.Extrapolate = true

	case t.isKw("LOOKUP"):
		p.unsupported(t, "LOOKUP", "lookup-table enrichment has no Datadog query equivalent; translate by hand")

	default:
		p.fail(t, "unexpected %s; expected a clause such as WHERE, FACET, LIMIT, SINCE or TIMESERIES", p.describe(t))
	}
}

func (p *parser) parseSelectList() []SelectItem {
	var items []SelectItem
	for {
		it := SelectItem{Expr: p.parseExpr()}
		if p.acceptKw("AS") {
			it.Alias = p.parseAlias()
		}
		items = append(items, it)
		if !p.acceptPunct(",") {
			return items
		}
	}
}

func (p *parser) parseAlias() string {
	t := p.cur()
	if t.kind != tString && t.kind != tQIdent && !(t.kind == tIdent && !isReserved(t.text)) {
		p.fail(t, "expected an alias after AS, found %s", p.describe(t))
	}
	p.advance()
	return t.text
}

func (p *parser) parseFrom(q *Query) {
	if p.cur().isPunct("(") {
		open := p.advance()
		p.enter(open)
		q.FromSubquery = p.parseQuery(true)
		p.leave()
		p.expectPunct(")")
		return
	}
	for {
		t := p.cur()
		switch {
		case t.kind == tQIdent, t.kind == tIdent && !isReserved(t.text):
			q.From = append(q.From, t.text)
			p.advance()
		default:
			p.fail(t, "expected an event type name, found %s", p.describe(t))
		}
		if !p.acceptPunct(",") {
			return
		}
	}
}

func (p *parser) parseJoin() *Join {
	j := &Join{}
	if p.cur().isKw("INNER") {
		j.Kind = "INNER"
		p.advance()
	} else if p.cur().isKw("LEFT") {
		j.Kind = "LEFT"
		p.advance()
	}
	p.expectKw("JOIN")
	open := p.expectPunct("(")
	p.enter(open)
	j.Subquery = p.parseQuery(true)
	p.leave()
	p.expectPunct(")")
	p.expectKw("ON")
	j.On = p.parseExpr()
	return j
}

func (p *parser) parseFacetList() []FacetItem {
	var items []FacetItem
	for {
		it := FacetItem{Expr: p.parseExpr()}
		if p.acceptKw("AS") {
			it.Alias = p.parseAlias()
		}
		items = append(items, it)
		if !p.acceptPunct(",") {
			return items
		}
	}
}

func (p *parser) parseOrderBy() []OrderItem {
	var items []OrderItem
	for {
		it := OrderItem{Expr: p.parseExpr()}
		switch {
		case p.acceptKw("ASC"):
			it.Dir = "ASC"
		case p.acceptKw("DESC"):
			it.Dir = "DESC"
		}
		items = append(items, it)
		if !p.acceptPunct(",") {
			return items
		}
	}
}

func (p *parser) parseInt(clause string) int {
	t := p.cur()
	if t.kind != tNumber {
		p.fail(t, "expected a number after %s, found %s", clause, p.describe(t))
	}
	n, err := strconv.Atoi(t.text)
	if err != nil || n < 0 {
		p.fail(t, "expected a non-negative integer after %s, found %s", clause, p.describe(t))
	}
	p.advance()
	return n
}

// ------------------------------------------------------------ time clauses

func (p *parser) unitAt(t token) (string, bool) {
	if t.kind != tIdent {
		return "", false
	}
	u, ok := unitNames[lowerASCII(t.text)]
	return u, ok
}

// parseDuration parses "<number> <unit>".
func (p *parser) parseDuration() Duration {
	n := p.cur()
	if n.kind != tNumber {
		p.fail(n, "expected a duration such as '5 minutes', found %s", p.describe(n))
	}
	u := p.peek(1)
	unit, ok := p.unitAt(u)
	if !ok {
		p.fail(u, "expected a time unit (seconds, minutes, hours, days, weeks, ...) after %s, found %s", p.describe(n), p.describe(u))
	}
	v, err := strconv.ParseFloat(n.text, 64)
	if err != nil {
		p.fail(n, "invalid number %s", p.describe(n))
	}
	p.advance()
	p.advance()
	return Duration{Value: v, Unit: unit}
}

var namedTimes = map[string]bool{
	"now": true, "today": true, "yesterday": true, "tomorrow": true,
	"monday": true, "tuesday": true, "wednesday": true, "thursday": true,
	"friday": true, "saturday": true, "sunday": true,
}

func (p *parser) parseTimeSpec() *TimeSpec {
	t := p.cur()
	switch {
	case t.kind == tNumber:
		if _, ok := p.unitAt(p.peek(1)); !ok {
			if n := p.peek(1); n.kind == tIdent && !clauseKeywords[lowerASCII(n.text)] {
				p.fail(n, "expected a time unit (seconds, minutes, hours, days, weeks, ...) after %s, found %s", p.describe(t), p.describe(n))
			}
			p.advance()
			return &TimeSpec{Kind: TimeEpoch, Text: t.text}
		}
		ts := &TimeSpec{Kind: TimeAgo}
		for {
			ts.Ago = append(ts.Ago, p.parseDuration())
			if p.cur().kind == tNumber {
				continue
			}
			if p.cur().isKw("AND") && p.peek(1).kind == tNumber {
				p.advance()
				continue
			}
			break
		}
		if a := p.cur(); !a.isKw("AGO") {
			p.fail(a, "expected 'ago' after the duration, found %s", p.describe(a))
		}
		p.advance()
		return ts

	case t.kind == tString:
		p.advance()
		return &TimeSpec{Kind: TimeAbsolute, Text: t.text}

	case t.kind == tIdent && namedTimes[lowerASCII(t.text)]:
		p.advance()
		return &TimeSpec{Kind: TimeNamed, Name: lowerASCII(t.text)}

	case t.isKw("THIS") || t.isKw("LAST"):
		u := p.peek(1)
		unit, ok := p.unitAt(u)
		if !ok {
			p.fail(u, "expected a unit (day, week, month, quarter, year) after %s, found %s", p.describe(t), p.describe(u))
		}
		p.advance()
		p.advance()
		return &TimeSpec{Kind: TimeNamed, Name: lowerASCII(t.text) + " " + unit}
	}
	p.fail(t, "expected a time such as '1 hour ago', 'today' or a quoted timestamp, found %s", p.describe(t))
	return nil
}

func (p *parser) parseTimeseries() *Timeseries {
	ts := &Timeseries{}
	switch t := p.cur(); {
	case t.kind == tNumber:
		d := p.parseDuration()
		ts.Interval = &d
	case t.isKw("AUTO"):
		p.advance()
		ts.Auto = true
	case t.isKw("MAX"):
		p.advance()
		ts.Max = true
	default:
		ts.Auto = true // bare TIMESERIES
	}
	if p.acceptKw("SLIDE") {
		p.expectKw("BY")
		if p.acceptKw("AUTO") {
			ts.SlideAuto = true
		} else {
			d := p.parseDuration()
			ts.SlideBy = &d
		}
	}
	return ts
}

// ------------------------------------------------------------ expressions

func (p *parser) parseExpr() Expr {
	p.enter(p.cur())
	defer p.leave()
	return p.parseOr()
}

func (p *parser) parseOr() Expr {
	left := p.parseAnd()
	if !p.cur().isKw("OR") {
		return left
	}
	l := &Logical{Op: "OR", Operands: appendFlat(nil, "OR", left)}
	for p.acceptKw("OR") {
		l.Operands = appendFlat(l.Operands, "OR", p.parseAnd())
	}
	return l
}

func (p *parser) parseAnd() Expr {
	left := p.parseNot()
	if !p.cur().isKw("AND") {
		return left
	}
	l := &Logical{Op: "AND", Operands: appendFlat(nil, "AND", left)}
	for p.acceptKw("AND") {
		l.Operands = appendFlat(l.Operands, "AND", p.parseNot())
	}
	return l
}

// appendFlat appends e, splicing in its operands when e is the same logical operator.
func appendFlat(ops []Expr, op string, e Expr) []Expr {
	if l, ok := e.(*Logical); ok && l.Op == op {
		return append(ops, l.Operands...)
	}
	return append(ops, e)
}

func (p *parser) parseNot() Expr {
	if t := p.cur(); t.isKw("NOT") {
		p.advance()
		p.enter(t)
		defer p.leave()
		return &Not{X: p.parseNot()}
	}
	return p.parseComparison()
}

func (p *parser) parseComparison() Expr {
	left := p.parseAdditive()
	t := p.cur()

	if t.kind == tPunct {
		switch t.text {
		case "=", "!=", "<", ">", "<=", ">=", "<>":
			p.advance()
			op := t.text
			if op == "<>" {
				op = "!="
			}
			return &Comparison{Op: op, Left: left, Right: p.parseAdditive()}
		}
		return left
	}

	not := false
	if t.isKw("NOT") {
		n := p.peek(1)
		if !(n.isKw("LIKE") || n.isKw("RLIKE") || n.isKw("IN")) {
			return left
		}
		not = true
		p.advance()
		t = p.cur()
	}

	switch {
	case t.isKw("LIKE"), t.isKw("RLIKE"):
		p.advance()
		op := strings.ToUpper(t.text)
		if not {
			op = "NOT " + op
		}
		return &Comparison{Op: op, Left: left, Right: p.parseAdditive()}

	case t.isKw("IN"):
		p.advance()
		open := p.expectPunct("(")
		in := &In{X: left, Not: not}
		if n := p.cur(); n.isKw("SELECT") || n.isKw("FROM") {
			p.enter(open)
			in.Subquery = p.parseQuery(true)
			p.leave()
		} else {
			for {
				in.Values = append(in.Values, p.parseExpr())
				if !p.acceptPunct(",") {
					break
				}
			}
		}
		p.expectPunct(")")
		return in

	case t.isKw("IS"):
		p.advance()
		is := &Is{X: left}
		if p.acceptKw("NOT") {
			is.Not = true
		}
		v := p.cur()
		switch {
		case v.isKw("NULL"):
			is.Value = &Null{}
		case v.isKw("TRUE"):
			is.Value = &Bool{true}
		case v.isKw("FALSE"):
			is.Value = &Bool{false}
		default:
			p.fail(v, "expected NULL, TRUE or FALSE after IS, found %s", p.describe(v))
		}
		p.advance()
		return is
	}
	return left
}

func (p *parser) parseAdditive() Expr {
	left := p.parseMultiplicative()
	for {
		t := p.cur()
		if !(t.isPunct("+") || t.isPunct("-")) {
			return left
		}
		p.advance()
		left = &Binary{Op: t.text, Left: left, Right: p.parseMultiplicative()}
	}
}

func (p *parser) parseMultiplicative() Expr {
	left := p.parseUnary()
	for {
		t := p.cur()
		if !(t.isPunct("*") || t.isPunct("/") || t.isPunct("%")) {
			return left
		}
		p.advance()
		left = &Binary{Op: t.text, Left: left, Right: p.parseUnary()}
	}
}

func (p *parser) parseUnary() Expr {
	t := p.cur()
	if t.isPunct("-") {
		p.advance()
		p.enter(t)
		defer p.leave()
		x := p.parseUnary()
		if n, ok := x.(*Number); ok {
			if strings.HasPrefix(n.Text, "-") {
				return &Number{Text: n.Text[1:]}
			}
			return &Number{Text: "-" + n.Text}
		}
		return &Unary{Op: "-", X: x}
	}
	if t.isPunct("+") {
		p.advance()
		return p.parseUnary()
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() Expr {
	t := p.cur()
	switch t.kind {
	case tNumber:
		p.advance()
		return &Number{Text: t.text}
	case tString:
		p.advance()
		return &String{Value: t.text}
	case tRawString:
		p.advance()
		return &String{Value: t.text, Raw: true}
	case tVar:
		p.advance()
		return &Variable{Name: t.text}
	case tQIdent:
		p.advance()
		return &Ident{Name: t.text}
	case tIdent:
		switch lowerASCII(t.text) {
		case "true":
			p.advance()
			return &Bool{true}
		case "false":
			p.advance()
			return &Bool{false}
		case "null":
			p.advance()
			return &Null{}
		}
		if isReserved(t.text) {
			p.fail(t, "unexpected keyword %s; wrap attribute names that clash with keywords in backticks", p.describe(t))
		}
		if p.peek(1).isPunct("(") {
			return p.parseCall()
		}
		p.advance()
		return &Ident{Name: t.text}
	case tPunct:
		switch t.text {
		case "*":
			p.advance()
			return &Star{}
		case "(":
			p.advance()
			if n := p.cur(); n.isKw("SELECT") || n.isKw("FROM") {
				p.unsupported(t, "scalar subquery", "a subquery used as a value inside an expression is not supported; subqueries are only allowed in FROM, JOIN and IN")
			}
			p.enter(t)
			e := p.parseOr()
			p.leave()
			p.expectPunct(")")
			return e
		}
	}
	p.fail(t, "expected an expression, found %s", p.describe(t))
	return nil
}

func (p *parser) parseCall() Expr {
	name := p.advance()
	open := p.advance() // (
	p.enter(open)
	defer p.leave()
	call := &Call{Name: canonicalFunc(name.text)}
	if !p.cur().isPunct(")") {
		for {
			call.Args = append(call.Args, p.parseArg())
			if !p.acceptPunct(",") {
				break
			}
		}
	}
	p.expectPunct(")")
	return call
}

func (p *parser) parseArg() Expr {
	t := p.cur()
	switch {
	case t.isKw("WHERE"):
		p.advance()
		w := &WhereArg{Cond: p.parseExpr()}
		if p.acceptKw("AS") {
			w.Alias = p.parseAlias()
		}
		return w

	case t.kind == tNumber:
		if _, ok := p.unitAt(p.peek(1)); ok {
			return &DurationLit{p.parseDuration()}
		}

	case t.kind == tIdent && p.peek(1).isPunct(":") && !isReserved(t.text):
		p.advance()
		p.advance()
		return &NamedArg{Name: t.text, Value: p.parseExpr()}
	}
	return p.parseExpr()
}
