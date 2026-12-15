package datadog

import (
	"o11y-migrate/internal/model"
)

// testbedRules returns the 12 NRQL conditions of testbed/newrelic/alerts.tf
// built by hand (name_prefix "[migrate-test] ", host_name "localhost").

const (
	hostFilter = "hostname LIKE '%localhost%'"
	appList    = "'api-gateway', 'order-service', 'inventory-service', 'pricing-service', 'notification-service'"
)

func term(pri, op string, v float64, dur int, occ string) model.Threshold {
	return model.Threshold{Priority: pri, Operator: op, Value: v, ThresholdDuration: dur, ThresholdOccurrences: occ}
}

func testbedPolicies() []model.AlertPolicy {
	return []model.AlertPolicy{
		{ID: "1001", Name: "[migrate-test] APM Performance", IncidentPreference: "PER_CONDITION"},
		{ID: "1002", Name: "[migrate-test] APM Errors and Availability", IncidentPreference: "PER_CONDITION_AND_TARGET"},
		{ID: "1003", Name: "[migrate-test] Infrastructure", IncidentPreference: "PER_POLICY"},
		{ID: "1004", Name: "[migrate-test] Logs and Browser", IncidentPreference: "PER_CONDITION"},
	}
}

func testbedRules() []model.AlertRule {
	flow := func(r model.AlertRule) model.AlertRule {
		r.Enabled = true
		if r.AggregationMethod == "" {
			r.AggregationMethod = "EVENT_FLOW"
			r.AggregationDelay = 120
		}
		return r
	}
	rules := []model.AlertRule{
		flow(model.AlertRule{ID: "2001", PolicyID: "1001", Name: "[migrate-test] api-gateway p95 latency",
			Description: "p95 response time of api-gateway is high.", Type: "STATIC",
			NRQL:              "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'api-gateway'",
			AggregationWindow: 60, SlideBy: 30,
			Terms: []model.Threshold{term("CRITICAL", "ABOVE", 2, 300, "ALL"), term("WARNING", "ABOVE", 1, 300, "ALL")}}),
		flow(model.AlertRule{ID: "2002", PolicyID: "1001", Name: "[migrate-test] order-service p95 latency anomaly",
			Description: "order-service p95 latency deviates above its learned baseline.", Type: "BASELINE", BaselineDirection: "UPPER_ONLY",
			NRQL:              "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'order-service'",
			AggregationWindow: 300,
			Terms:             []model.Threshold{term("CRITICAL", "ABOVE", 3, 600, "ALL"), term("WARNING", "ABOVE", 2, 600, "ALL")}}),
		flow(model.AlertRule{ID: "2003", PolicyID: "1001", Name: "[migrate-test] order-service Apdex low",
			Description: "Apdex (T=0.5s) of order-service dropped.", Type: "STATIC",
			NRQL:              "SELECT apdex(duration, t: 0.5) FROM Transaction WHERE appName = 'order-service'",
			AggregationWindow: 60,
			Terms:             []model.Threshold{term("CRITICAL", "BELOW", 0.7, 300, "ALL"), term("WARNING", "BELOW", 0.85, 300, "ALL")}}),
	}
	errSvc := []struct {
		id, svc  string
		crit, wn float64
	}{{"2004", "api-gateway", 5, 2}, {"2005", "order-service", 5, 2}, {"2006", "pricing-service", 2, 1}}
	for _, e := range errSvc {
		rules = append(rules, flow(model.AlertRule{ID: e.id, PolicyID: "1002", Name: "[migrate-test] " + e.svc + " error rate",
			Description: "Percentage of failed transactions in " + e.svc + ".", Type: "STATIC",
			NRQL:              "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = '" + e.svc + "'",
			AggregationWindow: 60,
			Terms:             []model.Threshold{term("CRITICAL", "ABOVE", e.crit, 300, "ALL"), term("WARNING", "ABOVE", e.wn, 300, "ALL")}}))
	}
	rules = append(rules,
		flow(model.AlertRule{ID: "2007", PolicyID: "1002", Name: "[migrate-test] inventory-service stopped reporting",
			Description: "No transactions received from inventory-service.", Type: "STATIC",
			NRQL:              "SELECT count(*) FROM Transaction WHERE appName = 'inventory-service'",
			AggregationWindow: 60, ExpirationDuration: 300, OpenViolationOnExpiration: true,
			Terms: []model.Threshold{term("CRITICAL", "BELOW", 1, 300, "ALL")}}),
		flow(model.AlertRule{ID: "2008", PolicyID: "1003", Name: "[migrate-test] host CPU high",
			Description: "CPU utilisation on localhost hosts.", Type: "STATIC",
			NRQL:              "SELECT average(cpuPercent) FROM SystemSample WHERE " + hostFilter + " FACET hostname",
			AggregationWindow: 60,
			Terms:             []model.Threshold{term("CRITICAL", "ABOVE", 90, 300, "ALL"), term("WARNING", "ABOVE", 80, 300, "ALL")}}),
		flow(model.AlertRule{ID: "2009", PolicyID: "1003", Name: "[migrate-test] host disk usage high",
			Description: "Disk usage per mount point on localhost hosts.", Type: "STATIC",
			NRQL:              "SELECT max(diskUsedPercent) FROM StorageSample WHERE " + hostFilter + " FACET hostname, mountPoint",
			AggregationWindow: 300,
			Terms:             []model.Threshold{term("CRITICAL", "ABOVE", 95, 600, "ALL"), term("WARNING", "ABOVE", 85, 600, "ALL")}}),
		flow(model.AlertRule{ID: "2010", PolicyID: "1003", Name: "[migrate-test] host stopped reporting",
			Description: "No SystemSample data from localhost hosts.", Type: "STATIC",
			NRQL:              "SELECT count(*) FROM SystemSample WHERE " + hostFilter,
			AggregationWindow: 60, ExpirationDuration: 600, OpenViolationOnExpiration: true,
			Terms: []model.Threshold{term("CRITICAL", "BELOW", 1, 300, "ALL")}}),
		model.AlertRule{ID: "2011", PolicyID: "1004", Name: "[migrate-test] error log count", Enabled: true,
			Description: "ERROR/FATAL log lines across the storefront services.", Type: "STATIC",
			NRQL:              "SELECT count(*) FROM Log WHERE entity.name IN (" + appList + ") AND level IN ('ERROR', 'FATAL')",
			AggregationWindow: 300, AggregationMethod: "EVENT_TIMER", AggregationTimer: 60,
			Terms: []model.Threshold{term("CRITICAL", "ABOVE", 100, 300, "AT_LEAST_ONCE"), term("WARNING", "ABOVE", 25, 300, "AT_LEAST_ONCE")}},
		flow(model.AlertRule{ID: "2012", PolicyID: "1004", Name: "[migrate-test] storefront-web JS error anomaly",
			Description: "JavaScript error volume in storefront-web deviates from baseline.", Type: "BASELINE", BaselineDirection: "UPPER_ONLY",
			NRQL:              "SELECT count(*) FROM JavaScriptError WHERE appName = 'storefront-web'",
			AggregationWindow: 300,
			Terms:             []model.Threshold{term("CRITICAL", "ABOVE", 4, 600, "ALL")}}),
	)
	return rules
}

func testbedInventory() *model.Inventory {
	return &model.Inventory{
		Source: "newrelic", AccountID: 1,
		Policies: testbedPolicies(),
		Rules:    testbedRules(),
		Destinations: []model.NotifyTarget{
			{ID: "d1", Name: "[migrate-test] Email - QA", Kind: "EMAIL", Address: "qa@example.invalid"},
			{ID: "d2", Name: "[migrate-test] Webhook - dummy", Kind: "WEBHOOK", Address: "https://example.invalid/hook"},
		},
		Workflows: []model.Workflow{
			{ID: "w1", Name: "Route 1", Enabled: true, PolicyIDs: []string{"1001"}, TargetIDs: []string{"d1", "d2"}},
			{ID: "w2", Name: "Route 2", Enabled: true, PolicyIDs: []string{"1002"}, TargetIDs: []string{"d1", "d2"}},
			{ID: "w3", Name: "Route 3", Enabled: true, PolicyIDs: []string{"1003"}, TargetIDs: []string{"d1", "d2"}},
			{ID: "w4", Name: "Route 4", Enabled: true, PolicyIDs: []string{"1004"}, TargetIDs: []string{"d1", "d2"}},
		},
	}
}
