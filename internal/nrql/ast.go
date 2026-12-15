package nrql

import (
	"reflect"
	"strconv"
	"time"
)

// Query is one parsed NRQL query. Absent optional clauses are nil, false or
// the empty string; slices are nil (never empty) when absent. The AST carries
// no source positions, so two queries that mean the same thing compare equal
// with Equal regardless of formatting.
type Query struct {
	Select []SelectItem

	// Exactly one of From / FromSubquery is set.
	From         []string // event types, e.g. ["Transaction", "Span"]
	FromSubquery *Query   // FROM (SELECT ...)

	Joins       []*Join
	Where       Expr // nil if absent
	Facet       []FacetItem
	OrderBy     []OrderItem
	Limit       *Limit
	Offset      *int
	Since       *TimeSpec
	Until       *TimeSpec
	Timeseries  *Timeseries
	CompareWith *TimeSpec
	Timezone    string // WITH TIMEZONE 'x'
	Extrapolate bool
}

// Equal reports whether two queries have identical ASTs.
func Equal(a, b *Query) bool { return reflect.DeepEqual(a, b) }

// SelectItem is one entry of the SELECT list.
type SelectItem struct {
	Expr  Expr
	Alias string // AS 'alias'; "" if none
}

// FacetItem is one FACET expression. FACET CASES(...) is an Expr that is a
// *Call named "cases" whose arguments are *WhereArg.
type FacetItem struct {
	Expr  Expr
	Alias string
}

// OrderItem is one ORDER BY entry. Dir is "", "ASC" or "DESC".
type OrderItem struct {
	Expr Expr
	Dir  string
}

// Limit is LIMIT n or LIMIT MAX.
type Limit struct {
	Max bool
	N   int
}

// Join is [INNER|LEFT] JOIN (subquery) ON <expr>. Kind is "", "INNER" or "LEFT".
// On is the raw ON expression, usually a *Comparison of two attributes or a
// single *Ident.
type Join struct {
	Kind     string
	Subquery *Query
	On       Expr
}

// Timeseries is the TIMESERIES clause. A bare "TIMESERIES" is normalized to
// Auto. Exactly one of Auto, Max, Interval is set.
type Timeseries struct {
	Auto      bool
	Max       bool
	Interval  *Duration
	SlideBy   *Duration // SLIDE BY <duration>
	SlideAuto bool      // SLIDE BY AUTO
}

// Duration is a number of time units. Unit is always the singular lower-case
// name: millisecond, second, minute, hour, day, week, month, quarter, year.
type Duration struct {
	Value float64
	Unit  string
}

// Std converts to a time.Duration. ok is false for calendar units whose
// length varies (month, quarter, year).
func (d Duration) Std() (td time.Duration, ok bool) {
	var u time.Duration
	switch d.Unit {
	case "millisecond":
		u = time.Millisecond
	case "second":
		u = time.Second
	case "minute":
		u = time.Minute
	case "hour":
		u = time.Hour
	case "day":
		u = 24 * time.Hour
	case "week":
		u = 7 * 24 * time.Hour
	default:
		return 0, false
	}
	return time.Duration(d.Value * float64(u)), true
}

// TimeKind says which form a TimeSpec takes.
type TimeKind string

const (
	TimeAgo      TimeKind = "ago"      // 30 minutes ago, 1 hour and 30 minutes ago
	TimeNamed    TimeKind = "named"    // now, today, yesterday, this week, last month, monday ...
	TimeAbsolute TimeKind = "absolute" // '2024-01-01 00:00:00' (quoted text kept verbatim)
	TimeEpoch    TimeKind = "epoch"    // 1700000000 (seconds or milliseconds, as written)
)

// TimeSpec is the operand of SINCE, UNTIL and COMPARE WITH.
type TimeSpec struct {
	Kind TimeKind
	Ago  []Duration // TimeAgo: one or more durations that are summed
	Name string     // TimeNamed: lower-case, e.g. "today", "last week"
	Text string     // TimeAbsolute: the string; TimeEpoch: the number text
}

// Expr is any expression node: value expressions, conditions and the
// special function arguments. The concrete types are Ident, Star, Number,
// String, Bool, Null, Variable, Unary, Binary, Comparison, Logical, Not, In,
// Is, Call, WhereArg, NamedArg and DurationLit.
type Expr interface{ exprNode() }

// Ident is an attribute reference (backticks already removed). Case-sensitive.
type Ident struct{ Name string }

// Star is the bare * of SELECT * and count(*).
type Star struct{}

// Number is a numeric literal. Text is the literal as written (a leading "-"
// is folded in); use Float for its value.
type Number struct{ Text string }

// Float returns the numeric value of the literal.
func (n *Number) Float() float64 {
	f, _ := strconv.ParseFloat(n.Text, 64)
	return f
}

// String is a string literal with escapes resolved. Raw is true for r'...'
// regex strings (no escape processing).
type String struct {
	Value string
	Raw   bool
}

// Bool is true or false.
type Bool struct{ Value bool }

// Null is the NULL literal (only appears as an operand of IS or comparisons).
type Null struct{}

// Variable is a dashboard template variable, {{name}}.
type Variable struct{ Name string }

// Unary is arithmetic negation of a non-literal operand (-x). Negated number
// literals are folded into Number.
type Unary struct {
	Op string // "-"
	X  Expr
}

// Binary is arithmetic: Op is one of + - * / %. Left associative.
type Binary struct {
	Op          string
	Left, Right Expr
}

// Comparison is Left Op Right where Op is one of
// = != < > <= >= LIKE "NOT LIKE" RLIKE "NOT RLIKE". ("<>" is normalized to "!=".)
type Comparison struct {
	Op          string
	Left, Right Expr
}

// Logical is an n-ary AND / OR (Op is "AND" or "OR"). Nested chains of the
// same operator are flattened, so a AND (b AND c) has three operands.
type Logical struct {
	Op       string
	Operands []Expr
}

// Not is logical negation.
type Not struct{ X Expr }

// In is X [NOT] IN (Values...) or X [NOT] IN (subquery).
type In struct {
	X        Expr
	Not      bool
	Values   []Expr
	Subquery *Query
}

// Is is X IS [NOT] NULL / TRUE / FALSE. Value is *Null or *Bool.
type Is struct {
	X     Expr
	Not   bool
	Value Expr
}

// Call is a function call. Name is canonical camel-case for known NRQL
// functions (uniqueCount, percentile, ...) and as written otherwise; compare
// with strings.EqualFold to be safe. Args may contain *WhereArg, *NamedArg and
// *DurationLit in addition to ordinary expressions.
type Call struct {
	Name string
	Args []Expr
}

// WhereArg is a "WHERE cond [AS 'label']" argument, as in filter(), percentage(),
// funnel() and FACET CASES().
type WhereArg struct {
	Cond  Expr
	Alias string
}

// NamedArg is a "name: value" argument, e.g. apdex(duration, t: 0.5).
type NamedArg struct {
	Name  string
	Value Expr
}

// DurationLit is a duration argument such as the "1 minute" in rate(count(*), 1 minute).
type DurationLit struct{ Duration }

func (*Ident) exprNode()       {}
func (*Star) exprNode()        {}
func (*Number) exprNode()      {}
func (*String) exprNode()      {}
func (*Bool) exprNode()        {}
func (*Null) exprNode()        {}
func (*Variable) exprNode()    {}
func (*Unary) exprNode()       {}
func (*Binary) exprNode()      {}
func (*Comparison) exprNode()  {}
func (*Logical) exprNode()     {}
func (*Not) exprNode()         {}
func (*In) exprNode()          {}
func (*Is) exprNode()          {}
func (*Call) exprNode()        {}
func (*WhereArg) exprNode()    {}
func (*NamedArg) exprNode()    {}
func (*DurationLit) exprNode() {}

// unitNames maps accepted spellings to the canonical singular unit.
var unitNames = map[string]string{
	"millisecond": "millisecond", "milliseconds": "millisecond", "ms": "millisecond",
	"second": "second", "seconds": "second", "sec": "second", "secs": "second",
	"minute": "minute", "minutes": "minute", "min": "minute", "mins": "minute",
	"hour": "hour", "hours": "hour", "hr": "hour", "hrs": "hour",
	"day": "day", "days": "day",
	"week": "week", "weeks": "week",
	"month": "month", "months": "month",
	"quarter": "quarter", "quarters": "quarter",
	"year": "year", "years": "year",
}

// knownFuncs maps lower-case names to canonical spelling.
var knownFuncs = func() map[string]string {
	m := map[string]string{}
	for _, n := range []string{
		"count", "uniqueCount", "uniques", "average", "sum", "max", "min", "latest",
		"earliest", "median", "percentile", "percentage", "rate", "apdex", "histogram",
		"funnel", "stddev", "stdvar", "filter", "cases", "if", "round", "floor", "ceil",
		"abs", "sqrt", "pow", "exp", "ln", "log", "log2", "log10", "clamp_max",
		"clamp_min", "numeric", "string", "length", "capture", "aparse", "jparse",
		"getField", "keyset", "derivative", "cdfPercentage", "bucketPercentile",
		"buckets", "hourOf", "dayOfWeekOf", "dateOf", "monthOf", "weekOf", "yearOf",
		"minuteOf", "secondOf", "dateTimeOf", "predictLinear", "eventType", "mapKeys",
		"substring", "concat", "lower", "upper", "position",
	} {
		m[lowerASCII(n)] = n
	}
	return m
}()

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func canonicalFunc(name string) string {
	if c, ok := knownFuncs[lowerASCII(name)]; ok {
		return c
	}
	return name
}
