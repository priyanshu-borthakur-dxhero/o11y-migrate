package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"o11y-migrate/internal/fsutil"
	"o11y-migrate/internal/secrets"
	tfdd "o11y-migrate/internal/target/datadog"
)

const (
	applyLogFile   = "apply.log"
	publishedFile  = "published.json"
	terraformPlan  = "tfplan"
	apiURLVariable = "datadog_api_url"
)

func init() {
	register("apply", "run Terraform in a generate output folder: plan by default, create with --yes", cmdApply)
}

// newTerraformRunner builds the runner for the terraform binary. Tests replace it.
var newTerraformRunner = func(bin string) (tfdd.Runner, error) { return tfdd.NewExecRunner(bin) }

func cmdApply(args []string, env *Env) int {
	fs := newFlagSet("apply", env)
	dir := fs.String("dir", "", "Terraform directory written by generate (required)")
	yes := fs.Bool("yes", false, "really apply (or destroy); without it only init and plan run and nothing is created")
	destroy := fs.Bool("destroy", false, "plan the destruction of what this directory manages; with --yes, destroy it")
	tfBin := fs.String("terraform", "terraform", "path to the terraform binary")
	site := fs.String("datadog-site", "", "Datadog site, for example datadoghq.com or datadoghq.eu (default: the folder's own default, or $DD_SITE)")
	if code, done := parse(fs, args); done {
		return code
	}
	if *dir == "" {
		fmt.Fprintln(env.Stderr, "migrate apply: --dir is required (the folder written by migrate generate)")
		return exitUsage
	}
	if st, err := os.Stat(filepath.Join(*dir, "versions.tf")); err != nil || st.IsDir() {
		fmt.Fprintf(env.Stderr, "migrate apply: %s has no versions.tf: run migrate generate first and pass its output folder as --dir\n", *dir)
		return exitUsage
	}
	siteValue, explicitSite := *site, *site != ""
	if siteValue == "" {
		siteValue = env.Getenv("DD_SITE")
		explicitSite = siteValue != ""
	}
	ddSite, err := tfdd.NormalizeSite(siteValue)
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate apply: %v\n", err)
		return exitUsage
	}

	apiKey, err := envProvider{name: "DD_API_KEY", getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate apply: %v\n", err)
		return exitRuntime
	}
	appKey, err := envProvider{name: "DD_APP_KEY", getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate apply: %v\n", err)
		return exitRuntime
	}
	runner, err := newTerraformRunner(*tfBin)
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate apply: %v\n", err)
		return exitRuntime
	}

	a := &applier{env: env, dir: *dir, runner: runner, keys: []secrets.Secret{apiKey, appKey}}
	return a.run(*yes, *destroy, explicitSite, ddSite)
}

// applier runs the Terraform steps of one apply invocation.
type applier struct {
	env    *Env
	dir    string
	runner tfdd.Runner
	keys   []secrets.Secret
	log    io.Writer // apply.log, already redacted
}

func (a *applier) redact(s string) string {
	for _, k := range a.keys {
		if v := k.Reveal(); v != "" {
			s = strings.ReplaceAll(s, v, maskedKey)
		}
	}
	return s
}

func (a *applier) fail(format string, v ...any) int {
	fmt.Fprintln(a.env.Stderr, a.redact("migrate apply: "+fmt.Sprintf(format, v...)))
	return exitRuntime
}

// step runs one terraform command. Everything it prints goes, with the keys
// masked, to apply.log; a short selection goes to stdout. It returns the
// masked output.
func (a *applier) step(args ...string) (string, error) {
	fmt.Fprintf(a.log, "\n$ terraform %s\n", strings.Join(args, " "))
	var captured strings.Builder
	console := &consoleFilter{w: a.env.Stdout}
	rw := tfdd.NewRedactWriter(io.MultiWriter(a.log, &captured, console), maskedKey, a.secretValues()...)
	err := a.runner.Run(a.env.ctx(), a.dir, args, rw, rw)
	_ = rw.Flush()
	return captured.String(), err
}

func (a *applier) secretValues() []string {
	out := make([]string, 0, len(a.keys))
	for _, k := range a.keys {
		out = append(out, k.Reveal())
	}
	return out
}

func (a *applier) run(yes, destroy, explicitSite bool, site string) int {
	env := a.env
	logPath := filepath.Join(a.dir, applyLogFile)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return a.fail("%v", err)
	}
	defer lf.Close()
	a.log = lf

	action := "apply"
	if destroy {
		action = "destroy"
	}
	fmt.Fprintf(env.Stdout, "apply:    %s (%s)\n", a.dir, map[bool]string{true: action, false: "plan only"}[yes])
	fail := func(what string, err error) int {
		fmt.Fprintf(env.Stdout, "log:      %s\n", logPath)
		return a.fail("%s: %v", what, err)
	}

	if _, err := a.step("init", "-input=false", "-no-color"); err != nil {
		return fail("init", err)
	}

	planArgs := []string{"plan", "-input=false", "-no-color", "-out=" + terraformPlan}
	if destroy {
		planArgs = append(planArgs, "-destroy")
	}
	if explicitSite {
		planArgs = append(planArgs, "-var", apiURLVariable+"="+tfdd.APIURL(site))
	}
	_ = os.Remove(filepath.Join(a.dir, terraformPlan)) // never apply a stale plan
	planOut, err := a.step(planArgs...)
	if err != nil {
		return fail("plan", err)
	}
	summary := tfdd.PlanSummary(planOut)
	if summary == "" {
		summary = "plan finished (see " + logPath + ")"
	}
	fmt.Fprintf(env.Stdout, "plan:     %s\n", summary)

	if !yes {
		fmt.Fprintf(env.Stdout, "log:      %s\n", logPath)
		fmt.Fprintf(env.Stdout, "plan only: nothing was %s. Re-run with --yes to %s.\n",
			map[bool]string{true: "destroyed", false: "created or changed"}[destroy], action)
		return exitOK
	}

	if _, err := a.step("apply", "-input=false", "-no-color", terraformPlan); err != nil {
		return fail(action, err)
	}
	fmt.Fprintf(env.Stdout, "log:      %s\n", logPath)

	if destroy {
		_ = os.Remove(filepath.Join(a.dir, publishedFile))
		fmt.Fprintln(env.Stdout, "destroy complete")
		return exitOK
	}

	// The dashboards output tells what was created; failing to read it does not
	// undo the apply, so report it but keep the exit code at 1 so scripts notice.
	var outJSON bytes.Buffer
	rw := tfdd.NewRedactWriter(a.log, maskedKey, a.secretValues()...)
	fmt.Fprintf(a.log, "\n$ terraform output -json\n")
	if err := a.runner.Run(env.ctx(), a.dir, []string{"output", "-json", "-no-color"}, &outJSON, rw); err != nil {
		_ = rw.Flush()
		return a.fail("apply succeeded but reading the outputs failed: %v", err)
	}
	_ = rw.Flush()
	published, err := tfdd.ParseDashboardOutputs(outJSON.Bytes(), tfdd.AppURL(site))
	if err != nil {
		return a.fail("apply succeeded but %v", err)
	}
	if len(published) == 0 {
		fmt.Fprintln(env.Stdout, "apply complete (this folder defines no dashboards)")
		return exitOK
	}
	for _, p := range published {
		fmt.Fprintf(env.Stdout, "dashboard: %s\n           id %s\n           %s\n", p.Title, p.ID, p.URL)
	}
	data, err := json.MarshalIndent(published, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(filepath.Join(a.dir, publishedFile), append(data, '\n'), 0o644)
	}
	if err != nil {
		return a.fail("apply succeeded but writing %s failed: %v", publishedFile, err)
	}
	fmt.Fprintf(env.Stdout, "published: %s\n", filepath.Join(a.dir, publishedFile))
	return exitOK
}

// consoleFilter prints the few Terraform lines worth showing: the plan's
// resource actions (the summary is printed by run), apply results, provider installs and, from the
// first error on, everything.
type consoleFilter struct {
	w     io.Writer
	inErr bool
}

func (c *consoleFilter) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p), "\r\n")
	t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "│╷╵"))
	if strings.HasPrefix(t, "Error:") {
		c.inErr = true
	}
	show := c.inErr
	switch {
	case strings.HasPrefix(t, "Apply complete!"), strings.HasPrefix(t, "Destroy complete!"),
		strings.HasPrefix(t, "Warning:"), strings.HasPrefix(t, "- Installing"),
		strings.HasPrefix(t, "Terraform has been successfully initialized"):
		show = true
	case strings.HasPrefix(t, "# ") && (strings.Contains(t, " will be ") || strings.Contains(t, "must be replaced")):
		show = true
	}
	if show && line != "" {
		if _, err := fmt.Fprintf(c.w, "  tf: %s\n", line); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}
