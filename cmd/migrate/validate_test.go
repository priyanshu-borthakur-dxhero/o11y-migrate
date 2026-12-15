package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/snapshot"
	tdd "o11y-migrate/internal/translate/datadog"
)

const (
	vNR  = "NRAK-VALIDATE-TEST-SECRET"
	vAPI = "dd-api-VALIDATE-SECRET"
	vApp = "dd-app-VALIDATE-SECRET"
)

func validateEnv(vars map[string]string) (*Env, *bytes.Buffer, *bytes.Buffer) {
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	return &Env{Stdout: out, Stderr: errb, Getenv: func(k string) string { return vars[k] }, Now: func() time.Time { return fixedNow }}, out, errb
}

func fakePlatforms(t *testing.T, ddStatus int) (nrURL, ddURL string) {
	t.Helper()
	nr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":{"actor":{"account":{"nrql":{"results":[{"count":100}]}}}}}`))
	}))
	t.Cleanup(nr.Close)
	dd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ddStatus != 200 {
			w.WriteHeader(ddStatus)
			w.Write([]byte(`{"errors":["Forbidden"]}`))
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/monitor/validate"):
			w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/api/v1/query"):
			w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,50],[2,52]]}]}`))
		case strings.HasSuffix(r.URL.Path, "/api/v2/query/scalar"):
			w.Write([]byte(`{"data":{"attributes":{"columns":[{"name":"query1","type":"number","values":[101]}]}}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(dd.Close)
	return nr.URL, dd.URL
}

func TestValidateRunsAndWritesParityFiles(t *testing.T) {
	dir := testbedSnapshot(t)
	nrURL, ddURL := fakePlatforms(t, 200)
	env, out, errb := validateEnv(map[string]string{"NEW_RELIC_USER_KEY": vNR, "DD_API_KEY": vAPI, "DD_APP_KEY": vApp})
	code := run([]string{"validate", "--snapshot", dir, "--newrelic-url", nrURL, "--datadog-url", ddURL}, env)
	if code != exitOK && code != exitPartial {
		t.Fatalf("validate = %d\nstdout:\n%s\nstderr:\n%s", code, out, errb)
	}
	for _, f := range []string{validateJSONFile, validateHTMLFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s missing: %v", f, err)
		}
	}
	if !strings.Contains(out.String(), "parity:") {
		t.Fatalf("no parity summary:\n%s", out)
	}
	for _, s := range []string{vNR, vAPI, vApp} {
		if strings.Contains(out.String()+errb.String(), s) {
			t.Fatalf("a key leaked into the output")
		}
		for _, f := range []string{validateJSONFile, validateHTMLFile} {
			b, _ := os.ReadFile(filepath.Join(dir, f))
			if strings.Contains(string(b), s) {
				t.Fatalf("a key leaked into %s", f)
			}
		}
	}
}

func TestValidateStopsOnBadCredentials(t *testing.T) {
	dir := testbedSnapshot(t)
	nrURL, ddURL := fakePlatforms(t, 401)
	env, _, errb := validateEnv(map[string]string{"NEW_RELIC_USER_KEY": vNR, "DD_API_KEY": vAPI, "DD_APP_KEY": vApp})
	if code := run([]string{"validate", "--snapshot", dir, "--newrelic-url", nrURL, "--datadog-url", ddURL}, env); code != exitRuntime {
		t.Fatalf("validate with 401 = %d, want %d", code, exitRuntime)
	}
	if !strings.Contains(errb.String(), "credentials") {
		t.Fatalf("stderr should explain: %s", errb)
	}
}

func TestValidateNeedsKeysAndSnapshot(t *testing.T) {
	env, _, errb := validateEnv(nil)
	if code := run([]string{"validate"}, env); code != exitUsage {
		t.Fatalf("no --snapshot = %d", code)
	}
	if code := run([]string{"validate", "--snapshot", testbedSnapshot(t)}, env); code != exitRuntime || !strings.Contains(errb.String(), "NEW_RELIC_USER_KEY") {
		t.Fatalf("missing keys = %d: %s", code, errb)
	}
}

func validateArgs(dir, nrURL, ddURL string, extra ...string) []string {
	return append([]string{"validate", "--snapshot", dir, "--newrelic-url", nrURL, "--datadog-url", ddURL}, extra...)
}

func TestValidateFixedWindowAndDashboardSelection(t *testing.T) {
	dir := snapshotWithDashboards(t)
	s, err := snapshot.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	ds := tdd.TranslateDashboards(s.Inventory, mustDefaultCatalog(t))
	if len(ds) == 0 {
		t.Skip("the testbed snapshot has no dashboards")
	}
	nrURL, ddURL := fakePlatforms(t, 200)
	keys := map[string]string{"NEW_RELIC_USER_KEY": vNR, "DD_API_KEY": vAPI, "DD_APP_KEY": vApp}

	// RFC3339 window, one dashboard: alert conditions are skipped by default
	env, out, errb := validateEnv(keys)
	code := run(validateArgs(dir, nrURL, ddURL, "--dashboard", ds[0].Name, "--from", "2026-12-15T11:36:00Z", "--to", "2026-12-15T11:51:00Z"), env)
	if code != exitOK && code != exitPartial {
		t.Fatalf("validate = %d\n%s\n%s", code, out, errb)
	}
	text := out.String()
	if !strings.Contains(text, "window:   2026-12-15T11:36:00Z to 2026-12-15T11:51:00Z UTC (15m0s)") {
		t.Errorf("window not printed:\n%s", text)
	}
	if !strings.Contains(text, "validating 0 alert conditions and 1 dashboards") {
		t.Errorf("alerts must default off with --dashboard:\n%s", text)
	}

	// epoch milliseconds, and --alerts=true brings the conditions back
	env, out, _ = validateEnv(keys)
	code = run(validateArgs(dir, nrURL, ddURL, "--dashboard", ds[0].Name, "--alerts=true", "--from", "1797334560000", "--to", "1797335460000"), env)
	if code != exitOK && code != exitPartial {
		t.Fatalf("epoch window: validate = %d", code)
	}
	if strings.Contains(out.String(), "validating 0 alert conditions") || !strings.Contains(out.String(), "window:   2026-12-15T11:36:00Z to 2026-12-15T11:51:00Z") {
		t.Errorf("epoch window / --alerts=true:\n%s", out)
	}

	// --alerts=false without a dashboard selection
	env, out, _ = validateEnv(keys)
	run(validateArgs(dir, nrURL, ddURL, "--alerts=false"), env)
	if !strings.Contains(out.String(), "validating 0 alert conditions") {
		t.Errorf("--alerts=false:\n%s", out)
	}
}

func TestValidateFlagErrorsAreUsageErrors(t *testing.T) {
	dir := snapshotWithDashboards(t)
	nrURL, ddURL := fakePlatforms(t, 200)
	keys := map[string]string{"NEW_RELIC_USER_KEY": vNR, "DD_API_KEY": vAPI, "DD_APP_KEY": vApp}
	for name, extra := range map[string][]string{
		"from alone":      {"--from", "2026-12-15T11:36:00Z"},
		"to alone":        {"--to", "2026-12-15T11:51:00Z"},
		"bad time":        {"--from", "yesterday", "--to", "today"},
		"reversed":        {"--from", "2026-12-15T11:51:00Z", "--to", "2026-12-15T11:36:00Z"},
		"unmatched board": {"--dashboard", "no-such-dashboard"},
	} {
		env, _, errb := validateEnv(keys)
		if code := run(validateArgs(dir, nrURL, ddURL, extra...), env); code != exitUsage {
			t.Errorf("%s: validate = %d, want %d (%s)", name, code, exitUsage, errb)
		}
	}
	env, _, errb := validateEnv(keys)
	run(validateArgs(dir, nrURL, ddURL, "--dashboard", "no-such-dashboard"), env)
	if !strings.Contains(errb.String(), "no-such-dashboard") {
		t.Errorf("stderr should name the unmatched selector: %s", errb)
	}
}

// The old --tolerance flags still parse (they are deprecated aliases).
func TestValidateDeprecatedToleranceFlags(t *testing.T) {
	dir := testbedSnapshot(t)
	nrURL, ddURL := fakePlatforms(t, 200)
	env, _, errb := validateEnv(map[string]string{"NEW_RELIC_USER_KEY": vNR, "DD_API_KEY": vAPI, "DD_APP_KEY": vApp})
	code := run(validateArgs(dir, nrURL, ddURL, "--tolerance", "0.5", "--tolerance-count", "0.25", "--tol-points", "2"), env)
	if code != exitOK && code != exitPartial {
		t.Fatalf("validate = %d: %s", code, errb)
	}
}

func TestParseWhen(t *testing.T) {
	want := time.Date(2026, 12, 15, 11, 36, 0, 0, time.UTC)
	for _, in := range []string{"2026-12-15T11:36:00Z", "2026-12-15T12:36:00+01:00", "1797334560000", "1797334560"} {
		got, err := parseWhen(in)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseWhen(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "now", "12345", "2026-12-15"} {
		if _, err := parseWhen(in); err == nil {
			t.Errorf("parseWhen(%q) must fail", in)
		}
	}
}

func mustDefaultCatalog(t *testing.T) *mapping.Catalog {
	t.Helper()
	cat, err := mapping.Default()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}
