package datadog

import (
	"encoding/json"
	"strings"
	"testing"
)

// Outbound HTTP client calls: the external-service metric and Span client calls
// map to the trace.http.request.* trace metrics. Helpers are in metric_apm_test.go.

const externalNote = "note: New Relic external-service metric mapped to Datadog trace metrics for outbound HTTP (trace.http.request); external.host -> peer.service (the called service, Datadog's highest-priority peer tag for inferred services; finer than New Relic's host, so one New Relic host series can split into several Datadog series)"

func TestExternalRate(t *testing.T) {
	r := metricWidget(t, "SELECT rate(count(apm.service.external.host.duration), 1 minute) FROM Metric WHERE appName IN ("+metricApps+") FACET appName, external.host TIMESERIES AUTO")
	if r.Status != StatusAuto {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	q, f := queryAndFormula(t, r)
	if want := "sum:trace.http.request.hits" + metricScope + " by {service,peer.service}.as_rate()"; q != want {
		t.Errorf("query = %s\nwant    %s", q, want)
	}
	if f != "(query1 * 60)" {
		t.Errorf("formula = %s", f)
	}
	if !widgetHasReason(r, externalNote) {
		t.Errorf("reasons: %v", r.Reasons)
	}
	// A rate is a count, not a duration: no timing-start warning.
	if widgetHasReason(r, "warn: "+warnExternalDuration) {
		t.Errorf("unexpected duration warn: %v", r.Reasons)
	}
}

func TestExternalAverage(t *testing.T) {
	r := metricWidget(t, "SELECT average(apm.service.external.host.duration) FROM Metric WHERE appName IN ("+metricApps+") FACET appName, external.host TIMESERIES AUTO")
	if r.Status != StatusAutoWarn {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	qs, fs := queriesAndFormulas(t, r)
	wantQ := []string{
		"query1=sum:trace.http.request" + metricScope + " by {service,peer.service}",
		"query2=sum:trace.http.request.hits" + metricScope + " by {service,peer.service}.as_count()",
	}
	if len(qs) != 2 || qs[0] != wantQ[0] || qs[1] != wantQ[1] {
		t.Errorf("queries = %v\nwant     %v", qs, wantQ)
	}
	if len(fs) != 1 || fs[0] != "(query1 / query2)" {
		t.Errorf("formulas = %v", fs)
	}
	if !widgetHasReason(r, externalNote) || !widgetHasReason(r, weightedMeanNote) {
		t.Errorf("reasons: %v", r.Reasons)
	}
	if !widgetHasReason(r, "warn: "+warnExternalDuration) {
		t.Errorf("reasons lack the duration timing warn: %v", r.Reasons)
	}
}

func TestExternalWhereHostWarns(t *testing.T) {
	r := metricWidget(t, "SELECT average(apm.service.external.host.duration) FROM Metric WHERE appName IN ("+metricApps+") AND external.host = 'inventory-service' FACET appName, external.host TIMESERIES AUTO")
	if r.Status != StatusAutoWarn {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
	qs, _ := queriesAndFormulas(t, r)
	if len(qs) != 2 || !strings.Contains(qs[0], "peer.service:inventory-service") || !strings.Contains(qs[1], "peer.service:inventory-service") {
		t.Errorf("queries = %v", qs)
	}
	if !widgetHasReason(r, "warn: external.host is a host name in New Relic but peer.service is a service name in Datadog") {
		t.Errorf("reasons: %v", r.Reasons)
	}
	// Without a filter on external.host there is no such warning.
	r = metricWidget(t, "SELECT average(apm.service.external.host.duration) FROM Metric WHERE appName IN ("+metricApps+") FACET appName, external.host TIMESERIES AUTO")
	if widgetHasReason(r, "is a host name in New Relic") {
		t.Errorf("unexpected warn: %v", r.Reasons)
	}
}

func queriesAndFormulas(t *testing.T, r WidgetResult) ([]string, []string) {
	t.Helper()
	b, _ := json.Marshal(requestOf(t, r))
	var g struct {
		Queries  []struct{ Name, Query string } `json:"queries"`
		Formulas []struct{ Formula string }     `json:"formulas"`
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	var qs, fs []string
	for _, q := range g.Queries {
		qs = append(qs, q.Name+"="+q.Query)
	}
	for _, f := range g.Formulas {
		fs = append(fs, f.Formula)
	}
	return qs, fs
}

func TestSpanClientErrorPercentage(t *testing.T) {
	for _, extra := range []string{"", " AND category = 'http'"} {
		r := metricWidget(t, "SELECT percentage(count(*), WHERE http.statusCode >= 400) FROM Span WHERE entity.name IN ("+metricApps+") AND span.kind = 'client'"+extra+" FACET entity.name TIMESERIES AUTO")
		if r.Status != StatusAutoWarn {
			t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
		}
		qs, fs := queriesAndFormulas(t, r)
		// query1 is the errors (numerator), query2 the hits, as for percentage(count(*), WHERE error IS true).
		wantQ := []string{
			"query1=sum:trace.http.request.errors" + metricScope + " by {service}.as_count()",
			"query2=sum:trace.http.request.hits" + metricScope + " by {service}.as_count()",
		}
		if len(qs) != 2 || qs[0] != wantQ[0] || qs[1] != wantQ[1] {
			t.Errorf("queries = %v\nwant     %v", qs, wantQ)
		}
		if len(fs) != 1 || fs[0] != "(query1 / query2 * 100)" {
			t.Errorf("formulas = %v", fs)
		}
		for _, sub := range []string{
			"note: New Relic Span client calls (span.kind = 'client') mapped to Datadog trace.http.request.* trace metrics",
			"warn: Datadog marks outbound HTTP client spans as errors by status code per DD_TRACE_HTTP_CLIENT_ERROR_STATUSES (Java default 400-499)",
			"warn: New Relic Span data is sampled; Datadog trace metrics count every call",
		} {
			if !widgetHasReason(r, sub) {
				t.Errorf("reasons lack %q: %v", sub, r.Reasons)
			}
		}
	}
}

func TestSpanClientErrorIsTrue(t *testing.T) {
	r := metricWidget(t, "SELECT percentage(count(*), WHERE error IS true) FROM Span WHERE entity.name IN ("+metricApps+") AND span.kind = 'client' FACET entity.name TIMESERIES AUTO")
	if r.Status != StatusAutoWarn {
		t.Fatalf("status = %s\n%v", r.Status, r.Reasons)
	}
}

func TestHTTPClientStaysManual(t *testing.T) {
	where := " WHERE appName IN (" + metricApps + ") FACET appName, external.host TIMESERIES AUTO"
	span := " FROM Span WHERE entity.name IN (" + metricApps + ") AND span.kind = "
	cases := []struct {
		name, nrql, reason string
	}{
		{"external max", "SELECT max(apm.service.external.host.duration) FROM Metric" + where, "function max() on Metric is not mapped"},
		{"external count", "SELECT count(apm.service.external.host.duration) FROM Metric" + where, `metric "apm.service.external.host.duration" is not mapped`},
		{"external sum", "SELECT sum(apm.service.external.host.duration) FROM Metric" + where, "function sum() on Metric is not mapped"},
		{"external with transactionType", "SELECT average(apm.service.external.host.duration) FROM Metric WHERE appName IN (" + metricApps + ") AND transactionType = 'Web' FACET appName TIMESERIES AUTO", `attribute "transactionType"`},
		{"span server", "SELECT percentage(count(*), WHERE http.statusCode >= 400)" + span + "'server' FACET entity.name TIMESERIES AUTO", `attribute "span.kind" of Span is not in the mapping catalog`},
		{"span client other condition", "SELECT percentage(count(*), WHERE http.statusCode >= 500)" + span + "'client' FACET entity.name TIMESERIES AUTO", "condition http.statusCode >= 500 is not"},
		{"span client other attribute", "SELECT percentage(count(*), WHERE name = 'x')" + span + "'client' FACET entity.name TIMESERIES AUTO", "condition name = 'x' is not"},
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

// Other aggregations over Span client calls are not mapped to a trace metric
// widget; as before they only get a DDSQL draft (never an auto widget).
func TestSpanClientOtherAggregationsNotAuto(t *testing.T) {
	for _, sel := range []string{"count(*)", "average(duration)"} {
		r := metricWidget(t, "SELECT "+sel+" FROM Span WHERE entity.name IN ("+metricApps+") AND span.kind = 'client' FACET entity.name TIMESERIES AUTO")
		if r.Status == StatusAuto || r.Status == StatusAutoWarn {
			t.Errorf("%s: status = %s\n%v", sel, r.Status, r.Reasons)
		}
		if !widgetHasReason(r, "only percentage(count(*), WHERE http.statusCode >= 400) is mapped on Span client calls") {
			t.Errorf("%s: reasons: %v", sel, r.Reasons)
		}
	}
}
