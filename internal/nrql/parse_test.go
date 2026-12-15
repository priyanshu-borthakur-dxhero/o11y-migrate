package nrql

import "testing"

// parseCases pairs real-world style NRQL with its normalized form. An empty
// want means the query is already normalized.
var parseCases = []struct{ name, src, want string }{
	{"count", `SELECT count(*) FROM Transaction`, ""},
	{"lowercase keywords", `select count(*) from Transaction since 1 hour ago`, `SELECT count(*) FROM Transaction SINCE 1 hour ago`},
	{"mixed-case keywords and function", `SeLeCt CoUnT(*) FrOm Transaction WhErE appName = 'A'`, `SELECT count(*) FROM Transaction WHERE appName = 'A'`},
	{"p95 facet timeseries compare",
		`SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'checkout' FACET name TIMESERIES 5 minutes SINCE 1 hour ago COMPARE WITH 1 week ago`,
		`SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'checkout' FACET name SINCE 1 hour ago TIMESERIES 5 minutes COMPARE WITH 1 week ago`},
	{"error percent via filter",
		`SELECT filter(count(*), WHERE error IS true) / count(*) * 100 AS 'Error %' FROM Transaction`, ""},
	{"uniqueCount", `SELECT uniqueCount(session) FROM PageView`, ""},
	{"uniqueCount any case", `SELECT uniquecount(session) FROM PageView`, `SELECT uniqueCount(session) FROM PageView`},
	{"basic aggregates", `SELECT average(duration), max(duration), min(duration), sum(duration) FROM Transaction`, ""},
	{"median and stddev", `SELECT median(duration) AS 'p50', stddev(duration) FROM Transaction`, ""},
	{"multi percentile", `SELECT percentile(duration, 50, 95, 99.9) FROM Transaction TIMESERIES AUTO`, ""},
	{"percentage", `SELECT percentage(count(*), WHERE error IS true) FROM Transaction`, ""},
	{"percentage with string cond", `SELECT percentage(count(*), WHERE response.status LIKE '5%') AS 'errors' FROM Transaction FACET appName`, ""},
	{"rate", `SELECT rate(count(*), 1 minute) FROM Transaction TIMESERIES`, `SELECT rate(count(*), 1 minute) FROM Transaction TIMESERIES AUTO`},
	{"rate seconds", `SELECT rate(sum(bytes), 10 seconds) FROM Log`, ""},
	{"latest", `SELECT latest(cpuPercent) FROM SystemSample FACET hostname`, ""},
	{"apdex positional", `SELECT apdex(duration, 0.5) FROM Transaction`, ""},
	{"apdex named", `SELECT apdex(duration, t: 0.5) FROM Transaction WHERE appName = 'x'`, ""},
	{"histogram", `SELECT histogram(duration, 10, 20) FROM Transaction`, ""},
	{"funnel",
		`SELECT funnel(session, WHERE pageUrl LIKE '%/cart%' AS 'Cart', WHERE pageUrl LIKE '%/checkout%' AS 'Checkout') FROM PageView SINCE 1 week ago`, ""},
	{"select star", `SELECT * FROM Log WHERE message LIKE '%timeout%' LIMIT 100 SINCE 30 minutes ago`,
		`SELECT * FROM Log WHERE message LIKE '%timeout%' LIMIT 100 SINCE 30 minutes ago`},
	{"multiple event types", `SELECT count(*) FROM Transaction, TransactionError`, ""},
	{"from subquery",
		`SELECT average(c) FROM (SELECT count(*) AS c FROM Transaction FACET appName TIMESERIES 1 minute) SINCE 1 day ago`,
		`SELECT average(c) FROM (SELECT count(*) AS 'c' FROM Transaction FACET appName TIMESERIES 1 minute) SINCE 1 day ago`},
	{"from-first order", `FROM Transaction SELECT count(*) WHERE appName = 'a'`, `SELECT count(*) FROM Transaction WHERE appName = 'a'`},
	{"from-first subquery", `FROM (FROM Transaction SELECT count(*) FACET appName) SELECT max(count)`,
		`SELECT max(count) FROM (SELECT count(*) FROM Transaction FACET appName)`},
	{"and or not parens",
		`SELECT count(*) FROM Transaction WHERE (appName = 'a' OR appName = 'b') AND NOT name LIKE '%health%' AND duration >= 0.5`, ""},
	{"not like", `SELECT count(*) FROM Transaction WHERE name NOT LIKE 'Health%'`, ""},
	{"rlike", `SELECT count(*) FROM Transaction WHERE name RLIKE 'api/v[0-9]+/.*'`, ""},
	{"not rlike", `SELECT count(*) FROM Transaction WHERE name NOT RLIKE 'static'`, ""},
	{"in numbers", `SELECT count(*) FROM Transaction WHERE httpResponseCode IN (500, 502, 503)`, ""},
	{"not in strings", `SELECT count(*) FROM Transaction WHERE appName NOT IN ('a','b')`, `SELECT count(*) FROM Transaction WHERE appName NOT IN ('a', 'b')`},
	{"is null", `SELECT count(*) FROM Transaction WHERE error IS NULL`, ""},
	{"is not null", `select count(*) from Transaction where error is not null`, `SELECT count(*) FROM Transaction WHERE error IS NOT NULL`},
	{"is false / is not true", `SELECT count(*) FROM Transaction WHERE a IS FALSE AND b IS NOT TRUE`, `SELECT count(*) FROM Transaction WHERE a IS false AND b IS NOT true`},
	{"backtick attributes",
		"SELECT average(`custom.latency ms`) FROM Transaction WHERE `tags.aws:region` = 'us-east-1'", ""},
	{"backtick that need no quotes", "SELECT average(`duration`) FROM `Transaction`", `SELECT average(duration) FROM Transaction`},
	{"backtick event type", "SELECT count(*) FROM `My Custom Event`", ""},
	{"backtick keyword attribute", "SELECT count(*) FROM Transaction WHERE `order` = 1", ""},
	{"double-quoted string", `SELECT count(*) FROM Transaction WHERE appName = "checkout"`, `SELECT count(*) FROM Transaction WHERE appName = 'checkout'`},
	{"comparison operators", `SELECT count(*) FROM T WHERE a != 1 AND b <> 2 AND c < 3 AND d > 4 AND e <= 5`,
		`SELECT count(*) FROM T WHERE a != 1 AND b != 2 AND c < 3 AND d > 4 AND e <= 5`},
	{"number forms", `SELECT count(*) FROM T WHERE x = -1.5 AND y = 1e3 AND z = .5 AND w = 2E-2`, ""},
	{"facet expressions", `SELECT count(*) FROM Transaction FACET hourOf(timestamp), appName LIMIT 20`, ""},
	{"facet cases",
		`SELECT count(*) FROM Transaction FACET CASES(WHERE duration < 0.1 AS 'fast', WHERE duration < 1 AS 'ok', WHERE duration >= 1 AS 'slow')`,
		`SELECT count(*) FROM Transaction FACET cases(WHERE duration < 0.1 AS 'fast', WHERE duration < 1 AS 'ok', WHERE duration >= 1 AS 'slow')`},
	{"facet cases space before paren", `SELECT count(*) FROM Transaction FACET CASES (WHERE a = 1, WHERE b = 2) TIMESERIES`,
		`SELECT count(*) FROM Transaction FACET cases(WHERE a = 1, WHERE b = 2) TIMESERIES AUTO`},
	{"facet alias", `SELECT count(*) FROM Transaction FACET appName AS 'App'`, ""},
	{"limit max", `SELECT count(*) FROM Transaction FACET name LIMIT MAX`, ""},
	{"order by", `SELECT count(*) FROM Transaction FACET name ORDER BY max(duration) DESC LIMIT 10`, ""},
	{"order by asc multiple", `SELECT * FROM Transaction ORDER BY duration ASC, name`, ""},
	{"offset", `SELECT * FROM Log LIMIT 10 OFFSET 20`, ""},
	{"since until relative", `SELECT count(*) FROM Transaction SINCE 1 week ago UNTIL 1 day ago`, ""},
	{"since today", `SELECT count(*) FROM Transaction SINCE today`, ""},
	{"since yesterday until today", `SELECT count(*) FROM Transaction SINCE yesterday UNTIL today`, ""},
	{"until now", `SELECT count(*) FROM Transaction SINCE 5 minutes ago UNTIL NOW`, `SELECT count(*) FROM Transaction SINCE 5 minutes ago UNTIL now`},
	{"absolute timestamps", `SELECT count(*) FROM Transaction SINCE '2024-01-01 00:00:00' UNTIL '2024-01-02T00:00:00Z'`, ""},
	{"epoch", `SELECT count(*) FROM Transaction SINCE 1700000000 UNTIL 1700003600`, ""},
	{"unit spelling", `SELECT count(*) FROM Transaction SINCE 1 DAY AGO`, `SELECT count(*) FROM Transaction SINCE 1 day ago`},
	{"compound ago", `SELECT count(*) FROM Transaction SINCE 1 hour and 30 minutes ago`, ""},
	{"this week", `SELECT count(*) FROM Transaction SINCE this week`, ""},
	{"timeseries max", `SELECT count(*) FROM Transaction SINCE 1 day ago TIMESERIES MAX`, ""},
	{"timeseries slide", `SELECT count(*) FROM Transaction TIMESERIES 1 hour SLIDE BY 10 minutes`, ""},
	{"timeseries slide auto", `SELECT average(duration) FROM Transaction TIMESERIES 30 minutes SLIDE BY AUTO`, ""},
	{"compare with day", `SELECT average(duration) FROM Transaction SINCE 1 day ago COMPARE WITH 1 week ago TIMESERIES`,
		`SELECT average(duration) FROM Transaction SINCE 1 day ago TIMESERIES AUTO COMPARE WITH 1 week ago`},
	{"timezone", `SELECT count(*) FROM Transaction SINCE 1 day ago TIMESERIES 1 hour WITH TIMEZONE 'America/New_York'`,
		`SELECT count(*) FROM Transaction SINCE 1 day ago TIMESERIES 1 hour WITH TIMEZONE 'America/New_York'`},
	{"extrapolate", `SELECT count(*) FROM Transaction WHERE appName IN ('a', 'b') AND duration > 1 EXTRAPOLATE`, ""},
	{"join", `SELECT count(*) FROM Transaction JOIN (SELECT count(*) AS 'logs' FROM Log FACET entity.guid) ON entity.guid`, ""},
	{"inner join on equality", `SELECT count(*) FROM Transaction INNER JOIN (FROM Log SELECT count(*) FACET hostname) ON host = hostname FACET host`,
		`SELECT count(*) FROM Transaction INNER JOIN (SELECT count(*) FROM Log FACET hostname) ON host = hostname FACET host`},
	{"left join", `SELECT count(*) FROM Transaction LEFT JOIN (SELECT uniqueCount(id) FROM Span FACET traceId) ON traceId WHERE appName = 'a'`, ""},
	{"in subquery", `SELECT count(*) FROM Transaction WHERE host IN (SELECT uniques(host) FROM SystemSample WHERE cpuPercent > 90)`, ""},
	{"template variables", `SELECT count(*) FROM Transaction WHERE appName = {{app}} AND host IN ({{hosts}}) SINCE 1 hour ago`, ""},
	{"variable in string stays a string", `SELECT count(*) FROM Transaction WHERE appName = '{{app}}'`, ""},
	{"arithmetic grouping", `SELECT (average(duration) + 1) * 1000 AS 'ms' FROM Transaction`, ""},
	{"arithmetic precedence", `SELECT sum(a) / sum(b) - 1 + 2 * 3 FROM T`, ""},
	{"arithmetic right grouping kept", `SELECT average(a) - (average(b) - average(c)) FROM T`, ""},
	{"arithmetic redundant parens dropped", `SELECT ((average(a)) + (average(b) * 2)) FROM T`, `SELECT average(a) + average(b) * 2 FROM T`},
	{"unary minus", `SELECT -average(duration), 5 - -3 FROM T`, ""},
	{"modulo", `SELECT count(*) FROM T WHERE id % 2 = 0`, ""},
	{"nested functions", `SELECT round(average(duration) * 1000, 2) FROM Transaction`, ""},
	{"function in where", `SELECT count(*) FROM Transaction WHERE numeric(response.status) >= 500`, ""},
	{"if function", `SELECT sum(if(duration > 1, 1, 0)) AS 'slow' FROM Transaction`, ""},
	{"capture raw string", `SELECT count(*) FROM Log FACET capture(message, r'user=(?P<user>\w+)')`, ""},
	{"uniques with limit arg", `SELECT uniques(userAgentName, 10) FROM PageView`, ""},
	{"keyset", `SELECT keyset() FROM Transaction`, ""},
	{"cdfPercentage", `SELECT cdfpercentage(duration, 0.1, 0.5, 1) FROM Transaction`, `SELECT cdfPercentage(duration, 0.1, 0.5, 1) FROM Transaction`},
	{"derivative", `SELECT derivative(count(*), 1 minute) FROM Transaction TIMESERIES 5 minutes`, ""},
	{"dotted metric attribute", `SELECT average(newrelic.timeslice.value) FROM Metric WHERE metricTimesliceName = 'HttpDispatcher' TIMESERIES`,
		`SELECT average(newrelic.timeslice.value) FROM Metric WHERE metricTimesliceName = 'HttpDispatcher' TIMESERIES AUTO`},
	{"logical precedence", `SELECT count(*) FROM T WHERE a = 1 OR b = 2 AND c = 3`, ""},
	{"logical flatten", `SELECT count(*) FROM T WHERE a = 1 AND (b = 2 AND c = 3) OR (d = 4 OR e = 5)`,
		`SELECT count(*) FROM T WHERE a = 1 AND b = 2 AND c = 3 OR d = 4 OR e = 5`},
	{"not of group", `SELECT count(*) FROM T WHERE appName = 'a' AND NOT (name = 'x' OR name = 'y')`, ""},
	{"string escapes", `SELECT count(*) FROM T WHERE name = 'it\'s' AND path RLIKE '\\d+' AND q = 'a\d'`,
		`SELECT count(*) FROM T WHERE name = 'it\'s' AND path RLIKE '\\d+' AND q = 'a\\d'`},
	{"backtick alias", "SELECT percentile(duration, 95) AS `p95` FROM Transaction", `SELECT percentile(duration, 95) AS 'p95' FROM Transaction`},
	{"alias without quotes", `SELECT count(*) AS errors FROM Transaction`, `SELECT count(*) AS 'errors' FROM Transaction`},
	{"trailing semicolon", `SELECT count(*) FROM Transaction;`, `SELECT count(*) FROM Transaction`},
	{"multi-line", "SELECT\n\tcount(*),\n\taverage(duration)\nFROM Transaction\nWHERE appName = 'a'\nFACET name\nSINCE 1 day ago",
		`SELECT count(*), average(duration) FROM Transaction WHERE appName = 'a' FACET name SINCE 1 day ago`},
	{"no space before FROM", `SELECT count(*)FROM Transaction`, `SELECT count(*) FROM Transaction`},
	{"clauses in any order", `SELECT count(*) FROM Transaction SINCE 1 hour ago FACET name LIMIT 5 WHERE x = 1 TIMESERIES 1 minute`,
		`SELECT count(*) FROM Transaction WHERE x = 1 FACET name LIMIT 5 SINCE 1 hour ago TIMESERIES 1 minute`},
	{"time diff", `SELECT latest(timestamp) - earliest(timestamp) FROM Transaction`, ""},
	{"division in where", `SELECT count(*) FROM Transaction WHERE duration / 1000 > 2`, ""},
	{"browser dashboard widget", `SELECT count(*) FROM PageView WHERE countryCode = 'US' FACET deviceType, browserName LIMIT 10 SINCE 1 day ago`, ""},
	{"infra widget", `SELECT average(cpuPercent) FROM SystemSample WHERE hostname LIKE 'web-%' FACET hostname TIMESERIES AUTO SINCE 3 hours ago`,
		`SELECT average(cpuPercent) FROM SystemSample WHERE hostname LIKE 'web-%' FACET hostname SINCE 3 hours ago TIMESERIES AUTO`},
	{"alert condition error rate", `SELECT filter(count(*), WHERE error IS true) * 100 / count(*) FROM Transaction WHERE appName = 'checkout'`, ""},
	{"alert condition apdex", `SELECT apdex(duration, t: 0.4) FROM Transaction WHERE appName = 'checkout'`, ""},
	{"event type with digits", `SELECT count(*) FROM K8sPodSample WHERE namespaceName = 'prod'`, ""},
}

func TestParseTable(t *testing.T) {
	if len(parseCases) < 60 {
		t.Fatalf("need at least 60 table cases, have %d", len(parseCases))
	}
	for _, tc := range parseCases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Parse(tc.src)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.src, err)
			}
			want := tc.want
			if want == "" {
				want = tc.src
			}
			if got := q.String(); got != want {
				t.Errorf("String() mismatch\n  src:  %s\n  got:  %s\n  want: %s", tc.src, got, want)
			}
		})
	}
}

func TestCaseSensitivity(t *testing.T) {
	a := mustParse(t, `SELECT count(*) FROM Transaction WHERE appName = 'x'`)
	b := mustParse(t, `SELECT count(*) FROM Transaction WHERE appname = 'x'`)
	if Equal(a, b) {
		t.Error("attribute names must be case-sensitive")
	}
	c := mustParse(t, `SELECT count(*) FROM transaction`)
	if Equal(a, c) || c.From[0] != "transaction" {
		t.Error("event type names must be case-sensitive")
	}
	d := mustParse(t, `select COUNT(*) from Transaction where appName = 'x'`)
	if !Equal(a, d) {
		t.Errorf("keywords and function names must be case-insensitive:\n%s\n%s", a, d)
	}
	// string literal contents are never altered
	e := mustParse(t, `SELECT count(*) FROM Transaction WHERE appName = 'X'`)
	if Equal(a, e) {
		t.Error("string literals must be case-sensitive")
	}
}

func mustParse(t *testing.T, src string) *Query {
	t.Helper()
	q, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse(%q): %v", src, err)
	}
	return q
}

func call(t *testing.T, e Expr, name string, nargs int) *Call {
	t.Helper()
	c, ok := e.(*Call)
	if !ok || c.Name != name || len(c.Args) != nargs {
		t.Fatalf("want call %s with %d args, got %s", name, nargs, ExprString(e))
	}
	return c
}

func TestASTShape(t *testing.T) {
	t.Run("percentile args", func(t *testing.T) {
		q := mustParse(t, `SELECT percentile(duration, 50, 95) AS 'p' FROM Transaction`)
		c := call(t, q.Select[0].Expr, "percentile", 3)
		if id, ok := c.Args[0].(*Ident); !ok || id.Name != "duration" {
			t.Errorf("arg0 = %#v", c.Args[0])
		}
		if n, ok := c.Args[2].(*Number); !ok || n.Float() != 95 {
			t.Errorf("arg2 = %#v", c.Args[2])
		}
		if q.Select[0].Alias != "p" {
			t.Errorf("alias = %q", q.Select[0].Alias)
		}
	})

	t.Run("filter is where-arg", func(t *testing.T) {
		q := mustParse(t, `SELECT filter(count(*), WHERE error IS true) FROM Transaction`)
		c := call(t, q.Select[0].Expr, "filter", 2)
		call(t, c.Args[0], "count", 1)
		if _, ok := c.Args[0].(*Call).Args[0].(*Star); !ok {
			t.Error("count(*) arg should be *Star")
		}
		w, ok := c.Args[1].(*WhereArg)
		if !ok {
			t.Fatalf("arg1 = %#v", c.Args[1])
		}
		is, ok := w.Cond.(*Is)
		if !ok || is.Not || is.Value.(*Bool).Value != true {
			t.Errorf("cond = %s", ExprString(w.Cond))
		}
	})

	t.Run("rate duration", func(t *testing.T) {
		q := mustParse(t, `SELECT rate(count(*), 1 minute) FROM Transaction`)
		c := call(t, q.Select[0].Expr, "rate", 2)
		d, ok := c.Args[1].(*DurationLit)
		if !ok || d.Value != 1 || d.Unit != "minute" {
			t.Errorf("arg1 = %#v", c.Args[1])
		}
		if std, ok := d.Std(); !ok || std.Minutes() != 1 {
			t.Errorf("Std() = %v %v", std, ok)
		}
	})

	t.Run("funnel steps", func(t *testing.T) {
		q := mustParse(t, `SELECT funnel(session, WHERE a = 1 AS 'A', WHERE b = 2 AS 'B') FROM PageView`)
		c := call(t, q.Select[0].Expr, "funnel", 3)
		if w := c.Args[2].(*WhereArg); w.Alias != "B" {
			t.Errorf("alias = %q", w.Alias)
		}
	})

	t.Run("facet cases", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM T FACET CASES(WHERE a = 1 AS 'one')`)
		call(t, q.Facet[0].Expr, "cases", 1)
	})

	t.Run("clauses", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM T FACET a LIMIT MAX OFFSET 5 SINCE 2 hours ago UNTIL today TIMESERIES 5 minutes SLIDE BY 1 minute COMPARE WITH 1 day ago WITH TIMEZONE 'UTC' EXTRAPOLATE`)
		if q.Limit == nil || !q.Limit.Max {
			t.Error("limit")
		}
		if q.Offset == nil || *q.Offset != 5 {
			t.Error("offset")
		}
		if q.Since.Kind != TimeAgo || q.Since.Ago[0].Value != 2 || q.Since.Ago[0].Unit != "hour" {
			t.Errorf("since %#v", q.Since)
		}
		if q.Until.Kind != TimeNamed || q.Until.Name != "today" {
			t.Errorf("until %#v", q.Until)
		}
		if q.Timeseries.Interval.Unit != "minute" || q.Timeseries.SlideBy.Value != 1 {
			t.Errorf("timeseries %#v", q.Timeseries)
		}
		if q.CompareWith.Ago[0].Unit != "day" || q.Timezone != "UTC" || !q.Extrapolate {
			t.Error("compare/timezone/extrapolate")
		}
	})

	t.Run("subquery and join", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM Transaction LEFT JOIN (SELECT count(*) FROM Log FACET h) ON host = h`)
		if len(q.Joins) != 1 || q.Joins[0].Kind != "LEFT" || q.Joins[0].Subquery.From[0] != "Log" {
			t.Errorf("joins %#v", q.Joins)
		}
		q = mustParse(t, `SELECT max(c) FROM (SELECT count(*) AS c FROM T FACET a)`)
		if q.From != nil || q.FromSubquery == nil || q.FromSubquery.Select[0].Alias != "c" {
			t.Errorf("subquery %#v", q)
		}
	})

	t.Run("bare TIMESERIES is auto", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM T TIMESERIES`)
		if !q.Timeseries.Auto {
			t.Error("want Auto")
		}
	})

	t.Run("template variable", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM T WHERE a = {{ app }}`)
		v := q.Where.(*Comparison).Right.(*Variable)
		if v.Name != "app" {
			t.Errorf("name %q", v.Name)
		}
	})

	t.Run("negative literal folds", func(t *testing.T) {
		q := mustParse(t, `SELECT count(*) FROM T WHERE a > -5`)
		if n := q.Where.(*Comparison).Right.(*Number); n.Text != "-5" || n.Float() != -5 {
			t.Errorf("%#v", n)
		}
	})
}
