package datadog

import (
	"fmt"
	"regexp"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
)

// Template variables.
//
// A New Relic variable is a named placeholder in NRQL ({{app}}). A Datadog
// template variable is a tag filter: it has a tag prefix (service) and expands
// in a query to "<prefix>:<value>" wherever the query writes $name. So a
// variable is translated by finding the tag it filters:
//
//   - NRQL-backed variables (SELECT uniques(appName) FROM Transaction): the tag
//     is the catalog tag of the selected attribute (appName -> service); the
//     values then come from the tag, with no available_values;
//   - enum variables: the tag is the catalog tag of the attribute the widgets
//     compare the variable with; available_values are the enum options;
//   - string (free text) variables and variables with no determinable tag are
//     manual: Datadog template variables cannot hold free text.

// varUse is one place a variable is compared with an attribute.
type varUse struct {
	Event string
	Attr  string
}

// collectVarUses parses every NRQL query of the dashboard and records, per
// variable, the (event, attribute) pairs it is compared with.
func collectVarUses(d model.Dashboard) map[string][]varUse {
	uses := map[string][]varUse{}
	for _, p := range d.Pages {
		for _, w := range p.Widgets {
			for _, qs := range w.Queries {
				q, err := nrql.Parse(qs.NRQL)
				if err != nil || len(q.From) != 1 {
					continue
				}
				walkWhere(q.Where, func(e nrql.Expr) {
					var id *nrql.Ident
					var vals []nrql.Expr
					switch x := e.(type) {
					case *nrql.Comparison:
						id, _ = x.Left.(*nrql.Ident)
						vals = []nrql.Expr{x.Right}
					case *nrql.In:
						id, _ = x.X.(*nrql.Ident)
						vals = x.Values
					}
					if id == nil {
						return
					}
					for _, v := range vals {
						if vv, ok := v.(*nrql.Variable); ok {
							uses[vv.Name] = append(uses[vv.Name], varUse{Event: q.From[0], Attr: id.Name})
						}
					}
				})
			}
		}
	}
	return uses
}

func walkWhere(e nrql.Expr, f func(nrql.Expr)) {
	switch x := e.(type) {
	case nil:
		return
	case *nrql.Logical:
		for _, o := range x.Operands {
			walkWhere(o, f)
		}
	case *nrql.Not:
		walkWhere(x.X, f)
	default:
		f(e)
	}
}

var varNameRe = regexp.MustCompile(`[^A-Za-z0-9_]`)

// tagOf resolves an attribute of an event to the Datadog tag or facet used to
// filter by it; ok is false when the catalog does not know it.
func tagOf(cat *mapping.Catalog, event, attr string) (string, bool) {
	ev, ok := cat.Event(event)
	if !ok {
		return "", false
	}
	a, ok := ev.Attribute(attr)
	if !ok || a.Unsupported != "" {
		return "", false
	}
	if a.Tag != "" {
		return a.Tag, true
	}
	if ev.Kind == mapping.KindLogs || ev.Kind == mapping.KindRUM {
		return a.Metric, a.Metric != ""
	}
	return "", false
}

func translateVariable(v model.Variable, uses []varUse, cat *mapping.Catalog) VariableResult {
	r := VariableResult{Name: v.Name, Title: v.Title, Type: v.Type, Status: StatusAuto, Reasons: []string{}, Source: v}
	b := &builder{cat: cat}
	b.res = Result{Reasons: r.Reasons}
	finish := func() VariableResult {
		r.Reasons = b.res.Reasons
		switch {
		case b.res.Status == StatusManual:
			r.Status = StatusManual
			r.Variable = nil
		case b.warned:
			r.Status = StatusAutoWarn
		}
		return r
	}
	b.res.Status = StatusAuto

	typ := strings.ToUpper(strings.TrimSpace(v.Type))
	name := varNameRe.ReplaceAllString(v.Name, "_")
	if name == "" {
		b.manual("variable has no usable name")
		return finish()
	}
	if name != v.Name {
		b.note("variable name %q contains characters Datadog does not allow in template variable names; renamed to %q (queries are rewritten)", v.Name, name)
	}
	tv := &TemplateVariable{Name: name, Defaults: append([]string(nil), v.Default...)}

	// Tag from usage: the first (event, attribute) the variable is compared with.
	usedTag, usedAttr := "", ""
	var usedTags []string
	for _, u := range uses {
		if t, ok := tagOf(cat, u.Event, u.Attr); ok {
			if usedTag == "" {
				usedTag = t
			}
			dup := false
			for _, x := range usedTags {
				dup = dup || x == t
			}
			if !dup {
				usedTags = append(usedTags, t)
			}
		}
		if usedAttr == "" {
			usedAttr = u.Attr
		}
	}
	if len(usedTags) > 1 {
		b.warn("variable is compared with attributes that map to different Datadog tags (%s); template variable uses %q and the other widgets use the .value form", strings.Join(usedTags, ", "), usedTag)
	}

	switch typ {
	case "NRQL":
		tag := ""
		if q, err := nrql.Parse(v.NRQL); err == nil && len(q.From) == 1 && len(q.Select) == 1 {
			if c, ok := q.Select[0].Expr.(*nrql.Call); ok && len(c.Args) >= 1 {
				if id, ok := c.Args[0].(*nrql.Ident); ok {
					if t, ok := tagOf(cat, q.From[0], id.Name); ok {
						tag = t
					} else {
						b.warn("attribute %q of %s is not in the mapping catalog; the variable's tag is guessed from its use", id.Name, q.From[0])
					}
				}
			}
			if q.Where != nil {
				b.note("the variable's NRQL filter (%s) is not carried over: Datadog lists every value of the tag", nrql.ExprString(q.Where))
			}
		} else if err != nil {
			b.warn("the variable's NRQL does not parse (%v); the tag is taken from its use", err)
		}
		if tag == "" {
			tag = usedTag
		}
		if tag == "" && usedAttr != "" {
			tag = usedAttr
			b.warn("no catalog tag for attribute %q; the template variable prefix is the attribute name, which only works if that tag exists in Datadog", usedAttr)
		}
		if tag == "" {
			b.manual("cannot tell which Datadog tag the NRQL variable selects (query: %s)", v.NRQL)
			return finish()
		}
		tv.Prefix = tag
		b.note("values come from the Datadog tag %q instead of the New Relic query (%s)", tag, strings.TrimSpace(v.NRQL))
	case "ENUM":
		tag := usedTag
		if tag == "" && usedAttr != "" {
			tag = usedAttr
			b.warn("no catalog tag for attribute %q; the template variable prefix is the attribute name, which only works if that tag exists in Datadog", usedAttr)
		}
		if tag == "" {
			b.manual("enum variable is not compared with any attribute, so its Datadog tag cannot be determined")
			return finish()
		}
		tv.Prefix = tag
		tv.AvailableValues = append([]string(nil), v.Options...)
	case "STRING":
		b.manual("free-text variables have no Datadog equivalent: template variables only offer tag values; replace the {{%s}} filters with a tag-based template variable by hand", v.Name)
		return finish()
	default:
		b.manual("variable type %q is not supported", v.Type)
		return finish()
	}

	if !v.MultiSelect {
		b.note("single-select variable: Datadog template variables always allow selecting several values")
	}
	if rs := strings.ToLower(v.ReplacementStrategy); rs != "" && rs != "string" && rs != "default" {
		b.warn("replacement strategy %q is not modelled; values are substituted as tag values", v.ReplacementStrategy)
	}
	if len(tv.Defaults) == 0 {
		tv.Defaults = nil
	}
	r.Variable = tv
	return finish()
}

// translateVariables translates every variable and returns the map used by the
// widgets: New Relic name -> template variable prefix.
func translateVariables(d model.Dashboard, cat *mapping.Catalog) ([]VariableResult, map[string]*VariableResult) {
	uses := collectVarUses(d)
	out := make([]VariableResult, 0, len(d.Variables))
	for _, v := range d.Variables {
		out = append(out, translateVariable(v, uses[v.Name], cat))
	}
	by := map[string]*VariableResult{}
	for i := range out {
		by[out[i].Source.Name] = &out[i]
	}
	return out, by
}

// varLabel is used in reasons.
func varLabel(name string) string { return fmt.Sprintf("{{%s}}", name) }
