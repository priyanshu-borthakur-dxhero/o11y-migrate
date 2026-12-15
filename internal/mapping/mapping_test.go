package mapping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultLoads(t *testing.T) {
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []string{"Transaction", "TransactionError", "Span", "SystemSample", "StorageSample", "Log", "PageView", "JavaScriptError", "AjaxRequest"} {
		if _, ok := c.Event(ev); !ok {
			t.Errorf("default catalog lacks event %s", ev)
		}
	}
	for _, fn := range []string{"count", "average", "sum", "max", "min", "percentile", "uniqueCount", "rate", "apdex", "filter", "percentage"} {
		if _, ok := c.Aggregation(fn); !ok {
			t.Errorf("default catalog lacks aggregation %s", fn)
		}
	}
	// extends resolved
	te, _ := c.Event("TransactionError")
	if te.CountMetric != "trace.{op}.hits" || !te.ErrorsOnly {
		t.Errorf("TransactionError not resolved: %+v", te)
	}
	if a, ok := te.Attribute("appName"); !ok || a.Tag != "service" {
		t.Errorf("TransactionError.appName not inherited: %+v", a)
	}
	if got := MetricName("trace.{op}.hits", c.Operation("api-gateway")); got != "trace.servlet.request.hits" {
		t.Errorf("metric name = %s", got)
	}
	if c.Operation("unknown-svc") != "servlet.request" {
		t.Errorf("fallback operation wrong")
	}
	// case-insensitive lookups
	if _, ok := c.Event("transaction"); !ok {
		t.Error("case-insensitive event lookup failed")
	}
	disk, _ := c.Events["StorageSample"].Attribute("diskUsedPercent")
	if disk.ToDD(95) != 0.95 {
		t.Errorf("disk scale: %v", disk.ToDD(95))
	}
}

func TestStrictDecodeRejectsUnknownKeys(t *testing.T) {
	_, err := Load(strings.NewReader("version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nbogus: 1\n"))
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("want unknown key error, got %v", err)
	}
	_, err = LoadWithOverride(strings.NewReader("events:\n  Transaction:\n    atributes: {}\n"))
	if err == nil || !strings.Contains(err.Error(), "atributes") {
		t.Fatalf("typo in override must fail, got %v", err)
	}
}

func TestOverrideMerges(t *testing.T) {
	over := `
apm:
  services:
    checkout: {operation: http.server.request}
defaults:
  team: platform
events:
  Transaction:
    attributes:
      customerTier: {tag: customer_tier}
  MyCustom:
    kind: logs
    attributes:
      foo: {tag: "@foo"}
aggregations:
  latest: {form: simple, space: avg, time: avg}
`
	c, err := LoadWithOverride(strings.NewReader(over))
	if err != nil {
		t.Fatal(err)
	}
	if c.Operation("checkout") != "http.server.request" || c.Operation("api-gateway") != "servlet.request" {
		t.Error("services did not merge")
	}
	if c.Defaults.Team != "platform" || !c.Defaults.IncludeTags {
		t.Errorf("defaults merge wrong: %+v", c.Defaults)
	}
	tr, _ := c.Event("Transaction")
	if _, ok := tr.Attribute("customerTier"); !ok {
		t.Error("new attribute missing")
	}
	if a, ok := tr.Attribute("appName"); !ok || a.Tag != "service" {
		t.Error("existing attribute lost in merge")
	}
	if _, ok := c.Event("MyCustom"); !ok {
		t.Error("new event missing")
	}
	if c.Aggregations["latest"].Form != FormSimple {
		t.Error("aggregation override not applied")
	}
	// bool can be overridden to false
	c2, err := LoadWithOverride(strings.NewReader("defaults:\n  include_tags: false\n"))
	if err != nil || c2.Defaults.IncludeTags {
		t.Errorf("false override lost: %v %+v", err, c2.Defaults)
	}
}

func TestOverrideFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "o.yaml")
	if err := os.WriteFile(p, []byte("apm: {default_operation: web.request}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFileWithOverride(p)
	if err != nil || c.Operation("x") != "web.request" {
		t.Fatalf("%v", err)
	}
	if _, err := LoadFileWithOverride(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Error("missing file must error")
	}
	if c, err := LoadFileWithOverride(""); err != nil || c == nil {
		t.Error("empty path returns default")
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]string{
		"bad version":                "version: 2\n",
		"bad kind":                   "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {E: {kind: nope}}\n",
		"extends cycle":              "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {A: {kind: logs, extends: B}, B: {kind: logs, extends: A}}\n",
		"extends unknown":            "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {A: {kind: logs, extends: Z}}\n",
		"apm no count":               "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {A: {kind: apm}}\n",
		"bad form":                   "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\naggregations: {foo: {form: weird}}\n",
		"unsupported without reason": "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\naggregations: {foo: {form: unsupported}}\n",
		"mul and div":                "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {A: {kind: logs, attributes: {a: {multiply: 2, divide: 2}}}}\n",
		"no team":                    "version: 1\ndefaults: {allowed_window_minutes: [1]}\n",
	}
	for name, doc := range cases {
		if _, err := Load(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
