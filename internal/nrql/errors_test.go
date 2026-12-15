package nrql

import (
	"errors"
	"strings"
	"testing"
)

func TestSyntaxErrorPositions(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		line, col int
		msg       string // substring
	}{
		{"empty input", ``, 1, 1, "expected SELECT or FROM"},
		{"whitespace only", "  \n  ", 2, 3, "expected SELECT or FROM"},
		{"not a query", `DELETE FROM Transaction`, 1, 1, "expected SELECT or FROM"},
		{"empty select list", `SELECT FROM Transaction`, 1, 8, "unexpected keyword 'FROM'"},
		{"missing FROM", `SELECT count(*) Transaction`, 1, 17, "expected FROM"},
		{"missing FROM at eof", `SELECT count(*)`, 1, 16, "expected FROM, found end of input"},
		{"missing event type", `SELECT count(*) FROM`, 1, 21, "expected an event type"},
		{"keyword as event type", `SELECT count(*) FROM WHERE a = 1`, 1, 22, "expected an event type"},
		{"missing select with from-first", `FROM Transaction WHERE a = 1`, 1, 29, "missing SELECT clause"},
		{"dangling where", `SELECT count(*) FROM Transaction WHERE`, 1, 39, "expected an expression"},
		{"dangling AND", `SELECT count(*) FROM T WHERE a = 1 AND`, 1, 39, "expected an expression"},
		{"unclosed paren", `SELECT count(* FROM Transaction`, 1, 16, "expected ')'"},
		{"unbalanced close paren", `SELECT count(*)) FROM Transaction`, 1, 16, "expected FROM"},
		{"unterminated string", "SELECT count(*)\nFROM Transaction\nWHERE appName = 'x", 3, 17, "unterminated string"},
		{"unterminated backtick", "SELECT count(*) FROM Transaction WHERE `abc = 1", 1, 40, "unterminated quoted identifier"},
		{"unterminated variable", `SELECT count(*) FROM T WHERE a = {{app`, 1, 34, "unterminated template variable"},
		{"bad character", `SELECT count(*) FROM Transaction WHERE a @ 1`, 1, 42, "unexpected character '@'"},
		{"double equals", `SELECT count(*) FROM T WHERE a == 1`, 1, 32, "use '='"},
		{"duplicate where", `SELECT count(*) FROM T WHERE a = 1 WHERE b = 2`, 1, 36, "duplicate WHERE"},
		{"duplicate since", `SELECT count(*) FROM T SINCE 1 day ago SINCE 2 days ago`, 1, 40, "duplicate SINCE"},
		{"unknown clause", `SELECT count(*) FROM T BANANA 1`, 1, 24, "unexpected 'BANANA'"},
		{"trailing junk", `SELECT count(*) FROM T WHERE a = 1 )`, 1, 36, "unexpected ')'"},
		{"missing ago", `SELECT count(*) FROM T SINCE 1 hour`, 1, 36, "expected 'ago'"},
		{"bad time unit", `SELECT count(*) FROM T SINCE 5 fortnights ago`, 1, 32, "expected a time unit"},
		{"bad since operand", `SELECT count(*) FROM T SINCE WHERE`, 1, 30, "expected a time"},
		{"limit not number", `SELECT count(*) FROM T LIMIT abc`, 1, 30, "expected a number after LIMIT"},
		{"limit fractional", `SELECT count(*) FROM T LIMIT 1.5`, 1, 30, "non-negative integer"},
		{"order without by", `SELECT count(*) FROM T ORDER name`, 1, 30, "expected BY"},
		{"timeseries bad", `SELECT count(*) FROM T TIMESERIES 5`, 1, 36, "expected a time unit"},
		{"with unknown", `SELECT count(*) FROM T WITH BANANA 'x'`, 1, 29, "expected TIMEZONE"},
		{"timezone not string", `SELECT count(*) FROM T WITH TIMEZONE UTC`, 1, 38, "quoted time zone"},
		{"compare without with", `SELECT count(*) FROM T COMPARE 1 day ago`, 1, 32, "expected WITH"},
		{"is without value", `SELECT count(*) FROM T WHERE a IS 5`, 1, 35, "expected NULL, TRUE or FALSE"},
		{"in without parens", `SELECT count(*) FROM T WHERE a IN 5`, 1, 35, "expected '('"},
		{"missing alias", `SELECT count(*) AS FROM T`, 1, 20, "expected an alias"},
		{"missing comma", `SELECT count(*) average(x) FROM T`, 1, 17, "expected FROM"},
		{"join without on", `SELECT count(*) FROM T JOIN (SELECT count(*) FROM U) WHERE a = 1`, 1, 54, "expected ON"},
		{"empty backticks", "SELECT count(*) FROM T WHERE `` = 1", 1, 30, "empty quoted identifier"},
		{"unterminated subquery", `SELECT count(*) FROM (SELECT count(*) FROM T`, 1, 45, "expected ')'"},
		{"error on line 2", "SELECT count(*)\nFROM T\nWHERE a = = 1", 3, 11, "expected an expression"},
		{"non-ascii column counts characters", "SELECT count(*) FROM T WHERE nämé = 'ü' @", 1, 41, "unexpected character"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Parse(tc.src)
			if err == nil {
				t.Fatalf("Parse(%q) succeeded: %s", tc.src, q)
			}
			if q != nil {
				t.Error("query must be nil on error")
			}
			var se *Error
			if !errors.As(err, &se) {
				t.Fatalf("want *Error, got %T: %v", err, err)
			}
			if se.Line != tc.line || se.Col != tc.col {
				t.Errorf("position = %d:%d, want %d:%d (%v)", se.Line, se.Col, tc.line, tc.col, err)
			}
			if !strings.Contains(se.Msg, tc.msg) {
				t.Errorf("message %q does not contain %q", se.Msg, tc.msg)
			}
			if !strings.Contains(err.Error(), "line") || !strings.Contains(err.Error(), "column") {
				t.Errorf("Error() should mention line and column: %q", err.Error())
			}
		})
	}
}

func TestUnsupported(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		construct string
		line, col int
	}{
		{"lookup", `SELECT count(*) FROM Transaction LOOKUP(myTable ON appName)`, "LOOKUP", 1, 34},
		{"lookup after facet", "SELECT count(*) FROM Transaction FACET name\nLOOKUP (t ON name)", "LOOKUP", 2, 1},
		{"show event types", `SHOW EVENT TYPES`, "SHOW", 1, 1},
		{"metric format", `SELECT count(*) FROM Metric WITH METRIC_FORMAT 'x'`, "WITH METRIC_FORMAT", 1, 29},
		{"scalar subquery", `SELECT (SELECT count(*) FROM Log) / count(*) FROM Transaction`, "scalar subquery", 1, 8},
		{"scalar subquery in where", `SELECT count(*) FROM T WHERE a > (SELECT average(a) FROM T)`, "scalar subquery", 1, 34},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Parse(tc.src)
			if err == nil {
				t.Fatalf("expected error, got %s", q)
			}
			var ue *UnsupportedError
			if !errors.As(err, &ue) {
				t.Fatalf("want *UnsupportedError, got %T: %v", err, err)
			}
			if q != nil {
				t.Error("query must be nil")
			}
			if ue.Construct != tc.construct || ue.Line != tc.line || ue.Col != tc.col {
				t.Errorf("got %q at %d:%d, want %q at %d:%d", ue.Construct, ue.Line, ue.Col, tc.construct, tc.line, tc.col)
			}
			if ue.Reason == "" || !strings.Contains(ue.Error(), "unsupported") {
				t.Errorf("unclear message: %v", ue)
			}
			var se *Error
			if errors.As(err, &se) {
				t.Error("an UnsupportedError must not also be a syntax *Error")
			}
		})
	}
}

func TestDeepNestingIsAnErrorNotAPanic(t *testing.T) {
	n := 5000
	for name, src := range map[string]string{
		"parens":    "SELECT " + strings.Repeat("(", n) + "1" + strings.Repeat(")", n) + " FROM T",
		"calls":     "SELECT " + strings.Repeat("abs(", n) + "1" + strings.Repeat(")", n) + " FROM T",
		"subquery":  strings.Repeat("SELECT a FROM (", n) + "SELECT a FROM T" + strings.Repeat(")", n),
		"not":       "SELECT a FROM T WHERE " + strings.Repeat("NOT ", n) + "a",
		"minus":     "SELECT " + strings.Repeat("-", n) + "a FROM T",
		"in-lists":  "SELECT a FROM T WHERE " + strings.Repeat("a IN (", n) + "1" + strings.Repeat(")", n),
		"joinchain": "SELECT a FROM T" + strings.Repeat(" JOIN (SELECT a FROM T) ON a", 50),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(src)
			if name == "joinchain" {
				if err != nil {
					t.Fatalf("flat joins should parse: %v", err)
				}
				return
			}
			var se *Error
			if !errors.As(err, &se) || !strings.Contains(se.Msg, "nested too deeply") {
				t.Fatalf("want nesting error, got %v", err)
			}
		})
	}
}

// Every prefix of every known-good query must yield a clean result, never an
// internal parser error (which is how a recovered panic is reported).
func TestTruncatedInputNeverPanics(t *testing.T) {
	for _, tc := range parseCases {
		for i := 0; i <= len(tc.src); i++ {
			_, err := Parse(tc.src[:i])
			if err != nil && strings.Contains(err.Error(), "internal parser error") {
				t.Fatalf("panic parsing %q: %v", tc.src[:i], err)
			}
		}
	}
}
