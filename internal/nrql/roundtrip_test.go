package nrql

import (
	"bufio"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkRoundTrip asserts parse -> String -> parse yields an equal AST and
// that String is a fixed point.
func checkRoundTrip(t testing.TB, src string) bool {
	t.Helper()
	q1, err := Parse(src)
	if err != nil {
		t.Errorf("Parse(%q): %v", src, err)
		return false
	}
	s1 := q1.String()
	q2, err := Parse(s1)
	if err != nil {
		t.Errorf("re-parse of normalized form failed\n  src:  %s\n  norm: %s\n  err:  %v", src, s1, err)
		return false
	}
	if !Equal(q1, q2) {
		t.Errorf("AST changed across round trip\n  src:   %s\n  norm1: %s\n  norm2: %s", src, s1, q2.String())
		return false
	}
	if s2 := q2.String(); s1 != s2 {
		t.Errorf("String not idempotent\n  1: %s\n  2: %s", s1, s2)
		return false
	}
	return true
}

func TestRoundTripTable(t *testing.T) {
	for _, tc := range parseCases {
		checkRoundTrip(t, tc.src)
	}
}

// ---- random AST generator: exercises the printer's parenthesization ----

type gen struct{ r *rand.Rand }

var genIdents = []string{"duration", "appName", "a.b.c", "custom attr", "order", "tags.aws:region", "x1", "_y", "true", "Ünï"}
var genEvents = []string{"Transaction", "Log", "My Event", "PageView"}
var genFuncs = []string{"average", "count", "sum", "max", "percentile", "round", "if", "myCustomFn"}

func (g *gen) pick(s []string) string { return s[g.r.Intn(len(s))] }

func (g *gen) atom() Expr {
	switch g.r.Intn(9) {
	case 0:
		return &Ident{Name: g.pick(genIdents)}
	case 1:
		return &Number{Text: g.pick([]string{"1", "0.5", "-3", "1e6", "250", "-0.25"})}
	case 2:
		return &String{Value: g.pick([]string{"abc", "it's", `back\slash`, "%x%", ""})}
	case 3:
		return &Variable{Name: g.pick([]string{"app", "host"})}
	case 4:
		return &Bool{Value: g.r.Intn(2) == 0}
	case 5:
		return &Star{}
	default:
		return &Ident{Name: g.pick(genIdents[:5])}
	}
}

func (g *gen) value(depth int) Expr {
	if depth <= 0 {
		return g.atom()
	}
	switch g.r.Intn(6) {
	case 0, 1:
		return &Binary{Op: g.pick([]string{"+", "-", "*", "/", "%"}), Left: g.value(depth - 1), Right: g.value(depth - 1)}
	case 2:
		x := g.value(depth - 1)
		if _, ok := x.(*Number); ok {
			return x // the parser folds -literal, so Unary(Number) is not normal form
		}
		return &Unary{Op: "-", X: x}
	case 3:
		c := &Call{Name: g.pick(genFuncs)}
		for i, n := 0, g.r.Intn(4); i < n; i++ {
			c.Args = append(c.Args, g.arg(depth-1))
		}
		return c
	default:
		return g.atom()
	}
}

func (g *gen) arg(depth int) Expr {
	switch g.r.Intn(8) {
	case 0:
		return &WhereArg{Cond: g.cond(depth), Alias: g.pick([]string{"", "slow", "a b"})}
	case 1:
		return &DurationLit{Duration{Value: float64(1 + g.r.Intn(30)), Unit: g.pick([]string{"second", "minute", "hour", "day"})}}
	case 2:
		return &NamedArg{Name: "t", Value: g.value(depth)}
	}
	return g.value(depth)
}

func (g *gen) cond(depth int) Expr {
	if depth <= 0 {
		return &Comparison{Op: "=", Left: &Ident{Name: g.pick(genIdents)}, Right: g.atom()}
	}
	switch g.r.Intn(8) {
	case 0:
		return &Comparison{Op: g.pick([]string{"=", "!=", "<", ">", "<=", ">=", "LIKE", "NOT LIKE", "RLIKE", "NOT RLIKE"}), Left: g.value(depth - 1), Right: g.value(depth - 1)}
	case 1:
		return &Comparison{Op: "=", Left: g.cond(depth - 1), Right: g.atom()} // forces parens
	case 2, 3:
		op := g.pick([]string{"AND", "OR"})
		l := &Logical{Op: op}
		for i, n := 0, 2+g.r.Intn(2); i < n; i++ {
			c := g.cond(depth - 1)
			if cl, ok := c.(*Logical); ok && cl.Op == op {
				c = &Not{X: c} // keep normal form: same-op chains are flattened by the parser
			}
			l.Operands = append(l.Operands, c)
		}
		return l
	case 4:
		return &Not{X: g.cond(depth - 1)}
	case 5:
		in := &In{X: g.value(depth - 1), Not: g.r.Intn(2) == 0}
		for i, n := 0, 1+g.r.Intn(3); i < n; i++ {
			in.Values = append(in.Values, g.atom())
		}
		return in
	case 6:
		var v Expr = &Null{}
		if g.r.Intn(2) == 0 {
			v = &Bool{Value: g.r.Intn(2) == 0}
		}
		return &Is{X: g.value(depth - 1), Not: g.r.Intn(2) == 0, Value: v}
	}
	return &Comparison{Op: "=", Left: g.value(depth - 1), Right: g.value(depth - 1)}
}

func (g *gen) timeSpec() *TimeSpec {
	switch g.r.Intn(4) {
	case 0:
		return &TimeSpec{Kind: TimeNamed, Name: g.pick([]string{"now", "today", "yesterday", "last week", "monday"})}
	case 1:
		return &TimeSpec{Kind: TimeAbsolute, Text: "2024-01-01 00:00:00"}
	case 2:
		return &TimeSpec{Kind: TimeEpoch, Text: "1700000000"}
	}
	ts := &TimeSpec{Kind: TimeAgo}
	for i, n := 0, 1+g.r.Intn(2); i < n; i++ {
		ts.Ago = append(ts.Ago, Duration{Value: float64(1 + g.r.Intn(60)), Unit: g.pick([]string{"minute", "hour", "day", "week"})})
	}
	return ts
}

func (g *gen) query(depth int) *Query {
	q := &Query{}
	for i, n := 0, 1+g.r.Intn(3); i < n; i++ {
		it := SelectItem{Expr: g.value(depth)}
		if g.r.Intn(3) == 0 {
			it.Alias = g.pick([]string{"p95", "Error %", "it's"})
		}
		q.Select = append(q.Select, it)
	}
	if depth > 0 && g.r.Intn(5) == 0 {
		q.FromSubquery = g.query(depth - 1)
	} else {
		for i, n := 0, 1+g.r.Intn(2); i < n; i++ {
			q.From = append(q.From, g.pick(genEvents))
		}
	}
	if depth > 0 && g.r.Intn(6) == 0 {
		q.Joins = append(q.Joins, &Join{Kind: g.pick([]string{"", "INNER", "LEFT"}), Subquery: g.query(depth - 1), On: g.cond(1)})
	}
	if g.r.Intn(2) == 0 {
		q.Where = g.cond(depth)
	}
	if g.r.Intn(3) == 0 {
		q.Facet = []FacetItem{{Expr: g.value(1), Alias: g.pick([]string{"", "f"})}}
	}
	if g.r.Intn(4) == 0 {
		q.OrderBy = []OrderItem{{Expr: g.value(1), Dir: g.pick([]string{"", "ASC", "DESC"})}}
	}
	if g.r.Intn(3) == 0 {
		q.Limit = &Limit{N: g.r.Intn(1000)}
		if g.r.Intn(3) == 0 {
			q.Limit = &Limit{Max: true}
		}
	}
	if g.r.Intn(5) == 0 {
		n := g.r.Intn(50)
		q.Offset = &n
	}
	if g.r.Intn(2) == 0 {
		q.Since = g.timeSpec()
	}
	if g.r.Intn(4) == 0 {
		q.Until = g.timeSpec()
	}
	if g.r.Intn(3) == 0 {
		ts := &Timeseries{}
		switch g.r.Intn(3) {
		case 0:
			ts.Auto = true
		case 1:
			ts.Max = true
		default:
			ts.Interval = &Duration{Value: float64(1 + g.r.Intn(30)), Unit: g.pick([]string{"minute", "hour", "day"})}
		}
		switch g.r.Intn(3) {
		case 0:
			ts.SlideAuto = true
		case 1:
			ts.SlideBy = &Duration{Value: 1, Unit: "minute"}
		}
		q.Timeseries = ts
	}
	if g.r.Intn(5) == 0 {
		q.CompareWith = &TimeSpec{Kind: TimeAgo, Ago: []Duration{{Value: 1, Unit: "week"}}}
	}
	if g.r.Intn(6) == 0 {
		q.Timezone = "America/New_York"
	}
	q.Extrapolate = g.r.Intn(6) == 0
	return q
}

// TestRoundTripGenerated prints random ASTs (in parser normal form) and checks
// that parsing them back gives exactly the same AST.
func TestRoundTripGenerated(t *testing.T) {
	g := &gen{r: rand.New(rand.NewSource(20261210))}
	const n = 3000
	for i := 0; i < n; i++ {
		want := g.query(3)
		src := want.String()
		got, err := Parse(src)
		if err != nil {
			t.Fatalf("case %d: Parse(%q): %v", i, src, err)
		}
		if !Equal(want, got) {
			t.Fatalf("case %d: AST differs after String -> Parse\n  printed: %s\n  reprint: %s", i, src, got.String())
		}
	}
}

// ---- optional quickstarts corpus ----

func TestQuickstartParseRate(t *testing.T) {
	path := filepath.Join("testdata", "quickstart-queries.txt")
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("%s not present; skipping parse-rate report", path)
	}
	defer f.Close()

	var total, parsed, unsupported, roundTripBad int
	failures := map[string]int{}
	var samples []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		total++
		q, err := Parse(line)
		switch e := err.(type) {
		case nil:
			parsed++
			if q2, err2 := Parse(q.String()); err2 != nil || !Equal(q, q2) {
				roundTripBad++
				t.Errorf("round-trip failure on corpus query: %s", line)
			}
		case *UnsupportedError:
			unsupported++
			failures["unsupported: "+e.Construct]++
		case *Error:
			failures[e.Msg]++
			if len(samples) < 15 {
				samples = append(samples, line+"\n      -> "+e.Error())
			}
		default:
			t.Errorf("unexpected error type %T", err)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Skip("corpus is empty")
	}
	t.Logf("quickstart parse rate: %d/%d = %.1f%% parsed (%d unsupported, %d round-trip failures)",
		parsed, total, 100*float64(parsed)/float64(total), unsupported, roundTripBad)
	for msg, n := range failures {
		t.Logf("  %4d x %s", n, msg)
	}
	for _, s := range samples {
		t.Logf("  sample failure: %s", s)
	}
}
