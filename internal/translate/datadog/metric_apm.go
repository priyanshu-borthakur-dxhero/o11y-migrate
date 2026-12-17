package datadog

import (
	"strings"

	"o11y-migrate/internal/nrql"
)

// New Relic APM dimensional metrics (FROM Metric) that have a Datadog trace
// metric equivalent. Only these two are mapped; every other metric name stays a
// manual item.
const (
	nrMetricTxnDuration = "apm.service.transaction.duration"
	nrMetricErrorCount  = "apm.service.error.count"

	// External-service (outbound HTTP) duration, mapped to the trace.http.request
	// metrics of the HttpClientCall catalog event. Only rate(count(...), d) and
	// average(...) of it are mapped.
	nrMetricExternalDuration = "apm.service.external.host.duration"
)

// eventHTTPClient is the catalog event for outbound HTTP client calls.
const eventHTTPClient = "HttpClientCall"

// warnExternalDuration is the reason added to every mapped external-call
// duration (the two agents start timing an HttpURLConnection call at different
// points).
const warnExternalDuration = "Datadog times outbound HTTP calls from connect/request-body send; New Relic's HttpURLConnection timing starts at getResponseCode/getInputStream, so Datadog durations are higher for calls with a request body (POST/PUT) by the connect + send time"

func identName(e nrql.Expr) (string, bool) {
	id, ok := e.(*nrql.Ident)
	if !ok {
		return "", false
	}
	return id.Name, true
}

// normalizeMetricQuery rewrites a FROM Metric query over one of the two mapped
// APM metrics into the equivalent FROM Transaction / TransactionError query, so
// the existing trace-metric path (whereTerms, apmAgg, dashboard formulas) does
// the rest:
//
//	count(apm.service.transaction.duration)         -> count(*)         FROM Transaction
//	rate(count(apm.service.transaction.duration), d) -> rate(count(*), d) FROM Transaction
//	average(apm.service.transaction.duration)       -> average(duration) FROM Transaction
//	count(apm.service.error.count)                  -> count(*)         FROM TransactionError
//
// transactionType = 'Web' is dropped (the trace metrics already cover only the
// entry spans); any other transactionType condition is not mapped.
func (b *builder) normalizeMetricQuery(q *nrql.Query) (*nrql.Query, error) {
	call, ok := q.Select[0].Expr.(*nrql.Call)
	if !ok {
		return nil, cannot("SELECT %s is not a single aggregation function of an APM metric", nrql.ExprString(q.Select[0].Expr))
	}
	fn := strings.ToLower(call.Name)

	// The aggregated metric: the argument of count()/average(), or of the count()
	// inside rate().
	inner := call
	if fn == "rate" {
		if len(call.Args) != 2 {
			return nil, cannot("rate() on Metric needs count(<metric>) and a duration")
		}
		c, isCall := call.Args[0].(*nrql.Call)
		if !isCall || !strings.EqualFold(c.Name, "count") {
			return nil, cannot("only rate(count(<metric>), <duration>) is mapped on Metric")
		}
		inner = c
	} else if fn != "count" && fn != "average" && fn != "avg" {
		return nil, cannot("function %s() on Metric is not mapped (only count, rate(count) and average of an APM metric are)", call.Name)
	}
	if len(inner.Args) != 1 {
		return nil, cannot("%s() on Metric needs exactly one metric name", inner.Name)
	}
	metric, ok := identName(inner.Args[0])
	if !ok {
		return nil, cannot("%s(%s) on Metric needs a metric name", inner.Name, nrql.ExprString(inner.Args[0]))
	}

	innerFn := strings.ToLower(inner.Name)
	var event string
	var sel nrql.Expr
	switch {
	case metric == nrMetricTxnDuration && (innerFn == "average" || innerFn == "avg"):
		event = "Transaction"
		sel = &nrql.Call{Name: "average", Args: []nrql.Expr{&nrql.Ident{Name: "duration"}}}
	case metric == nrMetricTxnDuration && fn == "rate":
		event = "Transaction"
		sel = &nrql.Call{Name: "rate", Args: []nrql.Expr{
			&nrql.Call{Name: "count", Args: []nrql.Expr{&nrql.Star{}}}, call.Args[1]}}
	case metric == nrMetricTxnDuration && innerFn == "count":
		event = "Transaction"
		sel = &nrql.Call{Name: "count", Args: []nrql.Expr{&nrql.Star{}}}
	case metric == nrMetricErrorCount && fn == "count":
		event = "TransactionError"
		sel = &nrql.Call{Name: "count", Args: []nrql.Expr{&nrql.Star{}}}
	case metric == nrMetricExternalDuration && fn == "rate":
		event = eventHTTPClient
		sel = &nrql.Call{Name: "rate", Args: []nrql.Expr{
			&nrql.Call{Name: "count", Args: []nrql.Expr{&nrql.Star{}}}, call.Args[1]}}
	case metric == nrMetricExternalDuration && fn != "rate" && (innerFn == "average" || innerFn == "avg"):
		event = eventHTTPClient
		sel = &nrql.Call{Name: "average", Args: []nrql.Expr{&nrql.Ident{Name: "duration"}}}
	case metric == nrMetricTxnDuration || metric == nrMetricErrorCount:
		return nil, cannotFor(BlockerFunction, call.Name+"() of a Metric", "function %s() of metric %q is not mapped", call.Name, metric)
	default:
		return nil, cannotFor(BlockerMetric, metric, "metric %q is not mapped", metric)
	}

	ev, ok := b.cat.Event(event)
	if !ok {
		return nil, cannotFor(BlockerEventType, event, "event type %q is not in the mapping catalog", event)
	}

	// WHERE: drop transactionType = 'Web', refuse any other transactionType test.
	// (The external-service metric has no transactionType, so it is left to
	// whereTerms, which refuses it as unknown.)
	var rest []nrql.Expr
	dropped := false
	if q.Where != nil {
		for _, t := range flattenAnd(q.Where) {
			if event == eventHTTPClient {
				rest = append(rest, t)
				continue
			}
			if isWebTransactionType(t) {
				dropped = true
				continue
			}
			if tt, isTT := transactionTypeTest(t); isTT {
				return nil, cannot("%s is not mapped; only transactionType = 'Web' is (the trace metrics cover web entry spans)", tt)
			}
			rest = append(rest, t)
		}
	}
	nq := *q
	nq.From = []string{event}
	nq.Select = []nrql.SelectItem{{Expr: sel, Alias: q.Select[0].Alias}}
	switch len(rest) {
	case 0:
		nq.Where = nil
	case 1:
		nq.Where = rest[0]
	default:
		nq.Where = &nrql.Logical{Op: "AND", Operands: rest}
	}

	if event == eventHTTPClient {
		b.note("New Relic external-service metric mapped to Datadog trace metrics for outbound HTTP (trace.http.request); external.host -> peer.service (the called service, Datadog's highest-priority peer tag for inferred services; finer than New Relic's host, so one New Relic host series can split into several Datadog series)")
		if whereMentions(nq.Where, "external.host") {
			b.warn("external.host is a host name in New Relic but peer.service is a service name in Datadog, so a filter on it may not match")
		}
		if metric == nrMetricExternalDuration && fn != "rate" {
			b.warn(warnExternalDuration)
		}
	} else {
		b.note("New Relic APM dimensional metric mapped to Datadog trace metrics")
	}
	if dropped {
		terms, _, err := b.whereTerms(nq.Where, ev)
		if err != nil {
			return nil, err
		}
		op, err := b.apmOperation(terms, ev)
		if err != nil {
			return nil, err
		}
		b.note("web transactions are the %s entry spans in Datadog, so the filter is implicit", op)
	}
	return &nq, nil
}

// whereMentions reports whether a WHERE condition tests the attribute attr.
func whereMentions(where nrql.Expr, attr string) bool {
	found := false
	walkWhere(where, func(e nrql.Expr) {
		var left nrql.Expr
		switch x := e.(type) {
		case *nrql.Comparison:
			left = x.Left
		case *nrql.In:
			left = x.X
		case *nrql.Is:
			left = x.X
		}
		if n, ok := identName(left); ok && strings.EqualFold(n, attr) {
			found = true
		}
	})
	return found
}

// isWebTransactionType matches transactionType = 'Web'.
func isWebTransactionType(e nrql.Expr) bool {
	c, ok := e.(*nrql.Comparison)
	if !ok || c.Op != "=" {
		return false
	}
	if n, ok := identName(c.Left); !ok || !strings.EqualFold(n, "transactionType") {
		return false
	}
	s, ok := c.Right.(*nrql.String)
	return ok && s.Value == "Web"
}

// transactionTypeTest reports whether e is any other condition on
// transactionType, with its text for the reason.
func transactionTypeTest(e nrql.Expr) (string, bool) {
	var left nrql.Expr
	switch x := e.(type) {
	case *nrql.Comparison:
		left = x.Left
	case *nrql.In:
		left = x.X
	case *nrql.Is:
		left = x.X
	default:
		return "", false
	}
	if n, ok := identName(left); ok && strings.EqualFold(n, "transactionType") {
		return nrql.ExprString(e), true
	}
	return "", false
}

// isSpanKindClient matches span.kind = 'client'.
func isSpanKindClient(e nrql.Expr) bool {
	c, ok := e.(*nrql.Comparison)
	if !ok || c.Op != "=" {
		return false
	}
	if n, ok := identName(c.Left); !ok || !strings.EqualFold(n, "span.kind") {
		return false
	}
	s, ok := c.Right.(*nrql.String)
	return ok && s.Value == "client"
}

// isHTTPCategory matches category = 'http' (redundant next to span.kind = 'client').
func isHTTPCategory(e nrql.Expr) bool {
	c, ok := e.(*nrql.Comparison)
	if !ok || c.Op != "=" {
		return false
	}
	if n, ok := identName(c.Left); !ok || !strings.EqualFold(n, "category") {
		return false
	}
	s, ok := c.Right.(*nrql.String)
	return ok && s.Value == "http"
}

// isStatusAtLeast400 matches http.statusCode >= 400.
func isStatusAtLeast400(e nrql.Expr) bool {
	c, ok := e.(*nrql.Comparison)
	if !ok || c.Op != ">=" {
		return false
	}
	if n, ok := identName(c.Left); !ok || !strings.EqualFold(n, "http.statusCode") {
		return false
	}
	n, ok := c.Right.(*nrql.Number)
	return ok && n.Float() == 400
}

// isErrorTrue matches error IS true / error = true.
func isErrorTrue(e nrql.Expr) bool {
	switch x := e.(type) {
	case *nrql.Is:
		n, ok := identName(x.X)
		v, isBool := x.Value.(*nrql.Bool)
		return ok && strings.EqualFold(n, "error") && isBool && v.Value != x.Not
	case *nrql.Comparison:
		n, ok := identName(x.Left)
		return ok && x.Op == "=" && strings.EqualFold(n, "error") && isTrue(x.Right)
	}
	return false
}

// normalizeSpanQuery handles FROM Span WHERE span.kind = 'client' (outbound
// HTTP client calls). Any other Span query is returned unchanged. The one
// mapped shape is
//
//	percentage(count(*), WHERE http.statusCode >= 400) FROM Span WHERE ... span.kind = 'client'
//
// which becomes the error condition of the HttpClientCall event (trace.http.request.*).
func (b *builder) normalizeSpanQuery(q *nrql.Query) (*nrql.Query, error) {
	nq, call, isClient, err := b.clientSpanPercentage(q, q.Select[0].Expr)
	if err != nil || !isClient {
		return q, err
	}
	nq.Select = []nrql.SelectItem{{Expr: call, Alias: q.Select[0].Alias}}
	return nq, nil
}

// clientSpanPercentage rewrites a Span client-call query whose aggregation is
// call (a percentage(count(*), WHERE <error condition>)) to FROM HttpClientCall
// with the condition as "error IS true". isClient is false (and q returned
// as is) when q is not a Span query with span.kind = 'client'.
func (b *builder) clientSpanPercentage(q *nrql.Query, expr nrql.Expr) (*nrql.Query, nrql.Expr, bool, error) {
	if len(q.From) != 1 || !strings.EqualFold(q.From[0], "Span") || q.Where == nil {
		return q, expr, false, nil
	}
	client := false
	for _, t := range flattenAnd(q.Where) {
		client = client || isSpanKindClient(t)
	}
	if !client {
		return q, expr, false, nil
	}
	const only = "only percentage(count(*), WHERE http.statusCode >= 400) is mapped on Span client calls (span.kind = 'client')"
	call, ok := expr.(*nrql.Call)
	if !ok || !strings.EqualFold(call.Name, "percentage") || len(call.Args) != 2 || !isCountStar(call.Args[0]) {
		return nil, nil, true, cannot("%s", only)
	}
	wa, ok := call.Args[1].(*nrql.WhereArg)
	if !ok {
		return nil, nil, true, cannot("%s", only)
	}
	if conds := flattenAnd(wa.Cond); len(conds) != 1 || !(isStatusAtLeast400(conds[0]) || isErrorTrue(conds[0])) {
		return nil, nil, true, cannot("%s; condition %s is not", only, nrql.ExprString(wa.Cond))
	}

	var rest []nrql.Expr
	for _, t := range flattenAnd(q.Where) {
		if !isSpanKindClient(t) && !isHTTPCategory(t) {
			rest = append(rest, t)
		}
	}
	nq := *q
	nq.From = []string{eventHTTPClient}
	switch len(rest) {
	case 0:
		nq.Where = nil
	case 1:
		nq.Where = rest[0]
	default:
		nq.Where = &nrql.Logical{Op: "AND", Operands: rest}
	}
	ncall := &nrql.Call{Name: call.Name, Args: []nrql.Expr{call.Args[0],
		&nrql.WhereArg{Cond: &nrql.Is{X: &nrql.Ident{Name: "error"}, Value: &nrql.Bool{Value: true}}, Alias: wa.Alias}}}

	b.note("New Relic Span client calls (span.kind = 'client') mapped to Datadog trace.http.request.* trace metrics")
	b.warn("New Relic Span data is sampled; Datadog trace metrics count every call, so rates and percentages are comparable but counts are not")
	return &nq, ncall, true, nil
}
