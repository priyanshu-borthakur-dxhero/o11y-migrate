package datadog

import (
	"encoding/json"
	"strings"
	"testing"
)

const metricApps = "'api-gateway', 'order-service', 'inventory-service', 'pricing-service', 'notification-service'"

const metricScope = "{service IN (api-gateway,order-service,inventory-service,pricing-service,notification-service)}"

func metricWidget(t *testing.T, nrqlText string) WidgetResult {
	t.Helper()
	return oneWidget(t, wdg("m", "viz.line", "M", nrqlText))
}

func queryAndFormula(t *testing.T, r WidgetResult) (string, string) {
	t.Helper()
	req := requestOf(t, r)
	b, _ := json.Marshal(req)
	var g struct {
		Queries  []struct{ Query string }   `json:"queries"`
		Formulas []struct{ Formula string } `json:"formulas"`
	}
	if err := json.Unmarshal(b, &g); err != nil || len(g.Queries) != 1 || len(g.Formulas) != 1 {
		t.Fatalf("unexpected request %s (%v)", b, err)
	}
	return g.Queries[0].Query, g.Formulas[0].Formula
}

func widgetHasReason(r WidgetResult, sub string) bool {
	for _, x := range r.Reasons {
		if strings.Contains(x, sub) {
			return true
		}
	}
	return false
}

const apmMetricNote = "note: New Relic APM dimensional metric mapped to Datadog trace metrics"

func TestMetricRate(t *testing.T) {
	r := metricWidget(t, "SELECT rate(count(apm.service.transaction.duration), 1 minute) FROM Metric WHERE appName IN ("+metricApps+") AND transactionType = 'Web' FACET appName TIMESERIES AUTO")
	if r.Status != StatusAuto {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	q, f := queryAndFormula(t, r)
	if want := "sum:trace.servlet.request.hits" + metricScope + " by {service}.as_rate()"; q != want {
		t.Errorf("query = %s\nwant    %s", q, want)
	}
	if f != "(query1 * 60)" {
		t.Errorf("formula = %s", f)
	}
	if !widgetHasReason(r, apmMetricNote) || !widgetHasReason(r, "note: web transactions are the servlet.request entry spans in Datadog, so the filter is implicit") {
		t.Errorf("reasons: %v", r.Reasons)
	}
}

func TestMetricErrorCount(t *testing.T) {
	r := metricWidget(t, "SELECT count(apm.service.error.count) FROM Metric WHERE appName IN ("+metricApps+") FACET appName TIMESERIES AUTO")
	if r.Status != StatusAutoWarn {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	q, f := queryAndFormula(t, r)
	if want := "sum:trace.servlet.request.errors" + metricScope + " by {service}.as_count()"; q != want {
		t.Errorf("query = %s\nwant    %s", q, want)
	}
	if f != "query1" {
		t.Errorf("formula = %s", f)
	}
	if !widgetHasReason(r, apmMetricNote) || !widgetHasReason(r, "warn: error definitions differ") {
		t.Errorf("reasons: %v", r.Reasons)
	}
}

func TestMetricAverageDuration(t *testing.T) {
	r := metricWidget(t, "SELECT average(apm.service.transaction.duration) FROM Metric WHERE appName IN ("+metricApps+") AND transactionType = 'Web' FACET appName TIMESERIES AUTO")
	if r.Status != StatusAuto {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	qs, fs := queriesAndFormulas(t, r)
	wantQ := []string{
		"query1=sum:trace.servlet.request" + metricScope + " by {service}",
		"query2=sum:trace.servlet.request.hits" + metricScope + " by {service}.as_count()",
	}
	if len(qs) != 2 || qs[0] != wantQ[0] || qs[1] != wantQ[1] {
		t.Errorf("queries = %v\nwant     %v", qs, wantQ)
	}
	if len(fs) != 1 || fs[0] != "(query1 / query2)" {
		t.Errorf("formulas = %v", fs)
	}
	if !widgetHasReason(r, apmMetricNote) || !widgetHasReason(r, "note: web transactions are the servlet.request entry spans in Datadog, so the filter is implicit") || !widgetHasReason(r, weightedMeanNote) {
		t.Errorf("reasons: %v", r.Reasons)
	}
}

const weightedMeanNote = "note: average(duration) is the request-weighted mean, as in New Relic: the sum of the durations divided by the number of calls"

// average(duration) is the request-weighted mean for every widget type: sum of
// the durations over the number of calls, both summed over the window (scalar
// widgets) or the rollup interval (timeseries). An avg: query would average the
// per-interval averages.
func TestAverageDurationIsWeighted(t *testing.T) {
	const sel = "SELECT average(duration) AS 'Avg' FROM Transaction WHERE appName = 'api-gateway' "
	cases := []struct {
		name, viz, nrql string
		scalar          bool
		by, rollup      string
	}{
		{"timeseries auto", "viz.line", sel + "TIMESERIES AUTO", false, "", ""},
		{"timeseries rollup", "viz.line", sel + "TIMESERIES 5 minutes", false, "", ".rollup(sum, 300)"},
		{"billboard", "viz.billboard", sel, true, "", ""},
		{"table", "viz.table", sel + "FACET name", true, " by {resource_name}", ""},
		{"bar", "viz.bar", sel + "FACET name", true, " by {resource_name}", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := oneWidget(t, wdg("w", c.viz, "Avg duration", c.nrql))
			if r.Status != StatusAuto {
				t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
			}
			var g struct {
				Queries []struct {
					Name, Query, Aggregator string
				} `json:"queries"`
				Formulas []struct{ Formula, Alias string } `json:"formulas"`
			}
			b, _ := json.Marshal(requestOf(t, r))
			if err := json.Unmarshal(b, &g); err != nil || len(g.Queries) != 2 || len(g.Formulas) != 1 {
				t.Fatalf("unexpected request %s (%v)", b, err)
			}
			wantSum := "sum:trace.servlet.request{service:api-gateway}" + c.by + c.rollup
			wantHits := "sum:trace.servlet.request.hits{service:api-gateway}" + c.by + ".as_count()" + c.rollup
			if g.Queries[0].Query != wantSum || g.Queries[1].Query != wantHits {
				t.Errorf("queries = %q, %q\nwant      %q, %q", g.Queries[0].Query, g.Queries[1].Query, wantSum, wantHits)
			}
			if g.Formulas[0].Formula != "(query1 / query2)" {
				t.Errorf("formula = %s", g.Formulas[0].Formula)
			}
			for _, q := range g.Queries {
				switch {
				case c.scalar && q.Aggregator != "sum":
					t.Errorf("%s aggregator = %q, want sum", q.Name, q.Aggregator)
				case !c.scalar && q.Aggregator != "":
					t.Errorf("%s has aggregator %q on a timeseries", q.Name, q.Aggregator)
				}
			}
			if !widgetHasReason(r, weightedMeanNote) {
				t.Errorf("reasons: %v", r.Reasons)
			}
		})
	}
}

func TestMetricCountTransactions(t *testing.T) {
	r := metricWidget(t, "SELECT count(apm.service.transaction.duration) FROM Metric WHERE appName = 'api-gateway' FACET appName TIMESERIES AUTO")
	if r.Status != StatusAuto {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	if q, _ := queryAndFormula(t, r); q != "sum:trace.servlet.request.hits{service:api-gateway} by {service}.as_count()" {
		t.Errorf("query = %s", q)
	}
}

func TestMetricStaysManual(t *testing.T) {
	where := " WHERE appName IN (" + metricApps + ") FACET appName TIMESERIES AUTO"
	cases := []struct {
		name, nrql, reason string
	}{
		{"unmapped metric", "SELECT average(apm.service.foo) FROM Metric" + where, `metric "apm.service.foo" is not mapped`},
		{"unmapped external metric", "SELECT count(apm.service.external.host.duration) FROM Metric" + where, `metric "apm.service.external.host.duration" is not mapped`},
		{"unmapped function", "SELECT max(apm.service.transaction.duration) FROM Metric" + where, "function max() on Metric is not mapped"},
		{"function on the error metric", "SELECT average(apm.service.error.count) FROM Metric" + where, `function average() of metric "apm.service.error.count" is not mapped`},
		{"rate of the error metric", "SELECT rate(count(apm.service.error.count), 1 minute) FROM Metric" + where, `function rate() of metric "apm.service.error.count" is not mapped`},
		{"count star", "SELECT count(*) FROM Metric" + where, "needs a metric name"},
		{"transactionType Other", "SELECT average(apm.service.transaction.duration) FROM Metric WHERE appName IN (" + metricApps + ") AND transactionType = 'Other' FACET appName TIMESERIES AUTO", "transactionType = 'Other' is not mapped"},
		{"transactionType IN", "SELECT average(apm.service.transaction.duration) FROM Metric WHERE appName IN (" + metricApps + ") AND transactionType IN ('Web', 'Other') FACET appName TIMESERIES AUTO", "is not mapped; only transactionType = 'Web' is"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := metricWidget(t, c.nrql)
			if r.Status != StatusManual {
				t.Fatalf("status = %s, want manual\n%v", r.Status, r.Reasons)
			}
			if !widgetHasReason(r, "manual: ") || !widgetHasReason(r, c.reason) {
				t.Errorf("reasons lack %q: %v", c.reason, r.Reasons)
			}
		})
	}
}

// FROM Transaction keeps its own behaviour: transactionType is still unmapped there.
func TestTransactionTypeStillUnmappedOnTransaction(t *testing.T) {
	r := metricWidget(t, "SELECT count(*) FROM Transaction WHERE appName = 'a' AND transactionType = 'Web' FACET appName TIMESERIES AUTO")
	if r.Status == StatusAuto || r.Status == StatusAutoWarn {
		t.Fatalf("status = %s, FROM Transaction must not accept transactionType in this step\n%v", r.Status, r.Reasons)
	}
}
