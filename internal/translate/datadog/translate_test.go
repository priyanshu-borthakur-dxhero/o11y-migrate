package datadog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
)

func cat(t testing.TB) *mapping.Catalog {
	t.Helper()
	c, err := mapping.Default()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func hasReason(r Result, sub string) bool {
	for _, s := range r.Reasons {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func f(v float64) *float64 { return &v }

type want struct {
	status   Status
	typ      string
	query    string
	crit     *float64
	warn     *float64
	noData   bool
	noDataTF int
	delay    int
	reasons  []string // substrings that must appear in Reasons
}

func TestTestbedConditions(t *testing.T) {
	c := cat(t)
	rs := TranslateAll(testbedInventory(), c)
	if len(rs) != 12 {
		t.Fatalf("got %d results", len(rs))
	}
	byID := map[string]Result{}
	for _, r := range rs {
		byID[r.RuleID] = r
	}
	cases := map[string]want{
		"2001": {StatusAutoWarn, "query alert", "percentile(last_5m):p95:trace.servlet.request{service:api-gateway} > 2", f(2), f(1), false, 0, 120,
			[]string{"slide_by=30s", "aggregation_method=EVENT_FLOW"}},
		"2002": {StatusAutoWarn, "query alert",
			"avg(last_4h):anomalies(p95:trace.servlet.request{service:order-service}, 'basic', 3, direction='above', interval=300, alert_window='last_10m', count_default_zero='true') >= 1",
			f(1), nil, false, 0, 120, []string{"BASELINE", "WARNING term (2) dropped"}},
		"2003": {StatusAutoWarn, "query alert", "max(last_5m):avg:trace.servlet.request.apdex{service:order-service}.rollup(avg, 60) < 0.7", f(0.7), f(0.85), false, 0, 120,
			[]string{"apdex T=0.5s"}},
		"2004": {StatusAutoWarn, "query alert",
			"min(last_5m):sum:trace.servlet.request.errors{service:api-gateway}.rollup(sum, 60) / sum:trace.servlet.request.hits{service:api-gateway}.rollup(sum, 60) * 100 > 5",
			f(5), f(2), false, 0, 120, nil},
		"2005": {StatusAutoWarn, "query alert",
			"min(last_5m):sum:trace.servlet.request.errors{service:order-service}.rollup(sum, 60) / sum:trace.servlet.request.hits{service:order-service}.rollup(sum, 60) * 100 > 5",
			f(5), f(2), false, 0, 120, nil},
		"2006": {StatusAutoWarn, "query alert",
			"min(last_5m):sum:trace.servlet.request.errors{service:pricing-service}.rollup(sum, 60) / sum:trace.servlet.request.hits{service:pricing-service}.rollup(sum, 60) * 100 > 2",
			f(2), f(1), false, 0, 120, nil},
		"2007": {StatusAuto, "query alert", "max(last_5m):sum:trace.servlet.request.hits{service:inventory-service}.rollup(sum, 60) < 1", f(1), nil, true, 5, 120, nil},
		"2008": {StatusAuto, "query alert", "min(last_5m):100 - avg:system.cpu.idle{host:*localhost*} by {host}.rollup(avg, 60) > 90", f(90), f(80), false, 0, 120,
			[]string{"PER_POLICY"}},
		"2009": {StatusAutoWarn, "query alert", "min(last_10m):max:system.disk.in_use{host:*localhost*} by {host,device}.rollup(max, 300) > 0.95", f(0.95), f(0.85), false, 0, 120,
			[]string{"use_mount: true"}},
		"2010": {StatusAuto, "query alert", "avg(last_5m):avg:datadog.agent.running{host:*localhost*} < 1", f(1), nil, true, 10, 120,
			[]string{"heartbeat"}},
		"2011": {StatusAuto, "log alert",
			`logs("service:(api-gateway OR order-service OR inventory-service OR pricing-service OR notification-service) status:(error OR critical OR emergency)").index("*").rollup("count").last("5m") > 100`,
			f(100), f(25), false, 0, 0, []string{"EVENT_TIMER"}},
		"2012": {StatusManual, "", "", nil, nil, false, 0, 120, []string{"BASELINE", "RUM"}},
	}
	for id, w := range cases {
		r := byID[id]
		t.Run(r.RuleName, func(t *testing.T) {
			if r.Status != w.status {
				t.Errorf("status = %s, want %s\nreasons: %v", r.Status, w.status, r.Reasons)
			}
			m := r.Monitor
			if m.Type != w.typ {
				t.Errorf("type = %q, want %q", m.Type, w.typ)
			}
			if m.Query != w.query {
				t.Errorf("query =\n%s\nwant\n%s", m.Query, w.query)
			}
			eq := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
			if !eq(m.Options.Thresholds.Critical, w.crit) {
				t.Errorf("critical = %v, want %v", m.Options.Thresholds.Critical, w.crit)
			}
			if !eq(m.Options.Thresholds.Warning, w.warn) {
				t.Errorf("warning = %v, want %v", m.Options.Thresholds.Warning, w.warn)
			}
			if m.Options.NotifyNoData != w.noData || m.Options.NoDataTimeframe != w.noDataTF {
				t.Errorf("no data = %v/%d, want %v/%d", m.Options.NotifyNoData, m.Options.NoDataTimeframe, w.noData, w.noDataTF)
			}
			if m.Options.EvaluationDelay != w.delay {
				t.Errorf("evaluation_delay = %d, want %d", m.Options.EvaluationDelay, w.delay)
			}
			for _, s := range w.reasons {
				if !hasReason(r, s) {
					t.Errorf("missing reason containing %q in %v", s, r.Reasons)
				}
			}
			// every result: tags, handles, message
			for _, tag := range []string{"migrated-by:o11y-migrate", "source:newrelic", "nr-guid:" + id, "team:migration-test", "nr-policy:migrate-test-"} {
				found := false
				for _, got := range m.Tags {
					if strings.HasPrefix(got, tag) {
						found = true
					}
				}
				if !found {
					t.Errorf("tag %q missing in %v", tag, m.Tags)
				}
			}
			for _, h := range []string{"@qa@example.invalid", "@webhook-migrate-test-webhook-dummy"} {
				if !strings.Contains(m.Message, h) {
					t.Errorf("message lacks handle %s:\n%s", h, m.Message)
				}
			}
			if r.Status != StatusManual && !r.Deployable() {
				t.Errorf("result should be deployable")
			}
			if r.Status == StatusManual && r.Deployable() {
				t.Errorf("manual result must not be deployable")
			}
		})
	}
	s := Summarize(rs)
	if s.Total != 12 || s.Counts[StatusAuto] != 4 || s.Counts[StatusAutoWarn] != 7 || s.Counts[StatusManual] != 1 || s.Counts[StatusAutoDDSQL] != 0 {
		t.Errorf("summary = %s", s)
	}
}

func TestTranslateAllLinksWorkflows(t *testing.T) {
	inv := testbedInventory()
	inv.Workflows[0].Enabled = false // policy 1001 loses its routing
	inv.Workflows[1].TargetIDs = []string{"d1"}
	rs := TranslateAll(inv, cat(t))
	for _, r := range rs {
		switch r.PolicyID {
		case "1001":
			if len(r.Handles) != 0 || !hasReason(r, "no enabled workflow routes policy") {
				t.Errorf("%s: handles %v reasons %v", r.RuleName, r.Handles, r.Reasons)
			}
		case "1002":
			if len(r.Handles) != 1 || r.Handles[0] != "@qa@example.invalid" {
				t.Errorf("%s: handles %v", r.RuleName, r.Handles)
			}
		}
	}
	// unknown policy
	inv2 := testbedInventory()
	inv2.Policies = nil
	rs2 := TranslateAll(inv2, cat(t))
	if !hasReason(rs2[0], "not in the inventory") {
		t.Errorf("missing policy reason: %v", rs2[0].Reasons)
	}
	if TranslateAll(nil, cat(t)) != nil {
		t.Error("nil inventory")
	}
}

func rule(nrqlText string, terms ...model.Threshold) model.AlertRule {
	if len(terms) == 0 {
		terms = []model.Threshold{term("CRITICAL", "ABOVE", 10, 300, "ALL")}
	}
	return model.AlertRule{ID: "9001", PolicyID: "1001", Name: "adhoc", Enabled: true, Type: "STATIC", NRQL: nrqlText, Terms: terms, AggregationWindow: 300}
}

func tr(t *testing.T, r model.AlertRule) Result {
	t.Helper()
	return TranslateRule(r, model.AlertPolicy{ID: "1001", Name: "Policy One"}, nil, cat(t))
}

func TestStandardForms(t *testing.T) {
	cases := []struct {
		name  string
		rule  model.AlertRule
		query string
		stat  Status
	}{
		{"avg duration facet", rule("SELECT average(duration) FROM Transaction WHERE appName = 'api-gateway' FACET name"),
			"avg(last_5m):avg:trace.servlet.request{service:api-gateway} by {resource_name} > 10", StatusAuto},
		{"max duration", rule("SELECT max(duration) FROM Transaction WHERE appName = 'order-service'"),
			"max(last_5m):max:trace.servlet.request{service:order-service} > 10", StatusAuto},
		{"median is p50", rule("SELECT median(duration) FROM Transaction WHERE appName = 'order-service'"),
			"percentile(last_5m):p50:trace.servlet.request{service:order-service} > 10", StatusAuto},
		{"errors-only count", rule("SELECT count(*) FROM TransactionError WHERE appName = 'order-service'"),
			"sum(last_5m):sum:trace.servlet.request.errors{service:order-service}.as_count() > 10", StatusAutoWarn},
		{"count where error is true", rule("SELECT count(*) FROM Transaction WHERE appName = 'order-service' AND error IS true"),
			"sum(last_5m):sum:trace.servlet.request.errors{service:order-service}.as_count() > 10", StatusAutoWarn},
		{"service IN list uses boolean scope", rule("SELECT count(*) FROM Transaction WHERE appName IN ('api-gateway', 'order-service')"),
			"sum(last_5m):sum:trace.servlet.request.hits{service IN (api-gateway,order-service)}.as_count() > 10", StatusAuto},
		{"not equal and like", rule("SELECT count(*) FROM Transaction WHERE appName = 'api-gateway' AND name != 'health' AND host LIKE 'web%'"),
			"sum(last_5m):sum:trace.servlet.request.hits{service:api-gateway,!resource_name:health,host:web*}.as_count() > 10", StatusAuto},
		{"filter count", rule("SELECT filter(count(*), WHERE error IS true) FROM Transaction WHERE appName = 'api-gateway'"),
			"sum(last_5m):sum:trace.servlet.request.errors{service:api-gateway}.as_count() > 10", StatusAutoWarn},
		{"percentage of slow requests uses hits", rule("SELECT percentage(count(*), WHERE name = 'checkout') FROM Transaction WHERE appName = 'api-gateway'"),
			"avg(last_5m):sum:trace.servlet.request.hits{service:api-gateway,resource_name:checkout}.rollup(sum, 300) / sum:trace.servlet.request.hits{service:api-gateway}.rollup(sum, 300) * 100 > 10", StatusAuto},
		{"rate per minute divides threshold", rule("SELECT rate(count(*), 1 minute) FROM Transaction WHERE appName = 'api-gateway'", term("CRITICAL", "ABOVE", 120, 300, "ALL")),
			"avg(last_5m):sum:trace.servlet.request.hits{service:api-gateway}.as_rate() > 2", StatusAuto},
		{"per-service operation override", func() model.AlertRule {
			return rule("SELECT count(*) FROM Transaction WHERE appName = 'checkout'")
		}(), "sum(last_5m):sum:trace.servlet.request.hits{service:checkout}.as_count() > 10", StatusAuto},
		{"no service filter uses default op with note", rule("SELECT count(*) FROM Transaction"),
			"sum(last_5m):sum:trace.servlet.request.hits{*}.as_count() > 10", StatusAuto},
		{"memory used percent", rule("SELECT average(memoryUsedPercent) FROM SystemSample FACET hostname", term("CRITICAL", "ABOVE", 90, 600, "ALL")),
			"min(last_10m):100 - avg:system.mem.pct_usable{*} by {host}.rollup(avg, 300) * 100 > 90", StatusAuto},
		{"max of a decreasing cpu is min of idle", rule("SELECT max(cpuPercent) FROM SystemSample WHERE hostname = 'Crusader'"),
			"max(last_5m):100 - min:system.cpu.idle{host:Crusader} > 10", StatusAutoWarn},
		{"max cpu rollup is swapped, outer function is not", rule("SELECT max(cpuPercent) FROM SystemSample FACET hostname", term("CRITICAL", "ABOVE", 90, 600, "ALL")),
			"min(last_10m):100 - min:system.cpu.idle{*} by {host}.rollup(min, 300) > 90", StatusAutoWarn},
		{"min of memory used is max of pct_usable", rule("SELECT min(memoryUsedPercent) FROM SystemSample", term("CRITICAL", "BELOW", 5, 600, "AT_LEAST_ONCE")),
			"min(last_10m):100 - max:system.mem.pct_usable{*}.rollup(max, 300) * 100 < 5", StatusAutoWarn},
		{"average of a decreasing cpu is unchanged", rule("SELECT average(cpuPercent) FROM SystemSample WHERE hostname = 'Crusader'"),
			"avg(last_5m):100 - avg:system.cpu.idle{host:Crusader} > 10", StatusAuto},
		{"max of an increasing disk is not swapped", rule("SELECT max(diskUsedPercent) FROM SystemSample WHERE hostname = 'Crusader'"),
			"max(last_5m):max:system.disk.in_use{host:Crusader} > 0.1", StatusAutoWarn},
		{"hour window", rule("SELECT average(loadAverageOneMinute) FROM SystemSample", term("CRITICAL", "ABOVE", 4, 3600, "ALL")),
			"min(last_1h):avg:system.load.1{*}.rollup(avg, 300) > 4", StatusAuto},
		{"window rounded up with note", rule("SELECT average(loadAverageOneMinute) FROM SystemSample", term("CRITICAL", "ABOVE", 4, 90, "ALL")),
			"avg(last_5m):avg:system.load.1{*} > 4", StatusAuto},
		{"host value keeps its case", rule("SELECT average(cpuUserPercent) FROM SystemSample WHERE hostname = 'Crusader'"),
			"avg(last_5m):avg:system.cpu.user{host:Crusader} > 10", StatusAuto},
		{"non-host tag values are lowercased", rule("SELECT max(diskUsedBytes) FROM StorageSample WHERE hostname = 'Crusader' AND mountPoint = 'C:'"),
			"max(last_5m):max:system.disk.used{host:Crusader,device:c:} > 10", StatusAutoWarn},
		{"device IN list is lowercased", rule("SELECT average(receivePacketsPerSecond) FROM NetworkSample WHERE interfaceName IN ('Wi-Fi', 'Ethernet') AND fullHostname LIKE '%CRUSADER%'"),
			"avg(last_5m):avg:system.net.packets_in.count{device IN (wi-fi,ethernet) AND host:*CRUSADER*} > 10", StatusAutoWarn},
		{"new memory metric", rule("SELECT average(memoryTotalBytes) FROM SystemSample"),
			"avg(last_5m):avg:system.mem.total{*} > 10", StatusAuto},
		{"logs unknown attribute drafts DDSQL", rule("SELECT average(duration) FROM Log WHERE entity.name = 'api-gateway'"), "", StatusAutoDDSQL},
		{"logs count with like", rule("SELECT count(*) FROM Log WHERE entity.name = 'api-gateway' AND message LIKE '%timeout%'"),
			`logs("service:api-gateway message:*timeout*").index("*").rollup("count").last("5m") > 10`, StatusAuto},
		{"logs or", rule("SELECT count(*) FROM Log WHERE level = 'ERROR' OR level = 'WARN'"),
			`logs("status:error OR status:warn").index("*").rollup("count").last("5m") > 10`, StatusAuto},
		{"logs facet and not in", rule("SELECT count(*) FROM Log WHERE level NOT IN ('DEBUG', 'INFO') FACET entity.name"),
			`logs("-status:(debug OR info)").index("*").rollup("count").by("service").last("5m") > 10`, StatusAuto},
		{"rum duration scales threshold to ns", rule("SELECT average(duration) FROM PageView WHERE appName = 'storefront-web'", term("CRITICAL", "ABOVE", 3, 300, "ALL")),
			`rum("@type:view @application.name:storefront-web").rollup("avg", "@view.loading_time").last("5m") > 3000000000`, StatusAuto},
		{"rum uniqueCount", rule("SELECT uniqueCount(session) FROM PageView WHERE appName = 'storefront-web'"),
			`rum("@type:view @application.name:storefront-web").rollup("cardinality", "@session.id").last("5m") > 10`, StatusAuto},
		{"rum percentile", rule("SELECT percentile(duration, 95) FROM AjaxRequest WHERE appName = 'storefront-web'", term("CRITICAL", "ABOVE", 2, 300, "ALL")),
			`rum("@type:resource @resource.type:(xhr OR fetch) @application.name:storefront-web").rollup("pc95", "@resource.duration").last("5m") > 2000000000`, StatusAuto},
		{"rum js errors static", rule("SELECT count(*) FROM JavaScriptError WHERE appName = 'storefront-web'", term("CRITICAL", "ABOVE", 4, 600, "ALL")),
			`rum("@type:error @application.name:storefront-web").rollup("count").last("10m") > 8`, StatusAutoWarn},
		{"below or equals and equals", rule("SELECT count(*) FROM Transaction WHERE appName = 'a'", term("CRITICAL", "EQUALS", 0, 300, "ALL")),
			"sum(last_5m):sum:trace.servlet.request.hits{service:a}.as_count() == 0", StatusAuto},
	}
	cat2, err := mapping.LoadWithOverride(strings.NewReader("apm:\n  services:\n    checkout: {operation: servlet.request}\n"))
	if err != nil {
		t.Fatal(err)
	}
	_ = cat2
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tr(t, tc.rule)
			if r.Status != tc.stat {
				t.Fatalf("status = %s want %s: %v", r.Status, tc.stat, r.Reasons)
			}
			if r.Monitor.Query != tc.query {
				t.Errorf("query =\n%s\nwant\n%s", r.Monitor.Query, tc.query)
			}
		})
	}
}

func TestPerServiceOperationOverride(t *testing.T) {
	c, err := mapping.LoadWithOverride(strings.NewReader("apm:\n  services:\n    checkout: {operation: http.server.request}\n"))
	if err != nil {
		t.Fatal(err)
	}
	r := TranslateRule(rule("SELECT count(*) FROM Transaction WHERE appName = 'checkout'"), model.AlertPolicy{ID: "1", Name: "p"}, nil, c)
	want := "sum(last_5m):sum:trace.http.server.request.hits{service:checkout}.as_count() > 10"
	if r.Monitor.Query != want {
		t.Errorf("query = %s", r.Monitor.Query)
	}
	// two services with different operations cannot share one query -> DDSQL draft
	r = TranslateRule(rule("SELECT count(*) FROM Transaction WHERE appName IN ('checkout', 'api-gateway')"), model.AlertPolicy{ID: "1", Name: "p"}, nil, c)
	if r.Status != StatusAutoDDSQL {
		t.Errorf("status = %s: %v", r.Status, r.Reasons)
	}
}

func TestOperatorsAndWarning(t *testing.T) {
	r := tr(t, rule("SELECT count(*) FROM Transaction WHERE appName = 'a'",
		term("CRITICAL", "BELOW_OR_EQUALS", 5, 300, "ALL"), term("WARNING", "BELOW", 10, 300, "ALL")))
	if !strings.HasSuffix(r.Monitor.Query, "<= 5") || r.Monitor.Options.Thresholds.Warning != nil || !hasReason(r, "WARNING operator < differs") || r.Status != StatusAutoWarn {
		t.Errorf("%+v %v", r.Monitor.Query, r.Reasons)
	}
	r = tr(t, rule("SELECT count(*) FROM Transaction WHERE appName = 'a'",
		term("CRITICAL", "ABOVE", 5, 300, "ALL"), term("WARNING", "ABOVE", 2, 600, "ALL")))
	if r.Status != StatusAutoWarn || !hasReason(r, "WARNING term lasts 600s") {
		t.Errorf("%v %v", r.Status, r.Reasons)
	}
	r = tr(t, rule("SELECT count(*) FROM Transaction WHERE appName = 'a'",
		term("CRITICAL", "NOT_EQUALS", 5, 300, "ALL"), term("WARNING", "NOT_EQUALS", 2, 300, "ALL")))
	if !strings.HasSuffix(r.Monitor.Query, "!= 5") || !hasReason(r, "no warning threshold") {
		t.Errorf("%v %v", r.Monitor.Query, r.Reasons)
	}
	r = tr(t, rule("SELECT count(*) FROM Transaction", term("WARNING", "ABOVE", 5, 300, "ALL")))
	if r.Status != StatusManual || !hasReason(r, "no CRITICAL term") {
		t.Errorf("%v %v", r.Status, r.Reasons)
	}
	r = tr(t, rule("SELECT count(*) FROM Transaction", term("CRITICAL", "SIDEWAYS", 5, 300, "ALL")))
	if r.Status != StatusManual || !hasReason(r, "unknown threshold operator") {
		t.Errorf("%v %v", r.Status, r.Reasons)
	}
	r = tr(t, rule("SELECT count(*) FROM Transaction", term("CRITICAL", "ABOVE", 5, 300, "ALL"), term("CRITICAL", "ABOVE", 9, 300, "ALL")))
	if r.Status != StatusManual {
		t.Errorf("%v", r.Status)
	}
}

func TestManualAndDDSQL(t *testing.T) {
	cases := []struct {
		name     string
		rule     model.AlertRule
		status   Status
		contains []string // in Reasons (manual) or DDSQL text (auto_ddsql)
		sql      []string
	}{
		{name: "outlier", rule: func() model.AlertRule {
			r := rule("SELECT average(duration) FROM Transaction FACET host")
			r.Type = "OUTLIER"
			return r
		}(),
			status: StatusManual, contains: []string{"OUTLIER"}},
		{name: "unknown type", rule: func() model.AlertRule { r := rule("SELECT count(*) FROM Transaction"); r.Type = "WEIRD"; return r }(),
			status: StatusManual, contains: []string{"unknown condition type"}},
		{name: "syntax error", rule: rule("SELECT FROM"), status: StatusManual, contains: []string{"does not parse"}},
		{name: "unsupported construct", rule: rule("SELECT count(*) FROM Transaction LOOKUP(users) ON userId"), status: StatusManual, contains: []string{"does not model"}},
		{name: "unknown event type", rule: rule("SELECT count(*) FROM MyCustomEvent"), status: StatusManual,
			contains: []string{"event type \"MyCustomEvent\" is not in the mapping catalog", "no DDSQL"}},
		{name: "unsupported function", rule: rule("SELECT latest(duration) FROM Transaction WHERE appName = 'a'"), status: StatusManual,
			contains: []string{"latest() has no metric-monitor equivalent"}},
		{name: "baseline on logs", rule: func() model.AlertRule { r := rule("SELECT count(*) FROM Log"); r.Type = "BASELINE"; return r }(), status: StatusManual,
			contains: []string{"BASELINE", "no anomaly mode"}},
		{name: "baseline with subquery", rule: func() model.AlertRule {
			r := rule("SELECT count(*) FROM (SELECT count(*) FROM Transaction FACET appName)")
			r.Type = "BASELINE"
			return r
		}(), status: StatusManual, contains: []string{"cannot do anomaly detection"}},
		{name: "percentage on logs", rule: rule("SELECT percentage(count(*), WHERE level = 'ERROR') FROM Log"), status: StatusManual,
			contains: []string{"percentage() needs a ratio", "CASE/FILTER"}},
		{name: "heartbeat only for absence", rule: rule("SELECT count(*) FROM SystemSample", term("CRITICAL", "ABOVE", 5, 300, "ALL")), status: StatusManual,
			contains: []string{"only maps to a heartbeat"}},
		{name: "unknown attribute becomes DDSQL", rule: rule("SELECT average(duration) FROM Transaction WHERE appName = 'api-gateway' AND request.uri LIKE '%checkout%'"),
			status: StatusAutoDDSQL, contains: []string{"ddsql: no standard Datadog monitor form", `attribute "request.uri"`},
			sql: []string{"SELECT AVG(\"@duration\") AS value", "FROM dd.spans(columns => ARRAY['@duration', 'service', '@request.uri']",
				`AS ("@duration" DECIMAL, service VARCHAR, "@request.uri" VARCHAR)`, "WHERE (service = 'api-gateway' AND \"@request.uri\" LIKE '%checkout%')"}},
		{name: "percentile 97 via DDSQL", rule: rule("SELECT percentile(duration, 97) FROM Transaction WHERE appName = 'api-gateway' FACET name"),
			status: StatusAutoDDSQL, contains: []string{"p97"},
			sql: []string{"APPROX_PERCENTILE(0.97) WITHIN GROUP (ORDER BY \"@duration\")", "resource_name", "GROUP BY resource_name"}},
		{name: "subquery via DDSQL", rule: rule("SELECT max(c) FROM (SELECT count(*) AS c FROM Transaction FACET appName)"),
			status: StatusAutoDDSQL, contains: []string{"FROM (subquery)"},
			sql: []string{"SELECT MAX(c) AS value", "FROM (SELECT service, COUNT(*) AS c", "GROUP BY service) AS sub0"}},
		{name: "join via DDSQL", rule: rule("SELECT count(*) FROM Transaction JOIN (SELECT uniqueCount(session) AS s FROM PageView FACET appName) ON appName WHERE appName = 'x'"),
			status: StatusAutoDDSQL, contains: []string{"JOIN has no standard"},
			sql: []string{"JOIN (SELECT \"@application.name\", COUNT(DISTINCT \"@session.id\") AS s", "FROM dd.rum(", "AS j1 ON service"}},
		{name: "uniqueCount on apm falls to DDSQL", rule: rule("SELECT uniqueCount(userAgent) FROM Transaction WHERE appName = 'a'"),
			status: StatusAutoDDSQL, sql: []string{"COUNT(DISTINCT \"@userAgent\")"}},
		{name: "filter on spans not drafted", rule: rule("SELECT filter(average(duration), WHERE request.uri = '/x') FROM Transaction"),
			status: StatusManual, contains: []string{"CASE/FILTER"}},
		{name: "compare with", rule: rule("SELECT count(*) FROM Transaction COMPARE WITH 1 week ago"), status: StatusManual, contains: []string{"COMPARE WITH"}},
		{name: "regex where on logs falls to DDSQL", rule: rule("SELECT count(*) FROM Log WHERE message RLIKE 'time.*out'"), status: StatusAutoDDSQL,
			sql: []string{"REGEXP_LIKE(message, 'time.*out')", "dd.logs("}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tr(t, tc.rule)
			if r.Status != tc.status {
				t.Fatalf("status = %s want %s\nreasons=%v\nddsql=%s", r.Status, tc.status, r.Reasons, r.DDSQL)
			}
			for _, s := range tc.contains {
				if !hasReason(r, s) {
					t.Errorf("reasons lack %q: %v", s, r.Reasons)
				}
			}
			for _, s := range tc.sql {
				if !strings.Contains(r.DDSQL, s) {
					t.Errorf("DDSQL lacks %q:\n%s", s, r.DDSQL)
				}
			}
			if tc.status == StatusAutoDDSQL {
				if r.DDSQLPlacement == "" || r.Monitor.Query != "" || r.Deployable() {
					t.Errorf("ddsql result shape wrong: %+v", r)
				}
				if r.Monitor.Options.Thresholds.Critical == nil {
					t.Error("ddsql draft keeps NR thresholds")
				}
			}
			if tc.status == StatusManual && (r.DDSQL != "" || r.Monitor.Query != "") {
				t.Errorf("manual result has output")
			}
			if len(r.Reasons) == 0 && tc.status != StatusAuto {
				t.Errorf("non-auto result has no reasons")
			}
		})
	}
}

func TestIgnoredFieldsAddReasons(t *testing.T) {
	r := rule("SELECT count(*) FROM Transaction WHERE appName = 'a' SINCE 5 minutes ago TIMESERIES LIMIT 10")
	r.SlideBy = 30
	r.AggregationMethod = "CADENCE"
	r.AggregationTimer = 15
	r.Enabled = false
	res := TranslateRule(r, model.AlertPolicy{ID: "1", Name: "p", IncidentPreference: "PER_POLICY"}, nil, cat(t))
	for _, s := range []string{"slide_by=30s", "aggregation_method=CADENCE", "aggregation_timer=15s", "SINCE, TIMESERIES, LIMIT", "PER_POLICY", "disabled"} {
		if !hasReason(res, s) {
			t.Errorf("no reason for %q: %v", s, res.Reasons)
		}
	}
	if res.Monitor.DraftStatus != "draft" {
		t.Errorf("disabled rule should become a draft monitor, got %q", res.Monitor.DraftStatus)
	}
	found := false
	for _, tg := range res.Monitor.Tags {
		if tg == "nr-enabled:false" {
			found = true
		}
	}
	if !found {
		t.Errorf("tags %v", res.Monitor.Tags)
	}
}

func TestNoDataVariants(t *testing.T) {
	r := rule("SELECT count(*) FROM Transaction WHERE appName = 'a'", term("CRITICAL", "BELOW", 1, 600, "ALL"))
	r.ExpirationDuration = 1200
	r.OpenViolationOnExpiration = true
	res := tr(t, r)
	if !res.Monitor.Options.NotifyNoData || res.Monitor.Options.NoDataTimeframe != 20 || hasReason(res, "shorter than twice") {
		t.Errorf("%+v %v", res.Monitor.Options, res.Reasons)
	}
	r.OpenViolationOnExpiration = false
	r.CloseViolationsOnExpiration = true
	res = tr(t, r)
	if res.Monitor.Options.NotifyNoData || !hasReason(res, "close_violations_on_expiration") {
		t.Errorf("%+v %v", res.Monitor.Options, res.Reasons)
	}
	r.CloseViolationsOnExpiration = false
	res = tr(t, r)
	if res.Monitor.Options.NotifyNoData || !hasReason(res, "expiration_duration=1200s set without") {
		t.Errorf("%v", res.Reasons)
	}
	r.ExpirationDuration = 0
	r.OpenViolationOnExpiration = true
	res = tr(t, r)
	if !hasReason(res, "expiration_duration is 0") {
		t.Errorf("%v", res.Reasons)
	}
	// short expiration is raised to 2 minutes
	r = rule("SELECT count(*) FROM Transaction WHERE appName = 'a'", term("CRITICAL", "BELOW", 1, 60, "ALL"))
	r.ExpirationDuration = 30
	r.OpenViolationOnExpiration = true
	res = tr(t, r)
	if res.Monitor.Options.NoDataTimeframe != 2 {
		t.Errorf("no_data_timeframe = %d", res.Monitor.Options.NoDataTimeframe)
	}
}

func TestBaselineDirections(t *testing.T) {
	for dir, want := range map[string]string{"UPPER_ONLY": "direction='above'", "LOWER_ONLY": "direction='below'", "UPPER_AND_LOWER": "direction='both'", "": "direction='both'"} {
		r := rule("SELECT average(duration) FROM Transaction WHERE appName = 'a'", term("CRITICAL", "ABOVE", 4, 900, "ALL"))
		r.Type = "BASELINE"
		r.BaselineDirection = dir
		res := tr(t, r)
		if res.Status != StatusAutoWarn || !strings.Contains(res.Monitor.Query, want) || !strings.Contains(res.Monitor.Query, "alert_window='last_15m'") {
			t.Errorf("%q: %s %s", dir, res.Status, res.Monitor.Query)
		}
		if res.Monitor.Options.ThresholdWindows == nil || res.Monitor.Options.ThresholdWindows.TriggerWindow != "last_15m" {
			t.Errorf("threshold windows: %+v", res.Monitor.Options.ThresholdWindows)
		}
	}
	// baseline on an infra expression (100 - idle) cannot be wrapped in anomalies()
	r := rule("SELECT average(cpuPercent) FROM SystemSample")
	r.Type = "BASELINE"
	if res := tr(t, r); res.Status != StatusManual {
		t.Errorf("status %s", res.Status)
	}
}

func TestHandles(t *testing.T) {
	cases := []struct {
		t       model.NotifyTarget
		handle  string
		reason  string
		warning bool
	}{
		{model.NotifyTarget{Name: "Ops", Kind: "EMAIL", Address: "ops@example.com"}, "@ops@example.com", "", false},
		{model.NotifyTarget{Name: "Ops", Kind: "EMAIL"}, "", "no address", true},
		{model.NotifyTarget{Name: "Pager Hook!", Kind: "WEBHOOK", Address: "https://x.invalid"}, "@webhook-pager-hook", "webhook integration", false},
		{model.NotifyTarget{Name: "#alerts", Kind: "SLACK"}, "", "Slack target", true},
		{model.NotifyTarget{Name: "oncall", Kind: "PAGERDUTY"}, "", "PagerDuty target", true},
		{model.NotifyTarget{Name: "x", Kind: "OTHER"}, "", "no automatic Datadog handle", true},
	}
	for _, tc := range cases {
		h, reason := Handle(tc.t)
		if h != tc.handle || !strings.Contains(reason, tc.reason) {
			t.Errorf("%v: handle %q reason %q", tc.t, h, reason)
		}
		if tc.warning != strings.HasPrefix(reason, PrefixWarn) {
			t.Errorf("%v: warn prefix mismatch: %q", tc.t, reason)
		}
	}
	// a Slack target downgrades the rule to auto_warn but keeps the email handle
	r := TranslateRule(rule("SELECT count(*) FROM Transaction WHERE appName = 'a'"), model.AlertPolicy{ID: "1", Name: "p"},
		[]model.NotifyTarget{{Name: "E", Kind: "EMAIL", Address: "a@b.c"}, {Name: "#s", Kind: "SLACK"}, {Name: "E2", Kind: "EMAIL", Address: "a@b.c"}}, cat(t))
	if r.Status != StatusAutoWarn || len(r.Handles) != 1 {
		t.Errorf("%s %v", r.Status, r.Handles)
	}
}

func TestSlugAndSummary(t *testing.T) {
	if got := Slug("[migrate-test] APM Errors and Availability"); got != "migrate-test-apm-errors-and-availability" {
		t.Errorf("slug = %q", got)
	}
	if Slug("***") != "" {
		t.Error("slug of punctuation")
	}
	s := Summarize([]Result{{Status: StatusAuto}, {Status: StatusManual}, {Status: StatusManual}})
	if s.String() != "3 items: auto=1 auto_ddsql=0 auto_warn=0 manual=2" {
		t.Errorf("%s", s)
	}
}

func TestNilCatalog(t *testing.T) {
	r := TranslateRule(rule("SELECT count(*) FROM Transaction"), model.AlertPolicy{}, nil, nil)
	if r.Status != StatusManual {
		t.Errorf("%s", r.Status)
	}
}

func TestMessageContent(t *testing.T) {
	rs := TranslateAll(testbedInventory(), cat(t))
	m := rs[0].Monitor.Message
	for _, s := range []string{"p95 response time of api-gateway is high.", "{{#is_alert}}CRITICAL:", "{{#is_warning}}WARNING:", "{{#is_recovery}}", "id 2001", "Notify: @qa@example.invalid @webhook-migrate-test-webhook-dummy"} {
		if !strings.Contains(m, s) {
			t.Errorf("message lacks %q:\n%s", s, m)
		}
	}
	if strings.Contains(m, "is_no_data") {
		t.Error("no-data block without notify_no_data")
	}
	if !strings.Contains(rs[6].Monitor.Message, "{{#is_no_data}}") {
		t.Error("loss-of-signal message lacks no-data block")
	}
}

// The shared fixture used by other packages must match the hand-built inventory.
func TestTestbedFixtureInSync(t *testing.T) {
	want, err := json.Marshal(testbedInventory())
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testbed", "golden", "testbed_inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv model.Inventory
	if err := json.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(inv)
	if string(got) != string(want) {
		t.Errorf("testbed/golden/testbed_inventory.json is out of sync with testbedInventory()")
	}
}

// A catalog warn: on an attribute is surfaced whenever the attribute filters or
// groups a monitor (mountPoint: Linux's device tag is the block device).
func TestAttributeWarn(t *testing.T) {
	for name, q := range map[string]string{
		"facet":  "SELECT max(diskUsedPercent) FROM StorageSample WHERE hostname = 'h1' FACET mountPoint",
		"filter": "SELECT max(diskUsedPercent) FROM StorageSample WHERE hostname = 'h1' AND mountPoint = '/'",
		"in":     "SELECT max(diskUsedPercent) FROM StorageSample WHERE mountPoint IN ('/', '/var')",
	} {
		t.Run(name, func(t *testing.T) {
			r := tr(t, rule(q))
			if r.Status != StatusAutoWarn || !hasReason(r, "warn: mountPoint maps to Datadog's device tag") || !hasReason(r, "use_mount: true") {
				t.Errorf("status = %s, reasons %v", r.Status, r.Reasons)
			}
		})
	}
	t.Run("no mountPoint, no warning", func(t *testing.T) {
		r := tr(t, rule("SELECT max(diskUsedPercent) FROM StorageSample WHERE hostname = 'h1' FACET device"))
		if hasReason(r, "use_mount") {
			t.Errorf("unexpected warning: %v", r.Reasons)
		}
	})
}

// memoryUsedBytes is total - usable: a monitor query is the arithmetic of the
// two metric queries, each with the same aggregator, scope, group-by and rollup.
func TestMultiMetricAttributeMonitor(t *testing.T) {
	cases := []struct {
		name  string
		rule  model.AlertRule
		query string
		stat  Status
	}{
		{"average above 1e10", rule("SELECT average(memoryUsedBytes) FROM SystemSample", term("CRITICAL", "ABOVE", 1e10, 300, "ALL")),
			"avg(last_5m):avg:system.mem.total{*} - avg:system.mem.usable{*} > 10000000000", StatusAuto},
		{"scope and facet reach both operands", rule("SELECT average(memoryUsedBytes) FROM SystemSample WHERE hostname = 'Crusader' FACET hostname", term("CRITICAL", "ABOVE", 1e10, 300, "ALL")),
			"avg(last_5m):avg:system.mem.total{host:Crusader} by {host} - avg:system.mem.usable{host:Crusader} by {host} > 10000000000", StatusAuto},
		{"each operand is rolled up per bucket", rule("SELECT average(memoryUsedBytes) FROM SystemSample FACET hostname", term("CRITICAL", "ABOVE", 1e10, 600, "ALL")),
			"min(last_10m):avg:system.mem.total{*} by {host}.rollup(avg, 300) - avg:system.mem.usable{*} by {host}.rollup(avg, 300) > 10000000000", StatusAuto},
		{"at least once uses max over the buckets", rule("SELECT average(memoryUsedBytes) FROM SystemSample", term("CRITICAL", "ABOVE", 1e10, 600, "AT_LEAST_ONCE")),
			"max(last_10m):avg:system.mem.total{*}.rollup(avg, 300) - avg:system.mem.usable{*}.rollup(avg, 300) > 10000000000", StatusAuto},
		{"below", rule("SELECT average(memoryUsedBytes) FROM SystemSample", term("CRITICAL", "BELOW", 1e9, 600, "ALL")),
			"max(last_10m):avg:system.mem.total{*}.rollup(avg, 300) - avg:system.mem.usable{*}.rollup(avg, 300) < 1000000000", StatusAuto},
		{"sum distributes", rule("SELECT sum(memoryUsedBytes) FROM SystemSample", term("CRITICAL", "ABOVE", 1e10, 300, "ALL")),
			"sum(last_5m):sum:system.mem.total{*} - sum:system.mem.usable{*} > 10000000000", StatusAuto},
		{"single-metric attributes are unchanged", rule("SELECT average(memoryUsedPercent) FROM SystemSample FACET hostname", term("CRITICAL", "ABOVE", 90, 300, "ALL")),
			"avg(last_5m):100 - avg:system.mem.pct_usable{*} by {host} * 100 > 90", StatusAuto},
		{"memoryTotalBytes is unchanged", rule("SELECT max(memoryTotalBytes) FROM SystemSample"),
			"max(last_5m):max:system.mem.total{*} > 10", StatusAutoWarn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tr(t, tc.rule)
			if r.Status != tc.stat || r.Monitor.Query != tc.query {
				t.Errorf("status = %s query =\n%s\nwant %s\n%s\nreasons %v", r.Status, r.Monitor.Query, tc.stat, tc.query, r.Reasons)
			}
		})
	}
	// max and min of an arithmetic of metrics are not exact: manual, with the reason
	for _, fn := range []string{"max", "min"} {
		r := tr(t, rule("SELECT "+fn+"(memoryUsedBytes) FROM SystemSample WHERE hostname = 'Crusader'"))
		if r.Status != StatusManual || !hasReason(r, "several metrics (system.mem.total, system.mem.usable)") || !hasReason(r, "use average() or latest()") {
			t.Errorf("%s: status = %s, reasons %v", fn, r.Status, r.Reasons)
		}
	}
	// a baseline cannot wrap arithmetic in anomalies()
	b := rule("SELECT average(memoryUsedBytes) FROM SystemSample")
	b.Type = "BASELINE"
	if r := tr(t, b); r.Status == StatusAuto && strings.Contains(r.Monitor.Query, "anomalies(") {
		t.Errorf("baseline over an arithmetic must not be wrapped in anomalies(): %s", r.Monitor.Query)
	}
}
