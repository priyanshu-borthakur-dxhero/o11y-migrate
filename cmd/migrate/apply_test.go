package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tfdd "o11y-migrate/internal/target/datadog"
)

const (
	testDDAPI = "dd-api-key-0123456789abcdef-DO-NOT-LEAK"
	testDDApp = "dd-app-key-fedcba9876543210-DO-NOT-LEAK"
)

// fakeTerraform is a tfdd.Runner that answers from a script and records calls.
type fakeTerraform struct {
	mu    sync.Mutex
	calls [][]string
	// fail maps the first argument ("plan", "apply", ...) to an error.
	fail map[string]error
	// planOut / outputJSON are what plan and `output -json` print.
	planOut    string
	outputJSON string
}

func (f *fakeTerraform) Run(_ context.Context, dir string, args []string, stdout, stderr io.Writer) error {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{}, args...))
	f.mu.Unlock()
	switch args[0] {
	case "init":
		io.WriteString(stdout, "Terraform has been successfully initialized!\n")
	case "plan":
		// A hostile terraform that echoes the keys, in two chunks for the first.
		io.WriteString(stdout, "provider debug: key="+testDDAPI[:10])
		io.WriteString(stdout, testDDAPI[10:]+"\n")
		io.WriteString(stdout, "  # datadog_dashboard_json.x will be created\n")
		io.WriteString(stderr, f.planOut)
		if err := f.fail["plan"]; err != nil {
			io.WriteString(stderr, "Error: 403 Forbidden using "+testDDApp+"\n")
			return err
		}
		_ = os.WriteFile(filepath.Join(dir, "tfplan"), []byte("fake plan"), 0o600)
	case "apply":
		if err := f.fail["apply"]; err != nil {
			io.WriteString(stderr, "Error: apply broke\n")
			return err
		}
		io.WriteString(stdout, "Apply complete! Resources: 1 added, 0 changed, 0 destroyed.\n")
	case "output":
		io.WriteString(stdout, f.outputJSON)
	}
	return nil
}

func (f *fakeTerraform) names() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c[0])
	}
	return out
}

func (f *fakeTerraform) call(name string) []string {
	for _, c := range f.calls {
		if c[0] == name {
			return c
		}
	}
	return nil
}

const sampleOutputs = `{
  "dashboard_urls": {"sensitive": false, "type": ["map","string"], "value": {"G#P": "/dashboard/abc-def-ghi/title"}},
  "dashboards": {"sensitive": false, "type": "dynamic", "value": {
    "page_b": {"id": "bbb-222", "url": "/dashboard/bbb-222/second", "title": "Second", "nr_key": "G#P2"},
    "page_a": {"id": "aaa-111", "url": "/dashboard/aaa-111/first", "title": "First", "nr_key": "G#P1"}
  }}
}`

func applyHarness(t *testing.T) (*harness, *fakeTerraform, string) {
	t.Helper()
	h := newHarness(t, map[string]string{"DD_API_KEY": testDDAPI, "DD_APP_KEY": testDDApp})
	f := &fakeTerraform{planOut: "Plan: 1 to add, 0 to change, 0 to destroy.\n", outputJSON: sampleOutputs}
	old := newTerraformRunner
	newTerraformRunner = func(string) (tfdd.Runner, error) { return f, nil }
	t.Cleanup(func() { newTerraformRunner = old })
	dir := filepath.Join(t.TempDir(), "tf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "versions.tf"), []byte("# fake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return h, f, dir
}

func assertNoDDKeys(t *testing.T, h *harness, dir string) {
	t.Helper()
	for _, k := range []string{testDDAPI, testDDApp} {
		if strings.Contains(h.stdout.String(), k) || strings.Contains(h.stderr.String(), k) {
			t.Errorf("Datadog key leaked to the console:\n%s\n%s", h.stdout.String(), h.stderr.String())
		}
		_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), k) {
					t.Errorf("Datadog key leaked into %s", p)
				}
			}
			return nil
		})
	}
}

func TestApplyUsageErrors(t *testing.T) {
	h, f, dir := applyHarness(t)
	if code := h.run("apply"); code != exitUsage {
		t.Errorf("no --dir = %d, want %d", code, exitUsage)
	}
	if code := h.run("apply", "--dir", t.TempDir()); code != exitUsage {
		t.Errorf("dir without versions.tf = %d, want %d", code, exitUsage)
	}
	if code := h.run("apply", "--dir", dir, "--datadog-site", "not a site/"); code != exitUsage {
		t.Errorf("bad site = %d, want %d", code, exitUsage)
	}
	if code := h.run("apply", "--dir", dir, "stray"); code != exitUsage {
		t.Errorf("stray arg = %d, want %d", code, exitUsage)
	}
	if len(f.calls) != 0 {
		t.Errorf("terraform ran on a usage error: %v", f.calls)
	}
}

func TestApplyNeedsBothKeys(t *testing.T) {
	for _, missing := range []string{"DD_API_KEY", "DD_APP_KEY"} {
		h, f, dir := applyHarness(t)
		vars := map[string]string{"DD_API_KEY": testDDAPI, "DD_APP_KEY": testDDApp}
		delete(vars, missing)
		h.env.Getenv = func(k string) string { return vars[k] }
		if code := h.run("apply", "--dir", dir, "--yes"); code != exitRuntime {
			t.Errorf("without %s = %d, want %d", missing, code, exitRuntime)
		}
		if !strings.Contains(h.stderr.String(), missing) {
			t.Errorf("message does not name %s: %q", missing, h.stderr.String())
		}
		if len(f.calls) != 0 {
			t.Errorf("terraform ran without %s", missing)
		}
	}
}

func TestApplyTerraformMissing(t *testing.T) {
	h, _, dir := applyHarness(t)
	newTerraformRunner = func(bin string) (tfdd.Runner, error) {
		return nil, errors.New("terraform binary " + bin + " not found")
	}
	if code := h.run("apply", "--dir", dir, "--terraform", "nope"); code != exitRuntime {
		t.Errorf("code = %d", code)
	}
	if !strings.Contains(h.stderr.String(), "not found") {
		t.Errorf("stderr: %q", h.stderr.String())
	}
}

// Without --yes only init and plan run: nothing can be created.
func TestApplyPlanOnlyNeverApplies(t *testing.T) {
	h, f, dir := applyHarness(t)
	if code := h.run("apply", "--dir", dir); code != exitOK {
		t.Fatalf("code = %d\n%s", code, h.stderr.String())
	}
	if got := strings.Join(f.names(), ","); got != "init,plan" {
		t.Fatalf("terraform steps = %s, want init,plan", got)
	}
	plan := f.call("plan")
	if !contains(plan, "-out=tfplan") || !contains(plan, "-input=false") {
		t.Errorf("plan args = %v", plan)
	}
	if contains(plan, "-destroy") || contains(plan, "-var") {
		t.Errorf("plan args should have neither -destroy nor -var: %v", plan)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "plan:     Plan: 1 to add, 0 to change, 0 to destroy.") ||
		!strings.Contains(out, "nothing was created") || !strings.Contains(out, "--yes") {
		t.Errorf("stdout:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, publishedFile)); err == nil {
		t.Error("published.json written by a plan-only run")
	}
	if b, err := os.ReadFile(filepath.Join(dir, applyLogFile)); err != nil || !strings.Contains(string(b), "$ terraform plan") {
		t.Errorf("apply.log: %v %q", err, b)
	}
	assertNoDDKeys(t, h, dir)
}

func TestApplyYesCreatesAndPublishes(t *testing.T) {
	h, f, dir := applyHarness(t)
	if code := h.run("apply", "--dir", dir, "--yes", "--datadog-site", "datadoghq.eu"); code != exitOK {
		t.Fatalf("code = %d\n%s%s", code, h.stdout.String(), h.stderr.String())
	}
	if got := strings.Join(f.names(), ","); got != "init,plan,apply,output" {
		t.Fatalf("terraform steps = %s", got)
	}
	plan := f.call("plan")
	if !contains(plan, "datadog_api_url=https://api.datadoghq.eu/") {
		t.Errorf("site not passed as a variable: %v", plan)
	}
	if ap := f.call("apply"); !contains(ap, "tfplan") || contains(ap, "-auto-approve") {
		t.Errorf("apply must run the saved plan: %v", ap)
	}
	out := h.stdout.String()
	for _, want := range []string{"First", "aaa-111", "https://app.datadoghq.eu/dashboard/aaa-111/first", "bbb-222", "Apply complete!"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, publishedFile))
	if err != nil {
		t.Fatal(err)
	}
	var pub []tfdd.Published
	if err := json.Unmarshal(b, &pub); err != nil {
		t.Fatal(err)
	}
	if len(pub) != 2 || pub[0].Key != "page_a" || pub[0].ID != "aaa-111" || pub[0].Title != "First" ||
		pub[0].URL != "https://app.datadoghq.eu/dashboard/aaa-111/first" {
		t.Errorf("published.json = %+v", pub)
	}
	assertNoDDKeys(t, h, dir)
	if !strings.Contains(string(mustRead(t, filepath.Join(dir, applyLogFile))), "***") {
		t.Error("apply.log should show the masked key where terraform echoed it")
	}
}

func TestApplyDefaultSiteUsesEnvAndFolderDefault(t *testing.T) {
	h, f, dir := applyHarness(t)
	if code := h.run("apply", "--dir", dir, "--yes"); code != exitOK {
		t.Fatal(code)
	}
	if contains(f.call("plan"), "-var") {
		t.Errorf("no site given: the folder's default must stand: %v", f.call("plan"))
	}
	if !strings.Contains(h.stdout.String(), "https://app.datadoghq.com/dashboard/aaa-111/first") {
		t.Errorf("stdout:\n%s", h.stdout.String())
	}

	h, f, dir = applyHarness(t)
	h.env.Getenv = func(k string) string {
		return map[string]string{"DD_API_KEY": testDDAPI, "DD_APP_KEY": testDDApp, "DD_SITE": "us3.datadoghq.com"}[k]
	}
	if code := h.run("apply", "--dir", dir, "--yes"); code != exitOK {
		t.Fatal(code)
	}
	if !contains(f.call("plan"), "datadog_api_url=https://api.us3.datadoghq.com/") ||
		!strings.Contains(h.stdout.String(), "https://us3.datadoghq.com/dashboard/aaa-111/first") {
		t.Errorf("DD_SITE not honoured: %v\n%s", f.call("plan"), h.stdout.String())
	}
}

func TestApplyDestroy(t *testing.T) {
	h, f, dir := applyHarness(t)
	if code := h.run("apply", "--dir", dir, "--destroy"); code != exitOK {
		t.Fatal(code)
	}
	if got := strings.Join(f.names(), ","); got != "init,plan" || !contains(f.call("plan"), "-destroy") {
		t.Fatalf("--destroy without --yes: steps %s, plan %v", got, f.call("plan"))
	}
	if !strings.Contains(h.stdout.String(), "nothing was destroyed") {
		t.Errorf("stdout:\n%s", h.stdout.String())
	}

	h, f, dir = applyHarness(t)
	if err := os.WriteFile(filepath.Join(dir, publishedFile), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.run("apply", "--dir", dir, "--destroy", "--yes"); code != exitOK {
		t.Fatal(code)
	}
	if got := strings.Join(f.names(), ","); got != "init,plan,apply" || !contains(f.call("plan"), "-destroy") {
		t.Fatalf("--destroy --yes: steps %s, plan %v", got, f.call("plan"))
	}
	if _, err := os.Stat(filepath.Join(dir, publishedFile)); err == nil {
		t.Error("published.json should be removed after a destroy")
	}
	if !strings.Contains(h.stdout.String(), "destroy complete") {
		t.Errorf("stdout:\n%s", h.stdout.String())
	}
}

func TestApplyFailures(t *testing.T) {
	h, f, dir := applyHarness(t)
	f.fail = map[string]error{"plan": errors.New("terraform plan failed (exit 1)")}
	if code := h.run("apply", "--dir", dir, "--yes"); code != exitRuntime {
		t.Fatalf("plan failure = %d", code)
	}
	if got := strings.Join(f.names(), ","); got != "init,plan" {
		t.Errorf("apply must not run after a failed plan: %s", got)
	}
	if !strings.Contains(h.stdout.String(), "Error: 403 Forbidden") || !strings.Contains(h.stderr.String(), "plan") {
		t.Errorf("error not shown:\n%s\n%s", h.stdout.String(), h.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "tfplan")); err == nil {
		t.Error("a stale tfplan must not survive a failed plan")
	}
	assertNoDDKeys(t, h, dir)

	h, f, dir = applyHarness(t)
	f.fail = map[string]error{"apply": errors.New("terraform apply failed (exit 1)")}
	if code := h.run("apply", "--dir", dir, "--yes"); code != exitRuntime {
		t.Fatalf("apply failure = %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, publishedFile)); err == nil {
		t.Error("published.json written after a failed apply")
	}
}

func contains(args []string, sub string) bool {
	for _, a := range args {
		if strings.Contains(a, sub) {
			return true
		}
	}
	return false
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
