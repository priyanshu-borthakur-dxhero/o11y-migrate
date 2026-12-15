package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"o11y-migrate/internal/config"
	"o11y-migrate/internal/fsutil"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/report"
	"o11y-migrate/internal/secrets"
	"o11y-migrate/internal/snapshot"
	"o11y-migrate/internal/source/newrelic"
)

const (
	reportFile    = "report.html"
	defaultOutDir = "out"
	maskedKey     = "***"
)

func init() {
	register("discover", "read the New Relic account (read-only) into a snapshot and write the report", cmdDiscover)
	register("report", "regenerate the HTML report from a snapshot", cmdReport)
}

// envNameRe is what an environment variable name looks like. A value that
// does not match (for example a pasted API key) is never echoed.
var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envProvider reads a secret from the injectable environment.
type envProvider struct {
	name   string
	getenv func(string) string
}

var _ secrets.Provider = envProvider{}

func (p envProvider) Describe() string { return "env " + p.name }

func (p envProvider) Get() (secrets.Secret, error) {
	v := strings.TrimSpace(p.getenv(p.name))
	if v == "" {
		return secrets.Secret{}, fmt.Errorf("%w: environment variable %s is empty or unset", secrets.ErrNotFound, p.name)
	}
	return secrets.New(v), nil
}

// loadConfig builds the configuration for discover: the optional file first,
// then flags that were set on the command line, then defaults and validation.
func loadConfig(fs *flag.FlagSet, path, region, out string, accountID int64) (*config.Config, error) {
	var c config.Config
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		defer f.Close()
		if err := config.DecodeStrict(f, &c); err != nil {
			return nil, err
		}
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["region"] {
		c.NewRelic.Region = region
	}
	if set["account-id"] {
		c.NewRelic.AccountID = accountID
	}
	if set["out"] {
		c.OutDir = out
	}
	if c.OutDir == "" {
		c.OutDir = defaultOutDir
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func cmdDiscover(args []string, env *Env) int {
	fs := newFlagSet("discover", env)
	cfgPath := fs.String("config", "", "YAML config file (optional; flags override it)")
	region := fs.String("region", "", "New Relic region: US or EU (default US)")
	accountID := fs.Int64("account-id", 0, "New Relic account id")
	out := fs.String("out", "", "output directory for snapshots (default \""+defaultOutDir+"\")")
	verbose := fs.Bool("verbose", false, "print progress details (never the API key)")
	if code, done := parse(fs, args); done {
		return code
	}
	cfg, err := loadConfig(fs, *cfgPath, *region, *out, *accountID)
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate discover: %v\n", err)
		return exitUsage
	}

	keyEnv := cfg.NewRelic.UserKeyEnv
	if !envNameRe.MatchString(keyEnv) {
		fmt.Fprintln(env.Stderr, "migrate discover: newrelic.userKeyEnv must be the NAME of an environment variable, not the key itself")
		return exitUsage
	}
	key, err := envProvider{name: keyEnv, getenv: env.Getenv}.Get()
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate discover: %v\n", err)
		return exitRuntime
	}
	// Defence in depth: whatever ends up in a message, the key is masked.
	redact := func(s string) string {
		if k := key.Reveal(); k != "" {
			s = strings.ReplaceAll(s, k, maskedKey)
		}
		return s
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintln(env.Stderr, redact("migrate discover: "+fmt.Sprintf(format, a...)))
		return exitRuntime
	}

	client, err := newrelic.New(cfg.NewRelic.Region, key)
	if err != nil {
		return fail("%v", err)
	}
	client.HTTP = env.HTTP
	client.Now = env.now
	client.Logf = func(format string, a ...any) {
		fmt.Fprintln(env.Stderr, redact("warning: "+fmt.Sprintf(format, a...)))
	}

	dir, err := newSnapshotDir(cfg.OutDir, env)
	if err != nil {
		return fail("%v", err)
	}
	if *verbose {
		fmt.Fprintf(env.Stdout, "region %s, account %d, API key from %s\n", cfg.NewRelic.Region, cfg.NewRelic.AccountID, keyEnv)
		fmt.Fprintf(env.Stdout, "snapshot directory %s\n", dir)
	}
	w, err := snapshot.NewWriter(dir, "newrelic", cfg.NewRelic.Region, cfg.NewRelic.AccountID, env.now())
	if err != nil {
		return fail("%v", err)
	}
	inv, err := newrelic.Discover(env.ctx(), client, cfg.NewRelic.AccountID, w)
	if err != nil {
		return fail("discovery failed: %v (partial capture left in %s without manifest.json)", err, dir)
	}
	if err := w.WriteInventory(inv); err != nil {
		return fail("%v", err)
	}
	if err := w.Finalize(); err != nil {
		return fail("%v", err)
	}
	reportPath := filepath.Join(dir, reportFile)
	if err := writeReport(inv, reportPath); err != nil {
		return fail("%v", err)
	}

	fmt.Fprintln(env.Stdout, report.Summary(inv))
	fmt.Fprintf(env.Stdout, "snapshot: %s\n", dir)
	fmt.Fprintf(env.Stdout, "report:   %s\n", reportPath)
	return exitOK
}

// newSnapshotDir returns a fresh <out>/<UTC timestamp> path that does not
// exist yet (a numeric suffix resolves a same-second collision).
func newSnapshotDir(outDir string, env *Env) (string, error) {
	stamp := env.now().UTC().Format("20060102T150405Z")
	for i := 0; i < 1000; i++ {
		name := stamp
		if i > 0 {
			name = fmt.Sprintf("%s-%d", stamp, i+1)
		}
		dir := filepath.Join(outDir, name)
		_, err := os.Stat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return dir, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free snapshot directory under %s", outDir)
}

func writeReport(inv *model.Inventory, path string) error {
	var buf bytes.Buffer
	if err := report.Render(inv, &buf); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, buf.Bytes(), 0o644)
}

func cmdReport(args []string, env *Env) int {
	fs := newFlagSet("report", env)
	snap := fs.String("snapshot", "", "snapshot directory written by discover (required)")
	out := fs.String("out", "", "report file to write (default <snapshot>/"+reportFile+")")
	if code, done := parse(fs, args); done {
		return code
	}
	if *snap == "" {
		fmt.Fprintln(env.Stderr, "migrate report: --snapshot is required")
		return exitUsage
	}
	s, err := snapshot.Read(*snap)
	if err != nil {
		fmt.Fprintf(env.Stderr, "migrate report: %v\n", err)
		return exitRuntime
	}
	if err := s.Verify(); err != nil {
		fmt.Fprintf(env.Stderr, "migrate report: %v\n", err)
		return exitRuntime
	}
	path := *out
	if path == "" {
		path = filepath.Join(*snap, reportFile)
	}
	if err := writeReport(s.Inventory, path); err != nil {
		fmt.Fprintf(env.Stderr, "migrate report: %v\n", err)
		return exitRuntime
	}
	fmt.Fprintln(env.Stdout, report.Summary(s.Inventory))
	fmt.Fprintf(env.Stdout, "report:   %s\n", path)
	return exitOK
}
