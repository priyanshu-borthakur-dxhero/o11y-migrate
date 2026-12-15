package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"o11y-migrate/internal/snapshot"
)

const (
	testKey     = "NRAK-CLI-TESTKEY-DO-NOT-LEAK-0123"
	wantSummary = "2 services · 1 host · 1 browser app · 1 dashboard / 2 widgets · 2 conditions in 2 policies · 3 destinations"
	hookSecret  = "SUPERSECRETWEBHOOKTOKEN99"
)

var fixedNow = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

// ---- fake NerdGraph ---------------------------------------------------------

type m = map[string]any

type fakeNG struct {
	t    *testing.T
	echo bool // answer 401 and echo the API key in the body (hostile server)

	mu          sync.Mutex
	requests    int
	badKey      int
	nonQuery    int
	hosts       []string // host the client believed it was talking to
	entityQuery []string
}

type gqlReq struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func data(v any) m { return m{"data": v} }

func (f *fakeNG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req gqlReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	f.requests++
	if r.Method != http.MethodPost || r.Header.Get("API-Key") != testKey {
		f.badKey++
	}
	if strings.Contains(req.Query, "mutation") {
		f.nonQuery++
	}
	f.mu.Unlock()
	if f.echo {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error":"invalid key %s"}`, r.Header.Get("API-Key"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f.route(req))
}

func ent(guid, name, etype, domain string) m {
	return m{"guid": guid, "name": name, "entityType": etype, "domain": domain, "tags": []m{}}
}

func (f *fakeNG) route(req gqlReq) m {
	q := req.Query
	search := func(ents ...m) m {
		return data(m{"actor": m{"entitySearch": m{"results": m{"nextCursor": nil, "entities": ents}}}})
	}
	switch {
	case strings.Contains(q, "entitySearch("):
		query, _ := req.Variables["query"].(string)
		f.mu.Lock()
		f.entityQuery = append(f.entityQuery, query)
		f.mu.Unlock()
		switch {
		case strings.Contains(query, "'APM'"):
			return search(ent("APM1", "shop", "APM_APPLICATION_ENTITY", "APM"), ent("APM2", "inventory", "APM_APPLICATION_ENTITY", "APM"))
		case strings.Contains(query, "'INFRA'"):
			return search(ent("HOST1", "web-01", "HOST_ENTITY", "INFRA"))
		case strings.Contains(query, "'BROWSER'"):
			return search(ent("BR1", "shop-web", "BROWSER_APPLICATION_ENTITY", "BROWSER"))
		case strings.Contains(query, "'VIZ'"):
			return search(ent("DASH1", "Shop overview", "DASHBOARD_ENTITY", "VIZ"))
		default:
			return search()
		}
	case strings.Contains(q, "entity(guid"):
		return data(m{"actor": m{"entity": m{
			"guid": "DASH1", "name": "Shop overview", "description": "main board",
			"pages": []m{{"guid": "PAGE1", "name": "Overview", "description": nil, "widgets": []m{
				{
					"id": "w-line", "title": "Throughput", "visualization": m{"id": "viz.line"},
					"layout":           m{"column": 1, "row": 1, "width": 6, "height": 3},
					"rawConfiguration": m{"nrqlQueries": []m{{"accountId": 1234, "query": "SELECT rate(count(*), 1 minute) FROM Transaction TIMESERIES"}}},
				},
				{
					"id": "w-md", "title": "", "visualization": m{"id": "viz.markdown"},
					"layout":           m{"column": 7, "row": 1, "width": 6, "height": 3},
					"rawConfiguration": m{"text": "# Notes"},
				},
			}}},
			"variables": []m{},
		}}})
	case strings.Contains(q, "policiesSearch("):
		return data(m{"actor": m{"account": m{"alerts": m{"policiesSearch": m{"nextCursor": nil, "policies": []m{
			{"id": "11", "name": "Web errors", "incidentPreference": "PER_POLICY"},
			{"id": "12", "name": "Hosts", "incidentPreference": "PER_CONDITION"},
		}}}}}})
	case strings.Contains(q, "nrqlConditionsSearch("):
		return data(m{"actor": m{"account": m{"alerts": m{"nrqlConditionsSearch": m{"nextCursor": nil, "nrqlConditions": []m{
			{
				"id": "501", "policyId": "11", "name": "High error rate", "enabled": true, "type": "STATIC",
				"nrql":       m{"query": "SELECT percentage(count(*), WHERE error IS true) FROM Transaction"},
				"terms":      []m{{"priority": "CRITICAL", "operator": "ABOVE", "threshold": 5.5, "thresholdDuration": 300, "thresholdOccurrences": "ALL"}},
				"signal":     m{"aggregationWindow": 60, "aggregationMethod": "EVENT_FLOW", "aggregationDelay": 120, "aggregationTimer": nil, "slideBy": nil},
				"expiration": nil,
			},
			{
				"id": "502", "policyId": "12", "name": "CPU baseline", "enabled": false, "type": "BASELINE",
				"nrql":   m{"query": "SELECT average(cpuPercent) FROM SystemSample"},
				"terms":  []m{{"priority": "CRITICAL", "operator": "ABOVE", "threshold": 3, "thresholdDuration": 600, "thresholdOccurrences": "AT_LEAST_ONCE"}},
				"signal": nil, "expiration": nil, "baselineDirection": "UPPER_ONLY",
			},
		}}}}}})
	case strings.Contains(q, "workflows("):
		return data(m{"actor": m{"account": m{"aiWorkflows": m{"workflows": m{"nextCursor": nil, "entities": []m{{
			"id": "w1", "name": "Page on errors", "enabled": true,
			"destinationConfigurations": []m{{"channelId": "ch-email", "name": "x", "type": "EMAIL"}, {"channelId": "ch-hook"}},
			"issuesFilter":              m{"predicates": []m{{"attribute": "labels.policyIds", "operator": "EXACTLY_MATCHES", "values": []string{"11"}}}},
		}}}}}}})
	case strings.Contains(q, "destinations("):
		return data(m{"actor": m{"account": m{"aiNotifications": m{"destinations": m{"nextCursor": nil, "entities": []m{
			{"id": "d-email", "name": "Ops mailbox", "type": "EMAIL", "active": true, "properties": []m{{"key": "email", "value": "ops@example.com"}}},
			{"id": "d-hook", "name": "Hook dest", "type": "WEBHOOK", "active": true, "properties": []m{{"key": "url", "value": "https://hooks.example.com/services/T0/" + hookSecret + "?token=" + hookSecret}}},
			{"id": "d-orphan", "name": "Unused slack", "type": "SLACK", "active": false, "properties": []m{}},
		}}}}}})
	case strings.Contains(q, "channels("):
		return data(m{"actor": m{"account": m{"aiNotifications": m{"channels": m{"nextCursor": nil, "entities": []m{
			{"id": "ch-email", "name": "Ops email", "type": "EMAIL", "destinationId": "d-email", "properties": []m{}},
			{"id": "ch-hook", "name": "Ops webhook", "type": "WEBHOOK", "destinationId": "d-hook", "properties": []m{}},
		}}}}}})
	}
	f.t.Errorf("fake: unrouted query: %.80s", q)
	return m{"errors": []m{{"message": "unrouted"}}}
}

// rewriteTransport sends every request to the test server and records the
// host the client addressed.
type rewriteTransport struct {
	target *url.URL
	f      *fakeNG
}

func (rt *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.f.mu.Lock()
	rt.f.hosts = append(rt.f.hosts, req.URL.Host)
	rt.f.mu.Unlock()
	r2 := req.Clone(req.Context())
	r2.URL.Scheme, r2.URL.Host, r2.Host = rt.target.Scheme, rt.target.Host, rt.target.Host
	return http.DefaultTransport.RoundTrip(r2)
}

// ---- harness ----------------------------------------------------------------

type harness struct {
	t      *testing.T
	fake   *fakeNG
	env    *Env
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	out    string // out dir inside the temp dir
	tmp    string
}

func newHarness(t *testing.T, vars map[string]string) *harness {
	t.Helper()
	f := &fakeNG{t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	h := &harness{t: t, fake: f, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, tmp: t.TempDir()}
	h.out = filepath.Join(h.tmp, "out")
	h.env = &Env{
		Stdout: h.stdout, Stderr: h.stderr,
		Getenv: func(k string) string { return vars[k] },
		HTTP:   &http.Client{Transport: &rewriteTransport{target: target, f: f}},
		Now:    func() time.Time { return fixedNow },
	}
	return h
}

func (h *harness) run(args ...string) int { return run(args, h.env) }

func (h *harness) writeConfig(body string) string {
	h.t.Helper()
	p := filepath.Join(h.tmp, "migrate.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) config() string {
	return h.writeConfig(fmt.Sprintf("newrelic:\n  region: EU\n  accountId: 1234\noutDir: '%s'\n", filepath.ToSlash(h.out)))
}

// assertNoKey fails if the key appears in stdout, stderr or any file under dir.
func (h *harness) assertNoKey(dirs ...string) {
	h.t.Helper()
	if strings.Contains(h.stdout.String(), testKey) {
		h.t.Error("API key leaked to stdout")
	}
	if strings.Contains(h.stderr.String(), testKey) {
		h.t.Error("API key leaked to stderr")
	}
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() {
				return nil
			}
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				h.t.Error(rerr)
			} else if bytes.Contains(b, []byte(testKey)) {
				h.t.Errorf("API key leaked into %s", p)
			}
			return nil
		})
	}
}

func (h *harness) snapshotDir() string {
	h.t.Helper()
	entries, err := os.ReadDir(h.out)
	if err != nil {
		h.t.Fatal(err)
	}
	if len(entries) != 1 {
		h.t.Fatalf("want exactly one snapshot dir in %s, got %d", h.out, len(entries))
	}
	return filepath.Join(h.out, entries[0].Name())
}

func keyEnv() map[string]string { return map[string]string{"NEW_RELIC_USER_KEY": testKey} }

// ---- dispatch and usage -----------------------------------------------------

func TestDispatchExitCodes(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		want     int
		inStdout string
		inStderr string
	}{
		{"no args", nil, 2, "", "usage: migrate"},
		{"unknown command", []string{"frobnicate"}, 2, "", `unknown command "frobnicate"`},
		{"help", []string{"help"}, 0, "usage: migrate", ""},
		{"-h", []string{"-h"}, 0, "discover", ""},
		{"version", []string{"version"}, 0, "migrate " + version, ""},
		{"version extra arg", []string{"version", "x"}, 2, "", "unexpected argument"},
		{"version bad flag", []string{"version", "--nope"}, 2, "", "flag provided but not defined"},
		{"discover -h", []string{"discover", "-h"}, 0, "", "-account-id"},
		{"discover bad flag", []string{"discover", "--nope"}, 2, "", "flag provided but not defined"},
		{"discover stray arg", []string{"discover", "oops"}, 2, "", "unexpected argument"},
		{"report without snapshot", []string{"report"}, 2, "", "--snapshot is required"},
		{"plan needs snapshot", []string{"plan"}, 2, "", "--snapshot is required"},
		{"generate needs snapshot", []string{"generate"}, 2, "", "--snapshot is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			if got := h.run(tt.args...); got != tt.want {
				t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", got, tt.want, h.stdout, h.stderr)
			}
			if !strings.Contains(h.stdout.String(), tt.inStdout) {
				t.Errorf("stdout %q lacks %q", h.stdout, tt.inStdout)
			}
			if !strings.Contains(h.stderr.String(), tt.inStderr) {
				t.Errorf("stderr %q lacks %q", h.stderr, tt.inStderr)
			}
		})
	}
}

func TestUsageListsEveryCommand(t *testing.T) {
	h := newHarness(t, nil)
	h.run("help")
	for _, c := range []string{"discover", "report", "plan", "generate", "validate", "version"} {
		if !strings.Contains(h.stdout.String(), c) {
			t.Errorf("usage lacks %s", c)
		}
		if _, ok := commands[c]; !ok {
			t.Errorf("command %s is not in the dispatch table", c)
		}
	}
}

// ---- discover ---------------------------------------------------------------

func TestDiscoverHappyPath(t *testing.T) {
	h := newHarness(t, keyEnv())
	if code := h.run("discover", "--config", h.config()); code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, h.stdout, h.stderr)
	}
	lines := strings.Split(strings.TrimSpace(h.stdout.String()), "\n")
	if lines[0] != wantSummary {
		t.Fatalf("summary line = %q\nwant        %q", lines[0], wantSummary)
	}

	dir := h.snapshotDir()
	if filepath.Base(dir) != "20261210T080000Z" {
		t.Errorf("snapshot dir name = %s", filepath.Base(dir))
	}
	for _, f := range []string{"manifest.json", "inventory.json", "report.html"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
			t.Errorf("%s missing or empty: %v", f, err)
		}
	}
	snap, err := snapshot.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.Verify(); err != nil {
		t.Fatal(err)
	}
	if len(snap.Manifest.Raw) == 0 || snap.Manifest.Region != "EU" || snap.Manifest.AccountID != 1234 {
		t.Fatalf("manifest: %+v", snap.Manifest)
	}
	if len(snap.Inventory.Rules) != 2 || len(snap.Inventory.Dashboards) != 1 {
		t.Fatalf("inventory: %+v", snap.Inventory)
	}
	if !strings.Contains(h.stdout.String(), filepath.Join(dir, "report.html")) {
		t.Errorf("stdout does not name the report: %s", h.stdout)
	}

	// Request hygiene: key sent as a header only, queries only, EU endpoint.
	if h.fake.requests == 0 || h.fake.badKey != 0 || h.fake.nonQuery != 0 {
		t.Errorf("requests=%d badKey=%d nonQuery=%d", h.fake.requests, h.fake.badKey, h.fake.nonQuery)
	}
	for _, host := range h.fake.hosts {
		if host != "api.eu.newrelic.com" {
			t.Errorf("client addressed %s, want api.eu.newrelic.com", host)
		}
	}
	h.assertNoKey(h.tmp)

	// The report is the v0 report and hides the webhook secret.
	rep, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{wantSummary, "Translation status", "High error rate", "https://hooks.example.com/services/***?***"} {
		if !strings.Contains(string(rep), want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(string(rep), hookSecret) {
		t.Error("report leaks the webhook secret")
	}
	// The raw snapshot is verbatim API data, so the webhook URL is there; the
	// report is the only place that promises masking.
}

func TestDiscoverVerboseNeverPrintsKey(t *testing.T) {
	h := newHarness(t, keyEnv())
	if code := h.run("discover", "--config", h.config(), "--verbose"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	if !strings.Contains(h.stdout.String(), "API key from NEW_RELIC_USER_KEY") {
		t.Errorf("verbose output should name the variable: %s", h.stdout)
	}
	h.assertNoKey(h.tmp)
}

func TestDiscoverFlagsOverrideConfig(t *testing.T) {
	h := newHarness(t, keyEnv())
	cfg := h.writeConfig("newrelic:\n  region: EU\n  accountId: 111\noutDir: nowhere\n")
	other := filepath.Join(h.tmp, "elsewhere")
	if code := h.run("discover", "--config", cfg, "--region", "us", "--account-id", "1234", "--out", other); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	for _, host := range h.fake.hosts {
		if host != "api.newrelic.com" {
			t.Errorf("--region us ignored: host %s", host)
		}
	}
	for _, q := range h.fake.entityQuery {
		if !strings.Contains(q, "accountId = 1234") {
			t.Errorf("--account-id ignored: %s", q)
		}
	}
	h.out = other
	dir := h.snapshotDir()
	snap, err := snapshot.Read(dir)
	if err != nil || snap.Manifest.Region != "US" || snap.Manifest.AccountID != 1234 {
		t.Fatalf("manifest: %+v err=%v", snap.Manifest, err)
	}
	if _, err := os.Stat("nowhere"); err == nil {
		t.Error("config outDir was used despite --out")
	}
}

func TestDiscoverWithoutConfigFile(t *testing.T) {
	h := newHarness(t, keyEnv())
	if code := h.run("discover", "--account-id", "1234", "--out", h.out); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	h.snapshotDir()
}

func TestDiscoverCustomKeyEnv(t *testing.T) {
	h := newHarness(t, map[string]string{"MY_NR_KEY": testKey})
	cfg := h.writeConfig(fmt.Sprintf("newrelic:\n  accountId: 1234\n  userKeyEnv: MY_NR_KEY\noutDir: '%s'\n", filepath.ToSlash(h.out)))
	if code := h.run("discover", "--config", cfg); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	h.assertNoKey(h.tmp)
}

func TestDiscoverTwiceSameSecondGetsDistinctDirs(t *testing.T) {
	h := newHarness(t, keyEnv())
	for i := 0; i < 2; i++ {
		if code := h.run("discover", "--config", h.config()); code != 0 {
			t.Fatalf("run %d: exit %d: %s", i, code, h.stderr)
		}
	}
	entries, err := os.ReadDir(h.out)
	if err != nil || len(entries) != 2 {
		t.Fatalf("want 2 snapshot dirs, got %v (%v)", entries, err)
	}
}

func TestDiscoverErrors(t *testing.T) {
	tests := []struct {
		name   string
		vars   map[string]string
		config string // "" = no config file
		args   []string
		want   int
		stderr string
	}{
		{"missing key", nil, "ok", nil, 1, "NEW_RELIC_USER_KEY is empty or unset"},
		{"blank key", map[string]string{"NEW_RELIC_USER_KEY": "   "}, "ok", nil, 1, "empty or unset"},
		{"missing account id", keyEnv(), "", []string{"--out", "x"}, 2, "accountId is required"},
		{"bad region", keyEnv(), "ok", []string{"--region", "APAC"}, 2, "region must be US or EU"},
		{"unknown yaml key", keyEnv(), "newrelic:\n  accountId: 1\n  acountId: 2\noutDir: x\n", nil, 2, "acountId"},
		{"config not found", keyEnv(), "missing", nil, 2, "config:"},
		{"key pasted into userKeyEnv", keyEnv(), "newrelic:\n  accountId: 1\n  userKeyEnv: " + testKey + "\noutDir: x\n", nil, 2, "NAME of an environment variable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.vars)
			args := []string{"discover"}
			switch tt.config {
			case "":
			case "ok":
				args = append(args, "--config", h.config())
			case "missing":
				args = append(args, "--config", filepath.Join(h.tmp, "nope.yaml"))
			default:
				args = append(args, "--config", h.writeConfig(tt.config))
			}
			args = append(args, tt.args...)
			if got := h.run(args...); got != tt.want {
				t.Fatalf("exit = %d, want %d\nstderr: %s", got, tt.want, h.stderr)
			}
			if !strings.Contains(h.stderr.String(), tt.stderr) {
				t.Errorf("stderr %q lacks %q", h.stderr, tt.stderr)
			}
			if h.fake.requests != 0 {
				t.Errorf("made %d requests despite the error", h.fake.requests)
			}
			h.assertNoKey()
		})
	}
}

// A server that echoes the API key into its error body must not make the key
// appear in anything the tool prints or writes.
func TestDiscoverHostileServerCannotLeakKey(t *testing.T) {
	h := newHarness(t, keyEnv())
	h.fake.echo = true
	code := h.run("discover", "--config", h.config(), "--verbose")
	if code != 1 {
		t.Fatalf("exit = %d, want 1\nstderr: %s", code, h.stderr)
	}
	if !strings.Contains(h.stderr.String(), "401") {
		t.Errorf("error should mention the HTTP status: %s", h.stderr)
	}
	h.assertNoKey(h.tmp)
	// No manifest: the capture is marked incomplete.
	if entries, err := os.ReadDir(h.out); err == nil {
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(h.out, e.Name(), "manifest.json")); err == nil {
				t.Error("failed discovery wrote a manifest.json")
			}
		}
	}
	if !strings.Contains(h.stderr.String(), "without manifest.json") {
		t.Errorf("error should say the capture is partial: %s", h.stderr)
	}
}

// ---- report -----------------------------------------------------------------

func TestReportFromSnapshot(t *testing.T) {
	h := newHarness(t, keyEnv())
	if code := h.run("discover", "--config", h.config()); code != 0 {
		t.Fatalf("discover: %d %s", code, h.stderr)
	}
	dir := h.snapshotDir()
	rp := filepath.Join(dir, "report.html")
	orig, err := os.ReadFile(rp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rp); err != nil {
		t.Fatal(err)
	}

	h.stdout.Reset()
	h.stderr.Reset()
	if code := h.run("report", "--snapshot", dir); code != 0 {
		t.Fatalf("report: %d %s", code, h.stderr)
	}
	again, err := os.ReadFile(rp)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, again) {
		t.Error("regenerated report differs from the one discover wrote")
	}
	if !strings.HasPrefix(h.stdout.String(), wantSummary+"\n") {
		t.Errorf("stdout: %s", h.stdout)
	}

	custom := filepath.Join(h.tmp, "custom", "r.html")
	if code := h.run("report", "--snapshot", dir, "--out", custom); code != 0 {
		t.Fatalf("report --out: %d %s", code, h.stderr)
	}
	if b, err := os.ReadFile(custom); err != nil || !bytes.Equal(b, orig) {
		t.Errorf("custom report: err=%v", err)
	}
	h.assertNoKey(h.tmp)
}

func TestReportErrors(t *testing.T) {
	h := newHarness(t, keyEnv())
	if code := h.run("report", "--snapshot", filepath.Join(h.tmp, "absent")); code != 1 {
		t.Errorf("missing snapshot: exit %d", code)
	}

	if code := h.run("discover", "--config", h.config()); code != 0 {
		t.Fatalf("discover: %d %s", code, h.stderr)
	}
	dir := h.snapshotDir()
	entries, err := os.ReadDir(filepath.Join(dir, "raw"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("raw dir: %v", err)
	}
	// Tamper with a raw page: the manifest hash no longer matches.
	if err := os.WriteFile(filepath.Join(dir, "raw", entries[0].Name()), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.stderr.Reset()
	if code := h.run("report", "--snapshot", dir); code != 1 || !strings.Contains(h.stderr.String(), "manifest hash") {
		t.Errorf("tampered snapshot: exit %d stderr %s", code, h.stderr)
	}
}
