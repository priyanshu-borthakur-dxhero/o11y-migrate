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

func TestInfraCatalogAttributes(t *testing.T) {
	c := MustDefault()
	metrics := map[string]map[string]string{
		"SystemSample": {
			"cpuUserPercent": "system.cpu.user", "cpuSystemPercent": "system.cpu.system",
			"cpuIOWaitPercent": "system.cpu.iowait", "cpuStealPercent": "system.cpu.stolen",
			"loadAverageOneMinute": "system.load.1", "loadAverageFiveMinute": "system.load.5",
			"loadAverageFifteenMinute": "system.load.15",
			"memoryTotalBytes":         "system.mem.total",
		},
		"NetworkSample": {
			"receivePacketsPerSecond": "system.net.packets_in.count", "transmitPacketsPerSecond": "system.net.packets_out.count",
			"receiveErrorsPerSecond": "system.net.packets_in.error", "transmitErrorsPerSecond": "system.net.packets_out.error",
		},
		"StorageSample": {"diskTotalBytes": "system.disk.total", "diskUsedBytes": "system.disk.used"},
	}
	for ev, attrs := range metrics {
		for name, metric := range attrs {
			a, ok := c.Events[ev].Attribute(name)
			if !ok || a.Metric != metric {
				t.Errorf("%s.%s = %+v, want metric %s", ev, name, a, metric)
			}
		}
	}
	// memoryUsedBytes is total - usable (New Relic excludes page cache; system.mem.used includes it on Linux)
	mu, _ := c.Events["SystemSample"].Attribute("memoryUsedBytes")
	ops := mu.Operands()
	if mu.Metric != "" || mu.Expr != "{total} - {usable}" || len(ops) != 2 ||
		ops[0] != (Operand{"total", "system.mem.total"}) || ops[1] != (Operand{"usable", "system.mem.usable"}) {
		t.Errorf("memoryUsedBytes = %+v (operands %v), want system.mem.total - system.mem.usable", mu, ops)
	}
	for _, name := range []string{"memoryUsedBytes", "memoryTotalBytes"} {
		if a, _ := c.Events["SystemSample"].Attribute(name); a.Unit != "bytes" || a.Scaled() {
			t.Errorf("%s: unit %q scaled=%v, want unscaled bytes", name, a.Unit, a.Scaled())
		}
	}
	for _, name := range []string{"diskTotalBytes", "diskUsedBytes"} {
		if a, _ := c.Events["StorageSample"].Attribute(name); a.Unit != "bytes" || a.Scaled() {
			t.Errorf("%s: unit %q scaled=%v, want unscaled bytes", name, a.Unit, a.Scaled())
		}
	}
	for ev, name := range map[string]string{"NetworkSample": "interfaceName", "StorageSample": "device"} {
		if a, ok := c.Events[ev].Attribute(name); !ok || a.Tag != "device" {
			t.Errorf("%s.%s = %+v, want tag device", ev, name, a)
		}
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

// A multi-metric attribute is validated at load time.
func TestMultiMetricValidation(t *testing.T) {
	doc := func(attr string) string {
		return "version: 1\ndefaults: {team: x, allowed_window_minutes: [1]}\nevents: {E: {kind: infra, attributes: {a: " + attr + "}}}\n"
	}
	ok := `{metrics: {total: m.total, usable: m.usable}, expr: "{total} - {usable}"}`
	if c, err := Load(strings.NewReader(doc(ok))); err != nil {
		t.Fatalf("valid multi-metric attribute rejected: %v", err)
	} else if ops := c.Events["E"].Attributes["a"].Operands(); len(ops) != 2 || ops[0].Name != "total" || ops[1].Metric != "m.usable" {
		t.Errorf("operands = %v", ops)
	}
	// operands follow the order of the expr, not of the map
	c, _ := Load(strings.NewReader(doc(`{metrics: {a: m.a, b: m.b}, expr: "{b} - {a}"}`)))
	if ops := c.Events["E"].Attributes["a"].Operands(); ops[0].Name != "b" {
		t.Errorf("operands = %v, want expr order", ops)
	}
	bad := map[string]struct{ attr, want string }{
		"metric and metrics":   {`{metric: m.x, metrics: {a: m.a}, expr: "{a}"}`, "mutually exclusive"},
		"tag and metrics":      {`{tag: t, metrics: {a: m.a}, expr: "{a}"}`, "cannot also have a tag"},
		"no expr":              {`{metrics: {a: m.a, b: m.b}}`, "needs an expr"},
		"unknown name":         {`{metrics: {a: m.a}, expr: "{a} - {b}"}`, "{b}"},
		"unused metric":        {`{metrics: {a: m.a, b: m.b}, expr: "{a}"}`, "not used"},
		"{m} with metrics":     {`{metrics: {a: m.a}, expr: "{a} - {m}"}`, "{m} cannot be used"},
		"metrics named m":      {`{metrics: {m: m.a}, expr: "{m}"}`, "reserved"},
		"bad name":             {`{metrics: {"a b": m.a}, expr: "{a b}"}`, "not an identifier"},
		"empty metric":         {`{metrics: {a: ""}, expr: "{a}"}`, "no metric name"},
		"decreasing":           {`{metrics: {a: m.a, b: m.b}, expr: "{a} - {b}", decreasing: true}`, "decreasing is not supported"},
		"named expr, 1 metric": {`{metric: m.x, expr: "{a} - 1"}`, "needs a metrics map"},
		"expr without {m}":     {`{metric: m.x, expr: "100 - x"}`, "must contain {m}"},
	}
	for name, tc := range bad {
		_, err := Load(strings.NewReader(doc(tc.attr)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
	// an override can add one: maps merge key by key
	override := "events:\n  SystemSample:\n    attributes:\n      swapUsedBytes: {metrics: {t: system.swap.total, f: system.swap.free}, expr: \"{t} - {f}\", unit: bytes}\n"
	if _, err := LoadWithOverride(strings.NewReader(override)); err != nil {
		t.Errorf("override with metrics: %v", err)
	}
}

func TestDecreasingAndWarnAttributes(t *testing.T) {
	c := MustDefault()
	sys, _ := c.Event("SystemSample")
	for _, n := range []string{"cpuPercent", "memoryUsedPercent"} {
		if a, _ := sys.Attribute(n); a == nil || !a.Decreasing || a.Expr == "" {
			t.Errorf("SystemSample.%s should be a decreasing expr: %+v", n, a)
		}
	}
	// increasing transforms must not be flagged
	for _, n := range []string{"diskUsedPercent", "cpuUserPercent", "memoryUsedBytes"} {
		if a, _ := sys.Attribute(n); a == nil || a.Decreasing {
			t.Errorf("SystemSample.%s must not be decreasing: %+v", n, a)
		}
	}
	st, _ := c.Event("StorageSample")
	if a, _ := st.Attribute("mountPoint"); a == nil || !strings.Contains(a.Warn, "use_mount: true") {
		t.Errorf("StorageSample.mountPoint should carry the Linux device warning: %+v", a)
	}
}
