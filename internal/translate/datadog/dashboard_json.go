package datadog

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Definition returns the Datadog dashboard JSON document (the body of
// datadog_dashboard_json.dashboard) of one page as a map. encoding/json writes
// map keys in sorted order and the widget order is the page order, so the
// rendered text is deterministic: a re-run of the same input gives a byte-
// identical document and therefore no Terraform diff.
func (p PageResult) Definition() map[string]any {
	widgets := make([]any, 0, len(p.Widgets))
	for _, w := range p.Widgets {
		widgets = append(widgets, map[string]any{
			"id":         w.DDID,
			"definition": w.Definition,
			"layout":     map[string]any{"x": w.Layout.X, "y": w.Layout.Y, "width": w.Layout.Width, "height": w.Layout.Height},
		})
	}
	doc := map[string]any{
		"title":       p.Title,
		"description": p.Description,
		"layout_type": "ordered",
		"reflow_type": "fixed",
		"tags":        p.Tags,
		"widgets":     widgets,
	}
	if len(p.Variables) > 0 {
		var tvs []any
		for _, v := range p.Variables {
			if v.Variable == nil {
				continue
			}
			m := map[string]any{"name": v.Variable.Name, "prefix": v.Variable.Prefix}
			if len(v.Variable.Defaults) > 0 {
				m["defaults"] = v.Variable.Defaults
			}
			if len(v.Variable.AvailableValues) > 0 {
				m["available_values"] = v.Variable.AvailableValues
			}
			tvs = append(tvs, m)
		}
		if len(tvs) > 0 {
			doc["template_variables"] = tvs
		}
	}
	return doc
}

// JSON renders the dashboard document with two-space indentation and without
// HTML escaping (queries contain < > &).
func (p PageResult) JSON() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p.Definition()); err != nil {
		return nil, fmt.Errorf("dashboard %q: %w", p.Title, err)
	}
	return buf.Bytes(), nil
}
