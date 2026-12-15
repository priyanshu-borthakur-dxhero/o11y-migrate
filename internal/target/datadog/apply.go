package datadog

// Support for `migrate apply`: running the Terraform CLI in a directory written
// by `migrate generate`, keeping Datadog credentials out of every log, and
// reading the dashboard ids and URLs back from `terraform output -json`.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

// Runner runs one Terraform command. It exists so tests can fake Terraform.
// dir is the working directory, args are the arguments after the binary name.
// The real implementation passes the process environment through, so the
// provider finds DD_API_KEY and DD_APP_KEY itself.
type Runner interface {
	Run(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) error
}

// ExecRunner runs the real terraform binary.
type ExecRunner struct{ Binary string }

// NewExecRunner resolves bin (a path, or a name looked up on PATH) and returns
// a runner for it. An empty bin means "terraform".
func NewExecRunner(bin string) (*ExecRunner, error) {
	if bin == "" {
		bin = "terraform"
	}
	p, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("terraform binary %q not found (install Terraform or pass --terraform <path>): %w", bin, err)
	}
	return &ExecRunner{Binary: p}, nil
}

// Run implements Runner.
func (r *ExecRunner) Run(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, r.Binary, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TF_IN_AUTOMATION=1")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		name := "terraform"
		if len(args) > 0 {
			name += " " + args[0]
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("%s failed (exit %d)", name, ee.ExitCode())
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// RedactWriter is a line-buffered writer that replaces every secret value with
// "***" before handing each complete line to dst. A secret can therefore not
// be split across two writes and slip through. Call Flush at the end.
type RedactWriter struct {
	dst     io.Writer
	secrets []string
	buf     []byte
	mask    string
}

// NewRedactWriter returns a RedactWriter. Empty secrets are ignored.
func NewRedactWriter(dst io.Writer, mask string, secrets ...string) *RedactWriter {
	w := &RedactWriter{dst: dst, mask: mask}
	for _, s := range secrets {
		if s != "" {
			w.secrets = append(w.secrets, s)
		}
	}
	// Longest first, so a secret that contains another is masked whole.
	sort.Slice(w.secrets, func(i, j int) bool { return len(w.secrets[i]) > len(w.secrets[j]) })
	return w
}

// Redact masks the secrets in s.
func (w *RedactWriter) Redact(s string) string {
	for _, k := range w.secrets {
		s = strings.ReplaceAll(s, k, w.mask)
	}
	return s
}

// Write implements io.Writer. It always reports len(p) written.
func (w *RedactWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(w.buf[:i+1])
		w.buf = w.buf[i+1:]
		if _, err := io.WriteString(w.dst, w.Redact(line)); err != nil {
			return len(p), err
		}
	}
}

// Flush writes a last partial line, if any.
func (w *RedactWriter) Flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	line := string(w.buf)
	w.buf = nil
	_, err := io.WriteString(w.dst, w.Redact(line))
	return err
}

// Published is one dashboard created (or already managed) by Terraform.
type Published struct {
	Title string `json:"title"`
	ID    string `json:"id"`
	URL   string `json:"url"`
	Key   string `json:"key"`             // Terraform resource name
	NRKey string `json:"nrKey,omitempty"` // "<New Relic dashboard guid>#<page guid>"
}

// ParseDashboardOutputs reads the "dashboards" output from the JSON of
// `terraform output -json`. appURL is the Datadog web app base (see AppURL):
// the provider exports a URL path, which is joined onto it. It returns nil,
// nil when the output does not exist or is empty.
func ParseDashboardOutputs(data []byte, appURL string) ([]Published, error) {
	var outs map[string]struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &outs); err != nil {
		return nil, fmt.Errorf("terraform output: %w", err)
	}
	raw, ok := outs["dashboards"]
	if !ok || len(raw.Value) == 0 || string(raw.Value) == "null" {
		return nil, nil
	}
	var m map[string]struct {
		ID    string `json:"id"`
		URL   string `json:"url"`
		Title string `json:"title"`
		NRKey string `json:"nr_key"`
	}
	if err := json.Unmarshal(raw.Value, &m); err != nil {
		return nil, fmt.Errorf("terraform output \"dashboards\": %w", err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	base := strings.TrimRight(appURL, "/")
	out := make([]Published, 0, len(keys))
	for _, k := range keys {
		e := m[k]
		if e.ID == "" {
			return nil, fmt.Errorf("terraform output \"dashboards\": %q has no id", k)
		}
		u := e.URL
		switch {
		case strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://"):
		case strings.HasPrefix(u, "/"):
			u = base + u
		default:
			u = base + "/dashboard/" + e.ID
		}
		out = append(out, Published{Title: e.Title, ID: e.ID, URL: u, Key: k, NRKey: e.NRKey})
	}
	return out, nil
}

// siteRe accepts a host name such as datadoghq.com or us3.datadoghq.com.
var siteRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// NormalizeSite turns "datadoghq.eu", "api.datadoghq.eu", "https://app.datadoghq.eu/"
// and similar into the bare site, here "datadoghq.eu". An empty input gives
// "datadoghq.com".
func NormalizeSite(site string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(site))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.Trim(s, "/")
	if s == "" {
		return "datadoghq.com", nil
	}
	for _, p := range []string{"api.", "app."} {
		s = strings.TrimPrefix(s, p)
	}
	if !siteRe.MatchString(s) {
		return "", fmt.Errorf("bad Datadog site %q (want for example datadoghq.com, datadoghq.eu or us3.datadoghq.com)", site)
	}
	return s, nil
}

// APIURL is the provider api_url for a normalized site.
func APIURL(site string) string { return "https://api." + site + "/" }

// AppURL is the base URL of the Datadog web app for a normalized site. The
// main sites use the app. prefix; regional sites (us3., us5., ap1., ...) are
// their own app host.
func AppURL(site string) string {
	switch site {
	case "datadoghq.com", "datadoghq.eu", "ddog-gov.com":
		return "https://app." + site
	}
	return "https://" + site
}

// PlanSummary returns the line of terraform plan output that tells what will
// change ("Plan: 1 to add, ..." or "No changes. ..."), or "" when none is found.
func PlanSummary(output string) string {
	for _, l := range strings.Split(output, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "│"))
		if strings.HasPrefix(t, "Plan:") || strings.HasPrefix(t, "No changes.") {
			return t
		}
	}
	return ""
}
