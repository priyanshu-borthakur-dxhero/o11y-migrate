// Package nrql is a lexer and recursive-descent parser for New Relic's query
// language (NRQL). It produces a small vendor-neutral AST that the translator
// (internal/translate/datadog) turns into Datadog queries, and a printer that
// re-emits normalized NRQL.
//
//	q, err := nrql.Parse(`SELECT percentile(duration, 95) FROM Transaction FACET name SINCE 1 hour ago`)
//	if err != nil {
//		var u *nrql.UnsupportedError
//		if errors.As(err, &u) { /* valid NRQL we do not model: mark the item "manual" */ }
//		var s *nrql.Error
//		if errors.As(err, &s) { /* malformed: s.Line, s.Col, s.Msg */ }
//	}
//	fmt.Println(q.String()) // normalized NRQL; Parse(q.String()) equals q
//
// # Errors
//
// Parse returns a nil *Query and one of two error types, both carrying the
// 1-based Line and Column (columns count characters) and the byte Offset:
//
//   - *Error: the text is not valid NRQL (or not valid for this parser).
//   - *UnsupportedError: the text is valid NRQL that is deliberately not
//     modelled. It names the Construct and a Reason. Nothing is ever dropped
//     silently; the construct either becomes an AST node or this error.
//
// Constructs that return *UnsupportedError:
//
//   - LOOKUP (lookup-table enrichment)
//   - SHOW statements (SHOW EVENT TYPES, ...)
//   - WITH METRIC_FORMAT
//   - a scalar subquery used as a value, e.g. SELECT (SELECT ...) / count(*)
//     (subqueries are accepted in FROM, JOIN and IN)
//
// Parse never panics; nesting deeper than 100 levels is a syntax error.
//
// # Grammar
//
// A query starts with SELECT or FROM (FROM Transaction SELECT count(*) is
// legal NRQL), and after FROM the remaining clauses may appear in any order,
// each at most once:
//
//	query   = "SELECT" items "FROM" source { clause }
//	source  = eventType {"," eventType} | "(" query ")"
//	clause  = [INNER|LEFT] "JOIN" "(" query ")" "ON" expr
//	        | "WHERE" expr
//	        | "FACET" expr ["AS" alias] {"," ...}
//	        | "ORDER" "BY" expr [ASC|DESC] {"," ...}
//	        | "LIMIT" (n | MAX) | "OFFSET" n
//	        | "SINCE" time | "UNTIL" time
//	        | "TIMESERIES" [AUTO | MAX | n unit] ["SLIDE" "BY" (AUTO | n unit)]
//	        | "COMPARE" "WITH" time
//	        | "WITH" "TIMEZONE" 'zone'
//	        | "EXTRAPOLATE"
//	time    = n unit [["and"] n unit]... "ago"   (30 minutes ago, 1 hour and 30 minutes ago)
//	        | now | today | yesterday | tomorrow | monday..sunday | (this|last) unit
//	        | 'quoted timestamp' | epoch-number
//
// Expressions, loosest to tightest: OR, AND, NOT, comparison (= != <> < > <=
// >= LIKE, NOT LIKE, RLIKE, NOT RLIKE, IN (...), NOT IN (...), IS [NOT]
// NULL/TRUE/FALSE), + -, * / %, unary minus, primary. Primaries are numbers,
// 'strings' or "strings", r'raw regex strings', true/false/null, {{template
// variables}}, attribute names (bare, dotted, or `backticked`), * and function
// calls.
//
// Keywords and function names are case-insensitive; attribute names, event
// type names and string contents are case-sensitive. Bare words that clash
// with keywords (select, from, where, facet, limit, since, until, timeseries,
// compare, with, order, offset, as, and, or, not, like, rlike, in, is, join,
// extrapolate) must be backticked when used as attribute or event-type names.
// String escapes: \\, \' and \" resolve to the character; any other backslash
// sequence (such as the regex \d) is kept verbatim.
//
// # AST
//
// The AST contains no source positions, so equal meaning means equal trees
// (use Equal). Optional parts are nil/zero when absent; slices are nil, never
// empty.
//
//	Query
//	  Select       []SelectItem{Expr, Alias}
//	  From         []string          event types (case preserved), or
//	  FromSubquery *Query            FROM (SELECT ...)
//	  Joins        []*Join{Kind "" | "INNER" | "LEFT", Subquery, On Expr}
//	  Where        Expr
//	  Facet        []FacetItem{Expr, Alias}   FACET CASES(...) is a Call "cases"
//	  OrderBy      []OrderItem{Expr, Dir "" | "ASC" | "DESC"}
//	  Limit        *Limit{Max, N}
//	  Offset       *int
//	  Since, Until *TimeSpec
//	  Timeseries   *Timeseries{Auto | Max | Interval *Duration, SlideBy *Duration, SlideAuto}
//	  CompareWith  *TimeSpec
//	  Timezone     string
//	  Extrapolate  bool
//
// A bare TIMESERIES is normalized to Auto. Durations use singular lower-case
// units (millisecond, second, minute, hour, day, week, month, quarter, year)
// whatever spelling was written ("mins", "DAYS"). TimeSpec has a Kind:
// TimeAgo (Ago []Duration, summed), TimeNamed (Name such as "today",
// "last week"), TimeAbsolute (Text, verbatim) or TimeEpoch (Text).
//
// Expr is implemented by these node types:
//
//	Ident{Name}                    attribute reference, backticks removed
//	Star{}                         * in SELECT * and count(*)
//	Number{Text}                   literal as written; Float() gives the value;
//	                               a leading minus is folded in ("-5")
//	String{Value, Raw}             escapes resolved; Raw for r'...'
//	Bool{Value}, Null{}
//	Variable{Name}                 {{name}} dashboard template variable
//	Unary{Op "-", X}               negation of a non-literal
//	Binary{Op + - * / %, Left, Right}
//	Comparison{Op, Left, Right}    Op: = != < > <= >= LIKE "NOT LIKE" RLIKE "NOT RLIKE"
//	Logical{Op AND|OR, Operands}   n-ary; same-operator chains are flattened
//	Not{X}
//	In{X, Not, Values | Subquery}
//	Is{X, Not, Value}              Value is *Null or *Bool
//	Call{Name, Args}               Name is canonical camel-case for known
//	                               functions (uniqueCount, percentile, ...)
//
// and three node types that only appear as function arguments:
//
//	WhereArg{Cond, Alias}          filter(agg, WHERE c); percentage(agg, WHERE c);
//	                               funnel(session, WHERE c AS 'step'); cases(WHERE c AS 'label')
//	NamedArg{Name, Value}          apdex(duration, t: 0.5)
//	DurationLit{Duration}          rate(count(*), 1 minute); derivative(x, 1 minute)
//
// Function calls are parsed generically: the parser accepts any name(args)
// and does not decide whether the translator supports it. Examples of the
// shapes the translator will see:
//
//	percentile(duration, 50, 95)   Call{percentile, [Ident duration, Number 50, Number 95]}
//	count(*)                       Call{count, [Star]}
//	histogram(duration, 10, 20)    Call{histogram, [Ident, Number, Number]}
//	filter(count(*), WHERE a = 1)  Call{filter, [Call count, WhereArg{Comparison}]}
//	uniqueCount(session)           Call{uniqueCount, [Ident session]}
//
// # Printing
//
// (*Query).String() and ExprString emit normalized NRQL: keywords upper-case,
// clauses in the fixed order SELECT, FROM, JOIN, WHERE, FACET, ORDER BY,
// LIMIT, OFFSET, SINCE, UNTIL, TIMESERIES, COMPARE WITH, WITH TIMEZONE,
// EXTRAPOLATE; strings single-quoted; aliases always quoted; attribute names
// backticked only when needed; parentheses only where precedence requires.
// Parse(q.String()) always equals q, and String is idempotent.
package nrql
