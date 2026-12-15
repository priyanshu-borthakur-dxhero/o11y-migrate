package newrelic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"o11y-migrate/internal/secrets"
	"o11y-migrate/internal/snapshot"
)

// fakeNerdGraph is an in-memory NerdGraph. It dispatches on the document text
// and pages by the cursor variable, like the real API.
type fakeNerdGraph struct {
	t *testing.T

	mu       sync.Mutex
	requests int
	badKey   int
	nonQuery int
	cursors  map[string][]string // route -> cursors seen, in order
}

func (f *fakeNerdGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req gqlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	f.requests++
	if r.Method != http.MethodPost || r.Header.Get("API-Key") != testKey {
		f.badKey++
	}
	if CheckReadOnly(req.Query) != nil {
		f.nonQuery++
	}
	cursor, _ := req.Variables["cursor"].(string)
	route, out := f.route(req, cursor)
	if f.cursors == nil {
		f.cursors = map[string][]string{}
	}
	f.cursors[route] = append(f.cursors[route], cursor)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

type m = map[string]any

func data(v any) m { return m{"data": v} }

func (f *fakeNerdGraph) route(req gqlRequest, cursor string) (string, m) {
	q := req.Query
	switch {
	case strings.Contains(q, "entitySearch("):
		return f.entitySearch(req.Variables["query"].(string), cursor)
	case strings.Contains(q, "entity(guid"):
		return "dashboard", f.dashboard(req.Variables["guid"].(string))
	case strings.Contains(q, "policiesSearch("):
		return "policies", page(cursor, "pol-2",
			m{"nextCursor": "pol-2", "policies": []m{{"id": "11", "name": "Web errors", "incidentPreference": "PER_POLICY"}}},
			m{"nextCursor": nil, "policies": []m{{"id": 12, "name": "Hosts", "incidentPreference": "PER_CONDITION"}}},
			func(v m) m { return data(m{"actor": m{"account": m{"alerts": m{"policiesSearch": v}}}}) })
	case strings.Contains(q, "nrqlConditionsSearch("):
		return "conditions", page(cursor, "cond-2",
			m{"nextCursor": "cond-2", "nrqlConditions": []m{{
				"id": "501", "policyId": "11", "name": "High error rate", "description": "errs", "enabled": true, "type": "STATIC",
				"nrql":       m{"query": "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = 'shop'"},
				"terms":      []m{{"priority": "CRITICAL", "operator": "ABOVE", "threshold": 5.5, "thresholdDuration": 300, "thresholdOccurrences": "ALL"}, {"priority": "WARNING", "operator": "ABOVE", "threshold": 2, "thresholdDuration": 300, "thresholdOccurrences": "ALL"}},
				"signal":     m{"aggregationWindow": 60, "aggregationMethod": "EVENT_FLOW", "aggregationDelay": 120, "aggregationTimer": nil, "slideBy": 30},
				"expiration": m{"expirationDuration": 600, "openViolationOnExpiration": false, "closeViolationsOnExpiration": true},
			}}},
			m{"nextCursor": nil, "nrqlConditions": []m{{
				"id": "502", "policyId": "12", "name": "CPU baseline", "enabled": false, "type": "BASELINE",
				"nrql":              m{"query": "SELECT average(cpuPercent) FROM SystemSample"},
				"terms":             []m{{"priority": "CRITICAL", "operator": "ABOVE", "threshold": 3, "thresholdDuration": 600, "thresholdOccurrences": "AT_LEAST_ONCE"}},
				"signal":            nil,
				"expiration":        nil,
				"baselineDirection": "UPPER_ONLY",
			}}},
			func(v m) m { return data(m{"actor": m{"account": m{"alerts": m{"nrqlConditionsSearch": v}}}}) })
	case strings.Contains(q, "workflows("):
		return "workflows", data(m{"actor": m{"account": m{"aiWorkflows": m{"workflows": m{"nextCursor": nil, "entities": []m{{
			"id": "w1", "name": "Page on errors", "enabled": true,
			"destinationConfigurations": []m{{"channelId": "ch-email", "name": "x", "type": "EMAIL"}, {"channelId": "ch-hook"}},
			"issuesFilter":              m{"predicates": []m{{"attribute": "labels.policyIds", "operator": "EXACTLY_MATCHES", "values": []string{"11", "12"}}, {"attribute": "priority", "values": []string{"CRITICAL"}}}},
		}}}}}}})
	case strings.Contains(q, "destinations("):
		return "destinations", data(m{"actor": m{"account": m{"aiNotifications": m{"destinations": m{"nextCursor": nil, "entities": []m{
			{"id": "d-email", "name": "Ops mailbox", "type": "EMAIL", "active": true, "properties": []m{{"key": "email", "value": "ops@example.com"}}},
			{"id": "d-hook", "name": "Hook dest", "type": "WEBHOOK", "active": true, "properties": []m{{"key": "url", "value": "https://hooks.example.com/x"}}},
			{"id": "d-orphan", "name": "Unused slack", "type": "SLACK", "active": false, "properties": []m{}},
		}}}}}})
	case strings.Contains(q, "channels("):
		return "channels", data(m{"actor": m{"account": m{"aiNotifications": m{"channels": m{"nextCursor": nil, "entities": []m{
			{"id": "ch-email", "name": "Ops email", "type": "EMAIL", "destinationId": "d-email", "properties": []m{}},
			{"id": "ch-hook", "name": "Ops webhook", "type": "WEBHOOK", "destinationId": "d-hook", "properties": []m{}},
		}}}}}})
	}
	f.t.Errorf("fake: unrouted query: %.80s", q)
	return "unrouted", m{"errors": []m{{"message": "unrouted"}}}
}

// page serves two pages selected by the cursor, wrapping each in wrap.
func page(cursor, wantCursor string, p1, p2 m, wrap func(m) m) m {
	if cursor == wantCursor {
		return wrap(p2)
	}
	return wrap(p1)
}

func ent(guid, name, etype, domain string, tags ...m) m {
	if tags == nil {
		tags = []m{}
	}
	return m{"guid": guid, "name": name, "entityType": etype, "domain": domain, "tags": tags}
}

func (f *fakeNerdGraph) entitySearch(query, cursor string) (string, m) {
	wrap := func(next any, ents ...m) m {
		return data(m{"actor": m{"entitySearch": m{"results": m{"nextCursor": next, "entities": ents}}}})
	}
	switch {
	case strings.Contains(query, "'APM'"):
		tag := m{"key": "env", "values": []string{"prod"}}
		if cursor == "apm-2" {
			return "es-apm", wrap(nil, ent("APM3", "payments", "APM_APPLICATION_ENTITY", "APM"))
		}
		return "es-apm", wrap("apm-2", ent("APM1", "shop", "APM_APPLICATION_ENTITY", "APM", tag), ent("APM2", "inventory", "APM_APPLICATION_ENTITY", "APM"))
	case strings.Contains(query, "'INFRA'"):
		return "es-host", wrap(nil, ent("HOST1", "web-01", "HOST_ENTITY", "INFRA"))
	case strings.Contains(query, "'BROWSER'"):
		return "es-browser", wrap(nil, ent("BR1", "shop-web", "BROWSER_APPLICATION_ENTITY", "BROWSER"))
	case strings.Contains(query, "'VIZ'"):
		return "es-dash", wrap(nil, ent("DASH1", "Shop overview", "DASHBOARD_ENTITY", "VIZ"), ent("DASH2", "Private", "DASHBOARD_ENTITY", "VIZ"))
	case strings.Contains(query, "'NR1'"):
		return "es-workload", wrap(nil)
	}
	f.t.Errorf("fake: unrouted entity search: %s", query)
	return "es-unrouted", m{"errors": []m{{"message": "unrouted"}}}
}

func (f *fakeNerdGraph) dashboard(guid string) m {
	if guid == "DASH2" {
		return m{"data": m{"actor": m{"entity": nil}}, "errors": []m{{"message": "not authorized for DASH2"}}}
	}
	return data(m{"actor": m{"entity": m{
		"guid": "DASH1", "name": "Shop overview", "description": "main board",
		"pages": []m{{
			"guid": "PAGE1", "name": "Overview", "description": nil,
			"widgets": []m{
				{
					"id": "w-line", "title": "Throughput", "visualization": m{"id": "viz.line"},
					"layout": m{"column": 1, "row": 1, "width": 6, "height": 3},
					"rawConfiguration": m{
						"nrqlQueries": []m{{"accountId": 1234, "query": "SELECT rate(count(*), 1 minute) FROM Transaction TIMESERIES"}},
						"legend":      m{"enabled": true},
					},
				},
				{
					"id": "w-md", "title": "", "visualization": m{"id": "viz.markdown"},
					"layout":           m{"column": 7, "row": 1, "width": 6, "height": 3},
					"rawConfiguration": m{"text": "# Notes\nHello"},
				},
				{
					"id": "w-multi", "title": "Multi-account", "visualization": m{"id": "viz.billboard"},
					"layout":           m{"column": 1, "row": 4, "width": 4, "height": 3},
					"rawConfiguration": m{"nrqlQueries": []m{{"accountIds": []int64{1234, 99}, "query": "SELECT count(*) FROM Log"}}},
				},
			},
		}},
		"variables": []m{
			{"name": "app", "title": "Application", "type": "NRQL", "isMultiSelection": true, "replacementStrategy": "STRING",
				"defaultValues": []m{{"value": m{"string": "shop"}}},
				"items":         nil,
				"nrqlQuery":     m{"accountIds": []int64{1234}, "query": "SELECT uniques(appName) FROM Transaction"}},
			{"name": "env", "title": "Env", "type": "ENUM", "isMultiSelection": false,
				"items": []m{{"title": "Prod", "value": "prod"}, {"title": "Dev", "value": "dev"}}, "nrqlQuery": nil},
		},
	}}})
}

func TestDiscoverEndToEnd(t *testing.T) {
	fake := &fakeNerdGraph{t: t}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	var warnings []string
	c := &Client{
		BaseURL: srv.URL, Key: secrets.New(testKey), Region: "EU", MaxRetries: 1,
		Sleep: (&sleepRec{}).Sleep,
		Now:   func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) },
		Logf:  func(f string, a ...any) { warnings = append(warnings, fmt.Sprintf(f, a...)) },
	}
	dir := filepath.Join(t.TempDir(), "snap")
	w, err := snapshot.NewWriter(dir, "newrelic", "EU", 1234, c.Now())
	if err != nil {
		t.Fatal(err)
	}

	inv, err := Discover(context.Background(), c, 1234, w)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteInventory(inv); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}

	// Request hygiene.
	if fake.badKey != 0 || fake.nonQuery != 0 {
		t.Fatalf("badKey=%d nonQuery=%d", fake.badKey, fake.nonQuery)
	}
	// Cursor paging: 2 pages for APM, conditions and policies, cursor carried in variables.
	for route, want := range map[string]string{
		"es-apm": ",apm-2", "policies": ",pol-2", "conditions": ",cond-2",
	} {
		if got := strings.Join(fake.cursors[route], ","); got != want {
			t.Errorf("%s cursors = %q, want %q", route, got, want)
		}
	}

	if inv.Source != "newrelic" || inv.Region != "EU" || inv.AccountID != 1234 || !inv.CapturedAt.Equal(c.Now()) {
		t.Fatalf("header: %+v", inv)
	}

	// Entities: 3 APM (paged) + host + browser + 2 dashboards.
	byType := map[string]int{}
	var shop *int
	for i, e := range inv.Entities {
		byType[e.Type]++
		if e.GUID == "APM1" {
			shop = &i
		}
	}
	if byType["APM_APPLICATION_ENTITY"] != 3 || byType["HOST_ENTITY"] != 1 || byType["BROWSER_APPLICATION_ENTITY"] != 1 || byType["DASHBOARD_ENTITY"] != 2 || len(inv.Entities) != 7 {
		t.Fatalf("entities by type: %v", byType)
	}
	if e := inv.Entities[*shop]; e.Domain != "APM" || e.Tags["env"][0] != "prod" {
		t.Fatalf("shop entity: %+v", e)
	}

	// Dashboards: DASH1 mapped, DASH2 skipped with a warning.
	if len(inv.Dashboards) != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], "DASH2") {
		t.Fatalf("dashboards=%d warnings=%v", len(inv.Dashboards), warnings)
	}
	d := inv.Dashboards[0]
	if d.GUID != "DASH1" || d.Description != "main board" || len(d.Pages) != 1 || len(d.Pages[0].Widgets) != 3 {
		t.Fatalf("dashboard: %+v", d)
	}
	ws := d.Pages[0].Widgets
	if ws[0].Visualization != "viz.line" || ws[0].Layout.Width != 6 || len(ws[0].Queries) != 1 ||
		ws[0].Queries[0].NRQL == "" || fmt.Sprint(ws[0].Queries[0].AccountIDs) != "[1234]" {
		t.Fatalf("line widget: %+v", ws[0])
	}
	if !strings.Contains(string(ws[0].RawConfig), "legend") {
		t.Fatalf("rawConfiguration not kept verbatim: %s", ws[0].RawConfig)
	}
	if ws[1].Markdown != "# Notes\nHello" || len(ws[1].Queries) != 0 {
		t.Fatalf("markdown widget: %+v", ws[1])
	}
	if fmt.Sprint(ws[2].Queries[0].AccountIDs) != "[1234 99]" {
		t.Fatalf("multi-account widget: %+v", ws[2])
	}
	if len(d.Variables) != 2 {
		t.Fatalf("variables: %+v", d.Variables)
	}
	if v := d.Variables[0]; v.Name != "app" || v.Type != "NRQL" || !v.MultiSelect || v.NRQL == "" || fmt.Sprint(v.Default) != "[shop]" || v.ReplacementStrategy != "STRING" {
		t.Fatalf("nrql variable: %+v", v)
	}
	if v := d.Variables[1]; fmt.Sprint(v.Options) != "[prod dev]" {
		t.Fatalf("enum variable: %+v", v)
	}

	// Policies (ids may be numbers) and conditions.
	if len(inv.Policies) != 2 {
		t.Fatalf("policies: %+v", inv.Policies)
	}
	pol := map[string]string{}
	for _, p := range inv.Policies {
		pol[p.ID] = p.Name
	}
	if pol["11"] != "Web errors" || pol["12"] != "Hosts" {
		t.Fatalf("policy ids: %v", pol)
	}
	if len(inv.Rules) != 2 {
		t.Fatalf("rules: %+v", inv.Rules)
	}
	rules := map[string]int{}
	for i, r := range inv.Rules {
		rules[r.ID] = i
	}
	r := inv.Rules[rules["501"]]
	if r.PolicyID != "11" || !r.Enabled || r.Type != "STATIC" || !strings.Contains(r.NRQL, "FROM Transaction") ||
		len(r.Terms) != 2 || r.Terms[0].Priority != "CRITICAL" || r.Terms[0].Value != 5.5 || r.Terms[0].ThresholdDuration != 300 || r.Terms[0].ThresholdOccurrences != "ALL" ||
		r.AggregationWindow != 60 || r.AggregationMethod != "EVENT_FLOW" || r.AggregationDelay != 120 || r.AggregationTimer != 0 || r.SlideBy != 30 ||
		r.ExpirationDuration != 600 || r.OpenViolationOnExpiration || !r.CloseViolationsOnExpiration {
		t.Fatalf("static rule: %+v", r)
	}
	b := inv.Rules[rules["502"]]
	if b.Enabled || b.Type != "BASELINE" || b.BaselineDirection != "UPPER_ONLY" || b.AggregationWindow != 0 || b.Terms[0].ThresholdOccurrences != "AT_LEAST_ONCE" {
		t.Fatalf("baseline rule: %+v", b)
	}

	// Workflows and resolved destinations.
	if len(inv.Workflows) != 1 {
		t.Fatalf("workflows: %+v", inv.Workflows)
	}
	wf := inv.Workflows[0]
	if !wf.Enabled || fmt.Sprint(wf.PolicyIDs) != "[11 12]" || fmt.Sprint(wf.TargetIDs) != "[ch-email ch-hook]" {
		t.Fatalf("workflow: %+v", wf)
	}
	tg := map[string][2]string{}
	for _, x := range inv.Destinations {
		tg[x.ID] = [2]string{x.Kind, x.Address}
	}
	if len(inv.Destinations) != 3 || tg["ch-email"] != [2]string{"EMAIL", "ops@example.com"} ||
		tg["ch-hook"] != [2]string{"WEBHOOK", "https://hooks.example.com/x"} || tg["d-orphan"][0] != "SLACK" {
		t.Fatalf("destinations: %+v", inv.Destinations)
	}

	// Snapshot on disk: every raw page saved, hashes verify, inventory round-trips.
	snap, err := snapshot.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Verify(); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, rf := range snap.Manifest.Raw {
		names[rf.Name] = true
	}
	for _, want := range []string{
		"entitySearch-apm-001.json", "entitySearch-apm-002.json", "entitySearch-host-001.json",
		"entitySearch-browser-001.json", "entitySearch-dashboard-001.json", "entitySearch-workload-001.json",
		"dashboard-DASH1-001.json", "dashboard-DASH2-001.json", // errored page still saved
		"policies-001.json", "policies-002.json", "conditions-001.json", "conditions-002.json",
		"workflows-001.json", "destinations-001.json", "channels-001.json",
	} {
		if !names[want] {
			t.Errorf("raw page %s missing from manifest (have %v)", want, names)
		}
	}
	if snap.Manifest.Region != "EU" || snap.Manifest.AccountID != 1234 {
		t.Fatalf("manifest: %+v", snap.Manifest)
	}
	if len(snap.Inventory.Rules) != 2 || len(snap.Inventory.Dashboards) != 1 {
		t.Fatalf("inventory.json: %+v", snap.Inventory)
	}
}

func TestDiscoverFailsOnGraphQLErrorInAlerts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Query, "entitySearch(") {
			_ = json.NewEncoder(w).Encode(data(m{"actor": m{"entitySearch": m{"results": m{"nextCursor": nil, "entities": []m{}}}}}))
			return
		}
		fmt.Fprint(w, `{"errors":[{"message":"forbidden"}]}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Key: secrets.New(testKey), Sleep: (&sleepRec{}).Sleep}
	if _, err := Discover(context.Background(), c, 1, nil); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("err=%v", err)
	}
}
