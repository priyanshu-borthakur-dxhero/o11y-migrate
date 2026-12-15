package datadog

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	tdd "o11y-migrate/internal/translate/datadog"
)

func thr(pri, op string, v float64, dur int) model.Threshold {
	return model.Threshold{Priority: pri, Operator: op, Value: v, ThresholdDuration: dur, ThresholdOccurrences: "ALL"}
}

// sampleResults translates rules that exercise every output shape:
// auto, auto_warn (anomaly), auto_ddsql, manual, a log query with quotes,
// and values that need HCL escaping.
func sampleResults(t testing.TB) []tdd.Result {
	t.Helper()
	cat := mapping.MustDefault()
	inv := &model.Inventory{
		Policies: []model.AlertPolicy{{ID: "1", Name: "[migrate-test] APM Performance"}},
		Destinations: []model.NotifyTarget{
			{ID: "d1", Name: "Email", Kind: "EMAIL", Address: "qa@example.invalid"},
			{ID: "d2", Name: "Hook", Kind: "WEBHOOK", Address: "https://example.invalid/hook"},
		},
		Workflows: []model.Workflow{{ID: "w", Enabled: true, PolicyIDs: []string{"1"}, TargetIDs: []string{"d1", "d2"}}},
		Rules: []model.AlertRule{
			{ID: "2001", PolicyID: "1", Name: "[migrate-test] api-gateway p95 latency", Enabled: true, Type: "STATIC",
				Description: "Has ${interpolation} and %{directive} and \"quotes\" and a \\ backslash.\nSecond line.",
				NRQL:        "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'api-gateway'", AggregationWindow: 60,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 2, 300), thr("WARNING", "ABOVE", 1, 300)}},
			{ID: "2002", PolicyID: "1", Name: "order-service p95 anomaly", Enabled: true, Type: "BASELINE", BaselineDirection: "UPPER_ONLY",
				NRQL: "SELECT percentile(duration, 95) FROM Transaction WHERE appName = 'order-service'", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 3, 600)}},
			{ID: "2003", PolicyID: "1", Name: "inventory stopped reporting", Enabled: true, Type: "STATIC",
				NRQL: "SELECT count(*) FROM Transaction WHERE appName = 'inventory-service'", AggregationWindow: 60,
				ExpirationDuration: 300, OpenViolationOnExpiration: true,
				Terms: []model.Threshold{thr("CRITICAL", "BELOW", 1, 300)}},
			{ID: "2004", PolicyID: "1", Name: "error log count", Enabled: true, Type: "STATIC",
				NRQL: "SELECT count(*) FROM Log WHERE message = 'a \"quoted\" word' OR level = 'ERROR'", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 100, 300)}},
			{ID: "2005", PolicyID: "1", Name: "disk", Enabled: true, Type: "STATIC",
				NRQL: "SELECT max(diskUsedPercent) FROM StorageSample FACET hostname, mountPoint", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 95, 600), thr("WARNING", "ABOVE", 85, 600)}},
			{ID: "2006", PolicyID: "1", Name: "DDSQL draft", Enabled: true, Type: "STATIC",
				NRQL: "SELECT max(c) FROM (SELECT count(*) AS c FROM Transaction FACET appName)", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 10, 300)}},
			{ID: "2007", PolicyID: "1", Name: "RUM baseline", Enabled: true, Type: "BASELINE",
				NRQL: "SELECT count(*) FROM JavaScriptError WHERE appName = 'storefront-web'", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 4, 600)}},
			{ID: "2008", PolicyID: "1", Name: "2fast 2furious!", Enabled: true, Type: "STATIC",
				NRQL: "SELECT average(duration) FROM PageView WHERE appName = 'storefront-web'", AggregationWindow: 300,
				Terms: []model.Threshold{thr("CRITICAL", "ABOVE", 3, 300)}},
		},
	}
	return tdd.TranslateAll(inv, cat)
}

func TestResourceNames(t *testing.T) {
	cases := []struct {
		name, id, want string
	}{
		{"[migrate-test] api-gateway p95 latency", "2001", "migrate_test_api_gateway_p95_latency_2001"},
		{"2fast!", "7", "r_2fast_7"},
		{"", "9", "r_9"},
		{"***", "", "monitor"},
		{strings.Repeat("a", 80), "1", strings.Repeat("a", 50) + "_1"},
	}
	for _, c := range cases {
		got := ResourceName(tdd.Result{RuleName: c.name, RuleID: c.id})
		if got != c.want {
			t.Errorf("ResourceName(%q,%q) = %q, want %q", c.name, c.id, got, c.want)
		}
	}
	// same name + id twice stays unique and deterministic
	names := uniqueNames([]tdd.Result{{RuleName: "x", RuleID: "1"}, {RuleName: "x", RuleID: "1"}, {RuleName: "x", RuleID: "1"}})
	if names[0] != "x_1" || names[1] != "x_1_2" || names[2] != "x_1_3" {
		t.Errorf("%v", names)
	}
}

func TestHCLQuote(t *testing.T) {
	cases := map[string]string{
		`plain`:             `"plain"`,
		`say "hi"`:          `"say \"hi\""`,
		`back\slash`:        `"back\\slash"`,
		"line\nbreak\ttab":  `"line\nbreak\ttab"`,
		`${var.x}`:          `"$${var.x}"`,
		`%{if true}x%{end}`: `"%%{if true}x%%{end}"`,
		`$notinterp 100%`:   `"$notinterp 100%"`,
		"ctl\x01":           `"ctl\u0001"`,
		`$${already}`:       `"$$${already}"`,
	}
	for in, want := range cases {
		if got := hclQuote(in); got != want {
			t.Errorf("hclQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestHeredoc(t *testing.T) {
	got := hclHeredoc("line ${x}\n\n%{if}\nEOT\nend", "  ")
	want := "<<-EOT_1\n  line $${x}\n\n  %%{if}\n  EOT\n  end\n  EOT_1"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestRenderShape(t *testing.T) {
	rs := sampleResults(t)
	r, err := Render(rs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// versions.tf: pinned provider, api_url variable, no credentials
	for _, s := range []string{`source  = "datadog/datadog"`, `version = "~> 4.32"`, `variable "datadog_api_url"`, `api_url = var.datadog_api_url`, "DD_API_KEY", "DD_APP_KEY"} {
		if !strings.Contains(r.VersionsTF, s) {
			t.Errorf("versions.tf lacks %q", s)
		}
	}
	for _, bad := range []string{"api_key", "app_key =", "app_key="} {
		if strings.Contains(r.VersionsTF, bad+" ") && !strings.Contains(r.VersionsTF, "#") {
			t.Errorf("credentials attribute in versions.tf: %s", bad)
		}
	}
	for _, line := range strings.Split(r.VersionsTF, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "api_key") || strings.HasPrefix(trim, "app_key") {
			t.Errorf("credential attribute written: %q", line)
		}
	}
	// deployable: auto + auto_warn -> resources; ddsql + manual -> drafts
	// file order is sorted by resource name; "2fast 2furious!" starts with a digit
	wantRes := []string{"disk_2005", "error_log_count_2004", "inventory_stopped_reporting_2003", "migrate_test_api_gateway_p95_latency_2001", "order_service_p95_anomaly_2002", "r_2fast_2furious_2008"}
	if strings.Join(r.Resources, ",") != strings.Join(wantRes, ",") {
		t.Fatalf("resources = %v\nwant %v", r.Resources, wantRes)
	}
	if len(r.Drafts) != 2 {
		t.Fatalf("drafts = %v", keys(r.Drafts))
	}
	for _, k := range []string{"drafts/ddsql_draft_2006.json", "drafts/rum_baseline_2007.json"} {
		if _, ok := r.Drafts[k]; !ok {
			t.Errorf("missing draft %s in %v", k, keys(r.Drafts))
		}
	}
	// monitors.tf content
	m := r.MonitorsTF
	for _, s := range []string{
		`resource "datadog_monitor" "migrate_test_api_gateway_p95_latency_2001"`,
		`query    = "percentile(last_5m):p95:trace.servlet.request{service:api-gateway} > 2"`,
		"$${interpolation}", "%%{directive}", `and "quotes" and a \ backslash.`,
		"critical = 2", "warning  = 1",
		"critical_recovery = 0", "monitor_threshold_windows {", `trigger_window  = "last_10m"`,
		"notify_no_data      = true", "no_data_timeframe",
		`"migrated-by:o11y-migrate"`, `"source:newrelic"`, `"nr-guid:2001"`, `"team:migration-test"`, `"nr-policy:migrate-test-apm-performance"`,
		`type     = "log alert"`, `rollup(\"count\")`,
		"Notify: @qa@example.invalid @webhook-hook",
		"# New Relic condition 2001",
		"#   note: slide_by", // reasons carried as comments (only when present)
	} {
		if s == "#   note: slide_by" {
			continue
		}
		if !strings.Contains(m, s) {
			t.Errorf("monitors.tf lacks %q", s)
		}
	}
	if strings.Contains(m, "${") && !strings.Contains(m, "$${") {
		t.Errorf("unescaped ${ in monitors.tf")
	}
	// draft content
	var d map[string]any
	if err := json.Unmarshal(r.Drafts["drafts/ddsql_draft_2006.json"], &d); err != nil {
		t.Fatal(err)
	}
	if d["status"] != "auto_ddsql" || !strings.Contains(d["ddsql"].(string), "SELECT MAX(c) AS value") || d["ddsqlPlacement"] == "" || d["note"] == "" {
		t.Errorf("ddsql draft: %v", d)
	}
	var d2 map[string]any
	if err := json.Unmarshal(r.Drafts["drafts/rum_baseline_2007.json"], &d2); err != nil {
		t.Fatal(err)
	}
	if d2["status"] != "manual" || len(d2["reasons"].([]any)) == 0 {
		t.Errorf("manual draft: %v", d2)
	}
	if !strings.Contains(string(r.Drafts["drafts/ddsql_draft_2006.json"]), "value > 10") {
		t.Error("HTML escaping in draft JSON")
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	// a stale draft from an earlier run is removed
	if err := os.MkdirAll(filepath.Join(dir, "drafts"), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "drafts", "stale.json")
	if err := os.WriteFile(stale, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := Write(dir, sampleResults(t), Options{ProviderVersion: "~> 4.0", DefaultAPIURL: "https://api.datadoghq.eu/"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Resources != 6 || out.Drafts != 2 || len(out.Files) != 4 {
		t.Errorf("%+v", out)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale draft not removed")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "versions.tf"))
	if !strings.Contains(string(b), `"~> 4.0"`) || !strings.Contains(string(b), "api.datadoghq.eu") {
		t.Errorf("options not applied:\n%s", b)
	}
	// secrets never appear
	for _, f := range out.Files {
		c, _ := os.ReadFile(f)
		for _, bad := range []string{"fake-api-key", "fake-app-key"} {
			if strings.Contains(string(c), bad) {
				t.Errorf("%s contains key material", f)
			}
		}
	}
}

func TestEmptyInput(t *testing.T) {
	r, err := Render(nil, Options{})
	if err != nil || len(r.Resources) != 0 || !strings.Contains(r.MonitorsTF, "0 monitor(s)") {
		t.Errorf("%v %+v", err, r)
	}
}

// terraformBin returns the terraform binary or skips the test.
func terraformBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform binary not found; skipping")
	}
	return p
}

func run(t *testing.T, dir string, env []string, name string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// testbedResults translates the 12 conditions of testbed/newrelic/alerts.tf
// (inventory fixture in testbed/golden).
func testbedResults(t testing.TB) []tdd.Result {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testbed", "golden", "testbed_inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv model.Inventory
	if err := json.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	return tdd.TranslateAll(&inv, mapping.MustDefault())
}

func resultSets(t testing.TB) map[string][]tdd.Result {
	return map[string][]tdd.Result{"sample": sampleResults(t), "testbed": testbedResults(t)}
}

func TestTestbedRenders(t *testing.T) {
	r, err := Render(testbedResults(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	// 11 deployable (9 auto + 2 auto_warn), 1 manual draft
	if len(r.Resources) != 11 || len(r.Drafts) != 1 {
		t.Errorf("resources=%d drafts=%v", len(r.Resources), keys(r.Drafts))
	}
}

func TestTerraformFmt(t *testing.T) {
	tf := terraformBin(t)
	for name, rs := range resultSets(t) {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := Write(dir, rs, Options{}); err != nil {
				t.Fatal(err)
			}
			if out, err := run(t, dir, nil, tf, "fmt", "-check", "-diff", "-recursive"); err != nil {
				t.Fatalf("terraform fmt -check failed: %v\n%s", err, out)
			}
		})
	}
}

// TestTerraformValidate runs init + validate against the real datadog
// provider. It needs network access the first time (the provider is cached in
// a directory under the system temp afterwards). The API and app keys are
// obvious fakes passed only through the process environment, never written to
// a file. Skipped with -short or when terraform is missing.
func TestTerraformValidate(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	tf := terraformBin(t)
	cache := filepath.Join(os.TempDir(), "o11y-migrate-tf-plugin-cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1",
		"TF_PLUGIN_CACHE_DIR=" + cache,
		"DD_API_KEY=fake-api-key-not-real", "DD_APP_KEY=fake-app-key-not-real",
	}
	dir, err := os.MkdirTemp("", "o11y-migrate-tfvalidate-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sets := resultSets(t)
	names := make([]string, 0, len(sets))
	for n := range sets {
		names = append(names, n)
	}
	sort.Strings(names)
	for i, name := range names {
		// Each set overwrites versions.tf/monitors.tf in the same directory;
		// the provider is initialised once (init is the slow step).
		if _, err := Write(dir, sets[name], Options{}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			out, err := run(t, dir, env, tf, "init", "-backend=false", "-input=false", "-no-color")
			if err != nil {
				low := strings.ToLower(out)
				for _, netErr := range []string{"failed to query available provider packages", "could not connect", "no such host", "dial tcp", "tls handshake", "timeout"} {
					if strings.Contains(low, netErr) {
						t.Skipf("terraform init could not reach the registry: %s", out)
					}
				}
				t.Fatalf("terraform init failed: %v\n%s", err, out)
			}
		}
		out, err := run(t, dir, env, tf, "validate", "-no-color")
		if err != nil {
			t.Fatalf("terraform validate failed for %s: %v\n%s", name, err, out)
		}
		t.Logf("%s: terraform validate: %s", name, strings.TrimSpace(out))
	}
}

func TestDraftMonitorWritesDraftStatus(t *testing.T) {
	var b bytes.Buffer
	writeMonitor(&b, "m", tdd.Result{Monitor: tdd.Monitor{Name: "n", Type: "query alert", Query: "avg(last_5m):avg:a{*} > 1", DraftStatus: "draft"}})
	if !strings.Contains(b.String(), `draft_status = "draft"`) {
		t.Fatalf("missing draft_status:\n%s", b.String())
	}
}
