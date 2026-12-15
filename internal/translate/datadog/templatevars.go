package datadog

import (
	"regexp"
	"strings"
)

var (
	nrTagVar  = regexp.MustCompile(`\{\{\s*tags\.([A-Za-z0-9_.\-]+)\s*\}\}`)
	groupByRe = regexp.MustCompile(` by \{([^}]*)\}`)
)

// templateVars rewrites New Relic description variables ({{tags.X}}) to Datadog
// message variables ({{X.name}}). Datadog defines {{X.name}} only when the monitor
// is grouped by X, so for any other X the variable is removed and a warning says so.
func (b *builder) templateVars(s string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	keys := map[string]bool{}
	if m := groupByRe.FindStringSubmatch(b.res.Monitor.Query); m != nil {
		for _, k := range strings.Split(m[1], ",") {
			keys[strings.TrimSpace(k)] = true
		}
	}
	return nrTagVar.ReplaceAllStringFunc(s, func(v string) string {
		name := nrTagVar.FindStringSubmatch(v)[1]
		if keys[name] {
			return "{{" + name + ".name}}"
		}
		b.warn("description variable {{tags.%s}} was removed: Datadog only defines {{%s.name}} when the monitor is grouped by %s", name, name, name)
		return ""
	})
}
