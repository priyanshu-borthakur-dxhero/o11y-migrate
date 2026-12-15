package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/model"
)

func ents(service, host, browser, workload int) []model.Entity {
	var out []model.Entity
	add := func(n int, typ, domain string) {
		for i := 0; i < n; i++ {
			out = append(out, model.Entity{GUID: fmt.Sprintf("%s-%d", typ, i), Name: fmt.Sprintf("%s%d", domain, i), Type: typ, Domain: domain})
		}
	}
	add(service, "APM_APPLICATION_ENTITY", "APM")
	add(host, "HOST_ENTITY", "INFRA")
	add(browser, "BROWSER_APPLICATION_ENTITY", "BROWSER")
	add(workload, "WORKLOAD_ENTITY", "NR1")
	return out
}

func dashboards(n, widgetsEach int) []model.Dashboard {
	var out []model.Dashboard
	for i := 0; i < n; i++ {
		p := model.Page{Name: "p"}
		for j := 0; j < widgetsEach; j++ {
			p.Widgets = append(p.Widgets, model.Widget{ID: fmt.Sprint(j), Visualization: "viz.line"})
		}
		out = append(out, model.Dashboard{GUID: fmt.Sprint("D", i), Name: fmt.Sprint("dash", i), Pages: []model.Page{p}})
	}
	return out
}

func rules(n int) []model.AlertRule {
	var out []model.AlertRule
	for i := 0; i < n; i++ {
		out = append(out, model.AlertRule{ID: fmt.Sprint(i), PolicyID: "1", Name: fmt.Sprint("r", i)})
	}
	return out
}

func policies(n int) []model.AlertPolicy {
	var out []model.AlertPolicy
	for i := 0; i < n; i++ {
		out = append(out, model.AlertPolicy{ID: fmt.Sprint(i + 1), Name: fmt.Sprint("pol", i)})
	}
	return out
}

func dests(n int) []model.NotifyTarget {
	var out []model.NotifyTarget
	for i := 0; i < n; i++ {
		out = append(out, model.NotifyTarget{ID: fmt.Sprint(i), Name: fmt.Sprint("d", i), Kind: "EMAIL"})
	}
	return out
}

func TestSummary(t *testing.T) {
	tests := []struct {
		name string
		inv  *model.Inventory
		want string
	}{
		{"nil", nil, "nothing discovered"},
		{"empty", &model.Inventory{}, "nothing discovered"},
		{
			"plan example",
			&model.Inventory{
				Entities:     ents(5, 1, 1, 0),
				Dashboards:   dashboards(6, 0),
				Rules:        rules(12),
				Policies:     policies(4),
				Destinations: dests(3),
			},
			"5 services · 1 host · 1 browser app · 6 dashboards / 0 widgets · 12 conditions in 4 policies · 3 destinations",
		},
		{
			"widget total",
			&model.Inventory{Entities: ents(5, 1, 1, 0), Dashboards: append(dashboards(5, 7), dashboards(1, 8)[0]), Rules: rules(12), Policies: policies(4), Destinations: dests(3)},
			"5 services · 1 host · 1 browser app · 6 dashboards / 43 widgets · 12 conditions in 4 policies · 3 destinations",
		},
		{
			"singulars",
			&model.Inventory{Entities: ents(1, 1, 1, 1), Dashboards: dashboards(1, 1), Rules: rules(1), Policies: policies(1), Destinations: dests(1)},
			"1 service · 1 host · 1 browser app · 1 workload · 1 dashboard / 1 widget · 1 condition in 1 policy · 1 destination",
		},
		{
			"plurals",
			&model.Inventory{Entities: ents(2, 3, 2, 2), Dashboards: dashboards(2, 1), Policies: policies(2), Destinations: dests(2)},
			"2 services · 3 hosts · 2 browser apps · 2 workloads · 2 dashboards / 2 widgets · 0 conditions in 2 policies · 2 destinations",
		},
		{
			"dashboard entities are not double counted",
			&model.Inventory{Entities: []model.Entity{{GUID: "d", Name: "x", Type: "DASHBOARD_ENTITY", Domain: "VIZ"}}},
			"nothing discovered",
		},
		{
			"domain fallback and other entities",
			&model.Inventory{Entities: []model.Entity{{GUID: "a", Domain: "APM"}, {GUID: "b", Type: "MOBILE_APPLICATION_ENTITY", Domain: "MOBILE"}}},
			"1 service · 1 other entity",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Summary(tt.inv); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestMaskAddress(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"email", "ops@example.com", "ops@example.com"},
		{"plain url", "https://hooks.example.com/x", "https://hooks.example.com/x"},
		{"host only", "https://hooks.example.com", "https://hooks.example.com"},
		{"query", "https://hooks.example.com/x?token=abc&sig=def", "https://hooks.example.com/x?***"},
		{"empty-ish query", "https://hooks.example.com/x?", "https://hooks.example.com/x?***"},
		{"fragment", "https://hooks.example.com/x#secret", "https://hooks.example.com/x?***"},
		{"slack path", "https://hooks.slack.com/services/T000/B000/XXXXXXXX", "https://hooks.slack.com/services/***"},
		{"userinfo", "https://user:pa55@hooks.example.com/x", "https://hooks.example.com/x"},
		{"port kept", "http://localhost:8080/hook/abc", "http://localhost:8080/hook/***"},
		{"token first segment", "https://api.example.com/a1b2c3d4e5f6a7b8c9d0e1f2/send", "https://api.example.com/***/***"},
		{"unparseable", "https://[bad", "***"},
		{"scheme-less", "hooks.example.com/path/secret?k=v", "hooks.example.com/path/***?***"},
		{"pagerduty key", "R0123456789abcdef0123456789abcdef", "***"},
		{"nr key", "NRAK-ABCDEFGHIJ", "***"},
		{"short name", "oncall", "oncall"},
		{"long words", "ops-oncall-primary-escalation", "ops-oncall-primary-escalation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MaskAddress(tt.in); got != tt.want {
				t.Errorf("MaskAddress(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func render(t *testing.T, inv *model.Inventory) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Render(inv, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func fullInventory() *model.Inventory {
	return &model.Inventory{
		Source: "newrelic", Region: "EU", AccountID: 1234,
		CapturedAt: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
		Entities: []model.Entity{
			{GUID: "A1", Name: "storefront", Type: "APM_APPLICATION_ENTITY", Domain: "APM", Tags: map[string][]string{"env": {"prod", "eu"}}},
			{GUID: "H1", Name: "web-01", Type: "HOST_ENTITY", Domain: "INFRA"},
			{GUID: "B1", Name: "shop-web", Type: "BROWSER_APPLICATION_ENTITY", Domain: "BROWSER"},
		},
		Dashboards: []model.Dashboard{{
			GUID: "D1", Name: "Shop overview", Description: "main board",
			Pages: []model.Page{{Name: "p1", Widgets: []model.Widget{
				{Visualization: "viz.line"}, {Visualization: "viz.line"}, {Visualization: "viz.billboard"},
			}}, {Name: "p2", Widgets: []model.Widget{{Visualization: "viz.markdown"}}}},
			Variables: []model.Variable{{Name: "app"}},
		}},
		Policies: []model.AlertPolicy{{ID: "11", Name: "Web errors", IncidentPreference: "PER_POLICY"}},
		Rules: []model.AlertRule{
			{
				ID: "501", PolicyID: "11", Name: "High error rate", Enabled: true, Type: "STATIC",
				NRQL: "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = 'shop'",
				Terms: []model.Threshold{
					{Priority: "CRITICAL", Operator: "ABOVE", Value: 5.5, ThresholdDuration: 300, ThresholdOccurrences: "ALL"},
					{Priority: "WARNING", Operator: "ABOVE", Value: 2, ThresholdDuration: 90, ThresholdOccurrences: "AT_LEAST_ONCE"},
				},
				AggregationWindow: 60, AggregationMethod: "EVENT_FLOW", AggregationDelay: 120, SlideBy: 30,
				ExpirationDuration: 3600, CloseViolationsOnExpiration: true,
			},
			{ID: "502", PolicyID: "99", Name: "Orphan rule", Type: "BASELINE", NRQL: "SELECT 1 FROM X", BaselineDirection: "UPPER_ONLY"},
		},
		Workflows: []model.Workflow{{ID: "w1", Name: "Page on errors", Enabled: true, PolicyIDs: []string{"11"}, TargetIDs: []string{"ch1", "ch2"}}},
		Destinations: []model.NotifyTarget{
			{ID: "ch1", Name: "Ops mailbox", Kind: "EMAIL", Address: "ops@example.com"},
			{ID: "ch2", Name: "Hook", Kind: "WEBHOOK", Address: "https://hooks.example.com/services/T0/B0/SUPERSECRETTOKEN123?token=hunter2&sig=abcdef"},
		},
	}
}

func TestRenderFull(t *testing.T) {
	out := render(t, fullInventory())
	for _, want := range []string{
		"<!DOCTYPE html>",
		"prefers-color-scheme: dark",
		"region EU", "account 1234", "2026-12-10T08:00:00Z",
		"1 service · 1 host · 1 browser app · 1 dashboard / 4 widgets · 2 conditions in 1 policy · 2 destinations",
		`id="entities"`, `id="dashboards"`, `id="alerts"`, `id="notifications"`, `id="translation"`,
		"storefront", "env=prod|eu",
		"Shop overview", "main board",
		"viz.line ×2, viz.billboard ×1, viz.markdown ×1",
		"Web errors", "Incident preference: PER_POLICY", "Workflows: Page on errors",
		"High error rate", "STATIC", "SELECT percentage(count(*), WHERE error IS true) FROM Transaction WHERE appName = &#39;shop&#39;",
		"critical: above 5.5 for 5m, all of the time",
		"warning: above 2 for 1m30s, at least once",
		"window 1m · EVENT_FLOW · delay 2m · slide by 30s · loss of signal after 1h (close violations)",
		"Unknown policy 99", "Orphan rule", "direction UPPER_ONLY",
		"Page on errors", "Hook, Ops mailbox", // workflow row: targets sorted by name
		"ops@example.com",
		"https://hooks.example.com/services/***?***",
		"Translation status", "migrate plan",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report is missing %q", want)
		}
	}
}

func TestRenderSelfContained(t *testing.T) {
	out := render(t, fullInventory())
	lower := strings.ToLower(out)
	for _, bad := range []string{"<script", "<link", "<img", "<iframe", "@import", "src=", "javascript:"} {
		if strings.Contains(lower, bad) {
			t.Errorf("report contains %q", bad)
		}
	}
	// The only URLs allowed are in the (escaped) data, never as attributes that load.
	if regexp.MustCompile(`(?i)url\(`).MatchString(out) {
		t.Error("report contains url()")
	}
	if !strings.Contains(out, "Content-Security-Policy") {
		t.Error("report has no CSP")
	}
}

func TestRenderMasksSecrets(t *testing.T) {
	inv := fullInventory()
	inv.Destinations = append(inv.Destinations,
		model.NotifyTarget{ID: "ch3", Name: "PD", Kind: "PAGERDUTY", Address: "R0123456789abcdef0123456789abcdef"},
		model.NotifyTarget{ID: "ch4", Name: "Creds", Kind: "WEBHOOK", Address: "https://bob:sekret@example.com/a?x=1#frag"},
	)
	out := render(t, inv)
	for _, secret := range []string{"SUPERSECRETTOKEN123", "hunter2", "sig=abcdef", "T0/B0", "R0123456789abcdef0123456789abcdef", "sekret", "bob", "frag", "x=1"} {
		if strings.Contains(out, secret) {
			t.Errorf("report leaks %q", secret)
		}
	}
}

func TestRenderEscapes(t *testing.T) {
	evil := `<script>alert("x")</script>`
	inv := &model.Inventory{
		Source:   evil,
		Entities: []model.Entity{{GUID: evil, Name: evil, Type: "APM_APPLICATION_ENTITY", Tags: map[string][]string{evil: {evil}}}},
		Dashboards: []model.Dashboard{{
			Name: evil, Description: evil,
			Pages: []model.Page{{Widgets: []model.Widget{{Visualization: evil}}}},
		}},
		Policies: []model.AlertPolicy{{ID: "1", Name: evil, IncidentPreference: evil}},
		Rules: []model.AlertRule{{
			PolicyID: "1", Name: evil, NRQL: evil, Type: evil,
			Terms: []model.Threshold{{Priority: evil, Operator: evil, ThresholdOccurrences: evil}},
		}},
		Workflows:    []model.Workflow{{Name: evil, PolicyIDs: []string{evil}, TargetIDs: []string{evil}}},
		Destinations: []model.NotifyTarget{{ID: "d", Name: evil, Kind: evil, Address: evil}},
	}
	out := render(t, inv)
	if strings.Contains(out, "<script>") || strings.Contains(out, "alert(\"x\")") {
		t.Fatal("unescaped markup in output")
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatal("escaped form not found")
	}
}

func TestRenderEmpty(t *testing.T) {
	for name, inv := range map[string]*model.Inventory{
		"zero":  {},
		"empty": {Source: "newrelic", Entities: []model.Entity{}, Dashboards: []model.Dashboard{}, Policies: []model.AlertPolicy{}, Rules: []model.AlertRule{}, Workflows: []model.Workflow{}, Destinations: []model.NotifyTarget{}},
	} {
		t.Run(name, func(t *testing.T) {
			out := render(t, inv)
			for _, want := range []string{
				"nothing discovered",
				"No entities discovered.", "No dashboards discovered.", "No alert policies discovered.",
				"No workflows discovered.", "No destinations discovered.",
				"Translation status",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q", want)
				}
			}
			if strings.Contains(out, "<table>") {
				t.Error("empty inventory should render no tables")
			}
		})
	}
}

func TestRenderNilInventory(t *testing.T) {
	if err := Render(nil, &bytes.Buffer{}); err == nil {
		t.Fatal("want error for nil inventory")
	}
}

func TestRenderDeterministic(t *testing.T) {
	if render(t, fullInventory()) != render(t, fullInventory()) {
		t.Fatal("output differs between runs")
	}
}

// An inventory round-tripped through JSON (as stored in a snapshot) renders
// the same as the original.
func TestRenderAfterJSONRoundTrip(t *testing.T) {
	inv := fullInventory()
	b, err := json.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	var back model.Inventory
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if render(t, inv) != render(t, &back) {
		t.Fatal("round-tripped inventory renders differently")
	}
}

func TestFormatSeconds(t *testing.T) {
	for in, want := range map[int]string{0: "0s", 45: "45s", 60: "1m", 90: "1m30s", 300: "5m", 3600: "1h", 3661: "1h1m1s"} {
		if got := formatSeconds(in); got != want {
			t.Errorf("formatSeconds(%d)=%q want %q", in, got, want)
		}
	}
}
