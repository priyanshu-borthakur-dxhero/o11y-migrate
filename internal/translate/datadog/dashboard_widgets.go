package datadog

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
)

// DDSQLWidgetPlacementText says where dashboard DDSQL drafts go.
const DDSQLWidgetPlacementText = "Datadog UI: edit the dashboard, add a widget and choose a DDSQL data source (or save the query in the DDSQL editor and add it from a notebook/dashboard). " +
	"No public API or Terraform resource for DDSQL widgets was confirmed on 2026-12-10, so a human adds this draft by hand; the dashboard shows a note widget where it belongs."

// rawCfg is the part of a widget's rawConfiguration this tool reads.
type rawCfg struct {
	keys       map[string]json.RawMessage
	Text       string
	Thresholds []rawThreshold
	YAxisLeft  *struct {
		Zero *bool    `json:"zero"`
		Min  *float64 `json:"min"`
		Max  *float64 `json:"max"`
	}
	Legend *struct {
		Enabled *bool `json:"enabled"`
	}
	// IgnoreTimeRange is platformOptions.ignoreTimeRange: the widget keeps its own
	// SINCE instead of following the dashboard time picker.
	IgnoreTimeRange bool
}

type rawThreshold struct {
	AlertSeverity string  `json:"alertSeverity"`
	Value         float64 `json:"value"`
	ColumnName    string  `json:"columnName"`
}

func parseRaw(raw json.RawMessage) (rawCfg, []string) {
	var cfg rawCfg
	var notes []string
	if len(raw) == 0 || string(raw) == "null" {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg.keys); err != nil {
		return cfg, []string{PrefixNote + "rawConfiguration is not a JSON object and was ignored"}
	}
	var typed struct {
		Text       string          `json:"text"`
		Thresholds json.RawMessage `json:"thresholds"`
		YAxisLeft  *struct {
			Zero *bool    `json:"zero"`
			Min  *float64 `json:"min"`
			Max  *float64 `json:"max"`
		} `json:"yAxisLeft"`
		Legend *struct {
			Enabled *bool `json:"enabled"`
		} `json:"legend"`
		PlatformOptions *struct {
			IgnoreTimeRange bool `json:"ignoreTimeRange"`
		} `json:"platformOptions"`
	}
	_ = json.Unmarshal(raw, &typed)
	cfg.Text, cfg.YAxisLeft, cfg.Legend = typed.Text, typed.YAxisLeft, typed.Legend
	if typed.PlatformOptions != nil {
		cfg.IgnoreTimeRange = typed.PlatformOptions.IgnoreTimeRange
	}
	var lost bool
	cfg.Thresholds, lost = parseThresholds(typed.Thresholds)
	if lost {
		notes = append(notes, PrefixWarn+"rawConfiguration thresholds are not in the alertSeverity/value form and were not converted")
		delete(cfg.keys, "thresholds")
	}
	return cfg, notes
}

// parseThresholds reads rawConfiguration.thresholds. Billboards and tables use a
// list of {alertSeverity, value}. Line charts use an object
// {"isLabelVisible": bool, "thresholds": [...]} whose list is empty when the
// widget has no thresholds (the Terraform provider writes only isLabelVisible).
// lost is true only when real threshold entries exist that cannot be converted;
// an absent, null, empty or entry-less value means "no thresholds".
func parseThresholds(raw json.RawMessage) (th []rawThreshold, lost bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	switch raw[0] {
	case '[':
		if err := json.Unmarshal(raw, &th); err != nil {
			var generic []json.RawMessage
			if json.Unmarshal(raw, &generic) == nil && len(generic) == 0 {
				return nil, false
			}
			return nil, true
		}
		return th, false
	case '{':
		var obj struct {
			Thresholds json.RawMessage `json:"thresholds"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, true
		}
		var entries []json.RawMessage
		if len(obj.Thresholds) > 0 && string(obj.Thresholds) != "null" {
			if err := json.Unmarshal(obj.Thresholds, &entries); err != nil {
				return nil, true
			}
		}
		// The line-chart entries ({from, to, name, severity}) are not converted.
		return nil, len(entries) > 0
	}
	return nil, true
}

// handledRawKeys are the rawConfiguration keys this tool translates.
var handledRawKeys = map[string]bool{"nrqlQueries": true, "text": true, "thresholds": true, "yAxisLeft": true, "legend": true, "platformOptions": true}

func (cfg rawCfg) unhandled() []string {
	var out []string
	for _, k := range sortedKeys(cfg.keys) {
		if !handledRawKeys[k] && !isDefaultSetting(k, cfg.keys[k]) {
			out = append(out, k)
		}
	}
	return out
}

// isDefaultSetting reports whether a rawConfiguration value is the empty default
// the New Relic Terraform provider writes (null, "", {}, [], {"frequency": ""},
// facet {"showOtherSeries": false}) and so carries no setting.
func isDefaultSetting(key string, raw json.RawMessage) bool {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	if key == "facet" {
		if m, ok := v.(map[string]any); ok {
			if b, ok := m["showOtherSeries"].(bool); ok && !b {
				delete(m, "showOtherSeries")
			}
		}
	}
	return emptyValue(v)
}

// emptyValue is true for null, "", {}, [] and for objects or arrays that hold
// only such values.
func emptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case map[string]any:
		for _, e := range x {
			if !emptyValue(e) {
				return false
			}
		}
		return true
	case []any:
		for _, e := range x {
			if !emptyValue(e) {
				return false
			}
		}
		return true
	}
	return false
}

// widget translates one New Relic widget.
func (t *dashTranslator) widget(pi, wi int, w model.Widget) WidgetResult {
	res := WidgetResult{Page: pi, Index: wi, ID: w.ID, Title: w.Title, Visualization: w.Visualization, Source: w, Reasons: []string{}}
	for _, q := range w.Queries {
		res.NRQL = append(res.NRQL, q.NRQL)
	}
	var layoutNotes []string
	res.Layout, layoutNotes = layoutOf(w.Layout)

	c := newWctx(t.cat)
	c.varPrefix, c.varDD = t.prefix, t.ddName
	var def map[string]any
	var ddsql string
	if t.cat == nil {
		c.b.manual("no mapping catalog supplied")
	} else {
		def, ddsql = t.build(c, w)
	}
	reasons := make([]string, 0, len(c.b.res.Reasons)+len(layoutNotes))
	for _, r := range c.b.res.Reasons {
		reasons = append(reasons, widgetWording.Replace(c.restoreText(r)))
	}
	res.Reasons = append(reasons, layoutNotes...)
	res.Blockers = c.b.res.Blockers
	switch {
	case c.b.res.Status == StatusManual:
		res.Status = StatusManual
	case ddsql != "":
		res.Status = StatusAutoDDSQL
		res.DDSQL = ddsql
		res.DDSQLPlacement = DDSQLWidgetPlacementText
	case c.b.warned:
		res.Status = StatusAutoWarn
	default:
		res.Status = StatusAuto
	}
	if res.Placeholder() {
		def = placeholderNote(res)
	}
	if def == nil { // defensive: never emit an empty widget
		res.Status = StatusManual
		res.Reasons = append(res.Reasons, PrefixManual+"internal: no widget definition was produced")
		def = placeholderNote(res)
	}
	res.Definition = def
	return res
}

// widgetWording rewrites alert-path wording that does not fit a widget.
var widgetWording = strings.NewReplacer(
	"metric-monitor", "metric-query", "metric monitor", "metric query",
	"single-query monitor", "single query", "monitor query", "widget query",
	"this monitor", "this widget", "log/RUM monitors", "log/RUM widgets",
)

// placeholderNote is the markdown note that stands in for a widget a human must
// finish: nothing is dropped silently.
func placeholderNote(r WidgetResult) map[string]any {
	var why []string
	prefix := PrefixManual
	if r.Status == StatusAutoDDSQL {
		prefix = PrefixDDSQL
	}
	for _, x := range r.Reasons {
		if strings.HasPrefix(x, prefix) {
			why = append(why, strings.TrimPrefix(x, prefix))
		}
	}
	reason := strings.Join(why, "; ")
	if reason == "" {
		reason = "see the migration report"
	}
	var sb strings.Builder
	sb.WriteString("NOT MIGRATED: " + reason + "\n\n")
	fmt.Fprintf(&sb, "**%s** (%s, New Relic widget %s)\n", widgetTitleOrID(r.Source), r.Visualization, r.ID)
	for i, q := range r.NRQL {
		if i == 0 {
			sb.WriteString("\nOriginal NRQL:\n")
		}
		sb.WriteString("\n```\n" + strings.TrimSpace(q) + "\n```\n")
	}
	if r.DDSQL != "" {
		sb.WriteString("\nDDSQL draft (add by hand, see drafts/ in the Terraform output):\n\n```sql\n" + strings.TrimSpace(r.DDSQL) + "\n```\n")
	}
	return map[string]any{
		"type": "note", "content": sb.String(), "background_color": "yellow", "font_size": "14",
		"text_align": "left", "vertical_align": "top", "show_tick": false, "has_padding": true,
	}
}

func (t *dashTranslator) build(c *wctx, w model.Widget) (map[string]any, string) {
	b := c.b
	viz := strings.ToLower(strings.TrimSpace(w.Visualization))
	cfg, rawNotes := parseRaw(w.RawConfig)
	b.res.Reasons = append(b.res.Reasons, rawNotes...)
	for _, n := range rawNotes {
		if strings.HasPrefix(n, PrefixWarn) {
			b.warned = true
		}
	}
	var def map[string]any
	var ddsql string
	switch viz {
	case "viz.markdown":
		def = t.markdown(c, w, cfg)
	case "viz.json":
		b.block(BlockerVisualization, "viz.json")
		b.manual("JSON widgets show raw event attributes (SELECT *); Datadog has no JSON widget. Use the Log Explorer / a list widget on the event instead")
	case "viz.funnel":
		b.block(BlockerVisualization, "viz.funnel")
		b.manual("funnel() widgets need Datadog funnel steps defined as facet:value pairs on RUM or Product Analytics; the NRQL steps use WHERE conditions (LIKE) that cannot be converted automatically")
	case "viz.bullet":
		def, ddsql = t.approximate(c, w, "viz.billboard", cfg,
			"a bullet chart has no Datadog widget; it is shown as a single value (query_value) and the target bar is not drawn")
	case "viz.stacked-bar-percent":
		def, ddsql = t.approximate(c, w, "viz.stacked-bar", cfg,
			"a 100% stacked bar has no Datadog widget; it is shown as stacked bars with absolute values, not normalised to 100%")
	case "viz.scatter":
		b.block(BlockerVisualization, "viz.scatter")
		b.manual("visualization %s has no Datadog widget mapping", w.Visualization)
	case "viz.line", "viz.area", "viz.bar", "viz.stacked-bar", "viz.billboard", "viz.table", "viz.pie", "viz.histogram", "viz.heatmap", "viz.log-table", "logger.log-table-widget":
		def, ddsql = t.queryWidget(c, w, viz, cfg)
	default:
		b.block(BlockerVisualization, w.Visualization)
		b.manual("visualization %q has no Datadog widget mapping", w.Visualization)
	}
	if def != nil || ddsql != "" {
		if un := cfg.unhandled(); len(un) > 0 {
			b.note("rawConfiguration settings not carried over: %s", strings.Join(un, ", "))
		}
	}
	return def, ddsql
}

// approximate builds the closest Datadog widget for a New Relic visualization
// that has no equivalent: the widget is built as `as`, marked auto_warn, and its
// title says it is an approximation.
func (t *dashTranslator) approximate(c *wctx, w model.Widget, as string, cfg rawCfg, why string) (map[string]any, string) {
	def, ddsql := t.queryWidget(c, w, as, cfg)
	if def != nil {
		c.b.warn("%s (New Relic visualization %s)", why, w.Visualization)
		if title, ok := def["title"].(string); ok && !strings.HasSuffix(title, "(approximated)") {
			def["title"] = title + " (approximated)"
		}
	}
	return def, ddsql
}

func (t *dashTranslator) markdown(c *wctx, w model.Widget, cfg rawCfg) map[string]any {
	text := w.Markdown
	if text == "" {
		text = cfg.Text
	}
	if t := strings.TrimSpace(w.Title); t != "" && !strings.Contains(text, t) {
		text = "### " + t + "\n\n" + text
	}
	return map[string]any{
		"type": "note", "content": text, "background_color": "white", "font_size": "14",
		"text_align": "left", "vertical_align": "top", "show_tick": false, "has_padding": true,
	}
}

// ---- query widgets -----------------------------------------------------------

func (t *dashTranslator) queryWidget(c *wctx, w model.Widget, viz string, cfg rawCfg) (map[string]any, string) {
	b := c.b
	if len(w.Queries) == 0 {
		b.block(BlockerNoQuery, "")
		b.manual("the widget has no NRQL query")
		return nil, ""
	}
	var orig, sub []*nrql.Query
	for _, qs := range w.Queries {
		q, err := nrql.Parse(qs.NRQL)
		if err != nil {
			var u *nrql.UnsupportedError
			if errors.As(err, &u) {
				b.block(BlockerNRQLUnmodeled, u.Construct)
				b.manual("NRQL uses a construct this tool does not model (%s): %s", u.Construct, u.Reason)
			} else {
				b.block(BlockerNRQLParse, "")
				b.manual("NRQL does not parse: %v", err)
			}
			return nil, ""
		}
		for _, v := range variableRefs(qs.NRQL) {
			vr, ok := t.vars[v]
			switch {
			case !ok:
				b.block(BlockerVariable, "variable not defined on the dashboard")
				b.manual("the query uses variable %s, which is not defined on the dashboard", varLabel(v))
				return nil, ""
			case vr.Variable == nil:
				b.block(BlockerVariable, "variable of type "+vr.Source.Type+" could not be migrated")
				b.manual("the query uses variable %s, which could not be migrated (see the variable's reasons)", varLabel(v))
				return nil, ""
			}
		}
		orig = append(orig, q)
		sub = append(sub, c.substitute(q))
	}

	snap := len(b.res.Reasons)
	var assemble func() map[string]any
	var starts []int
	err := func() error {
		switch viz {
		case "viz.log-table", "logger.log-table-widget":
			a, err := c.logTable(sub[0])
			assemble = func() map[string]any { return a }
			return err
		case "viz.histogram", "viz.heatmap":
			a, err := c.histogram(sub[0], viz)
			assemble = func() map[string]any { return a() }
			return err
		}
		for i, q := range sub {
			s, err := c.compileSelects(q)
			if err != nil {
				return err
			}
			if i == 0 {
				starts = s
			}
		}
		assemble = func() map[string]any { return t.assemble(c, viz, orig, starts, cfg) }
		return nil
	}()
	if err != nil {
		return t.fallback(c, w, orig, err, snap)
	}
	def := assemble()
	if def == nil {
		return nil, ""
	}
	c.applyTime(def, orig, cfg.IgnoreTimeRange)
	if title := strings.TrimSpace(w.Title); title != "" {
		def["title"] = title
	}
	return def, ""
}

// fallback tries DDSQL after the standard path said why not.
func (t *dashTranslator) fallback(c *wctx, w model.Widget, orig []*nrql.Query, cerr error, snap int) (map[string]any, string) {
	b := c.b
	var cm *cannotMap
	if !errors.As(cerr, &cm) {
		b.manual("%s", c.restoreText(cerr.Error()))
		return nil, ""
	}
	blocker := cm
	why := c.restoreText(cm.why)
	b.res.Reasons = b.res.Reasons[:snap]
	b.warned = false
	var drafts []string
	for i, q := range orig {
		sql, err := c.ddsqlDraft(q, w.Queries[i].NRQL)
		if err != nil {
			b.blockErr(blocker)
			b.manual("no standard Datadog widget form (%s) and no DDSQL draft either (%v)", why, err)
			return nil, ""
		}
		header := []string{
			fmt.Sprintf("-- Draft generated by o11y-migrate from New Relic widget %s %q. Not validated against Datadog.", w.ID, w.Title),
			"-- NRQL: " + strings.ReplaceAll(w.Queries[i].NRQL, "\n", " "),
		}
		drafts = append(drafts, strings.Join(header, "\n")+"\n"+sql+"\n")
	}
	b.res.Reasons = append(b.res.Reasons, PrefixDDSQL+"no standard Datadog widget form ("+why+"); drafted as DDSQL")
	b.note("the DDSQL draft is not deployed by Terraform; the dashboard shows a note widget in its place")
	return nil, strings.Join(drafts, "\n")
}

// applyTime maps SINCE to the widget timeframe. In New Relic the dashboard time
// picker overrides a widget's SINCE (and UNTIL) unless the widget is set to
// ignore the picker (platformOptions.ignoreTimeRange). Datadog behaves the same
// way when the widget has no "time" of its own, so a "time" is written only for
// widgets that ignore the picker.
func (c *wctx) applyTime(def map[string]any, orig []*nrql.Query, ignorePicker bool) {
	var since, first *nrql.TimeSpec
	hasTime := false
	for _, q := range orig {
		if q.Until != nil || q.Since != nil {
			hasTime = true
		}
		if !ignorePicker {
			continue
		}
		if q.Until != nil {
			c.b.warn("UNTIL is not carried over: the widget follows the dashboard timeframe's end")
		}
		if q.Since == nil {
			continue
		}
		if since == nil {
			since, first = q.Since, q.Since
		} else if !sameSpec(first, q.Since) {
			c.b.warn("the widget's queries have different SINCE clauses; the first one is used for the whole widget")
		}
	}
	if !ignorePicker {
		if hasTime {
			c.b.note("SINCE/UNTIL are not carried over: in New Relic the dashboard time picker overrides them, and the Datadog widget follows the dashboard time picker too")
		}
		return
	}
	if since == nil {
		return
	}
	if span, ok := liveSpan(since); ok {
		def["time"] = span
		c.b.note("the widget ignores the New Relic time picker, so SINCE sets its own Datadog timeframe (last %v %v)", span["value"], span["unit"])
		return
	}
	c.b.warn("SINCE %s cannot be written as a Datadog live span; the widget follows the dashboard timeframe", specLabel(since))
}

func sameSpec(a, b *nrql.TimeSpec) bool {
	sa, oka := agoSeconds(a)
	sb, okb := agoSeconds(b)
	if oka && okb {
		return sa == sb
	}
	return specLabel(a) == specLabel(b)
}

func specLabel(ts *nrql.TimeSpec) string {
	if ts == nil {
		return ""
	}
	switch ts.Kind {
	case nrql.TimeAgo:
		var parts []string
		for _, d := range ts.Ago {
			parts = append(parts, fmtNum(d.Value)+" "+d.Unit+plural(d.Value))
		}
		return strings.Join(parts, " ") + " ago"
	case nrql.TimeNamed:
		return ts.Name
	}
	return ts.Text
}

func plural(v float64) string {
	if v == 1 {
		return ""
	}
	return "s"
}

// ---- assembly ----------------------------------------------------------------

func (t *dashTranslator) assemble(c *wctx, viz string, orig []*nrql.Query, starts []int, cfg rawCfg) map[string]any {
	q0 := orig[0]
	facet := len(q0.Facet) > 0
	multi := len(c.series) > 1
	switch viz {
	case "viz.line":
		return c.timeseries("line", orig, cfg)
	case "viz.area":
		return c.timeseries("area", orig, cfg)
	case "viz.stacked-bar":
		return c.timeseries("bars", orig, cfg)
	case "viz.bar":
		if q0.Timeseries != nil {
			return c.timeseries("bars", orig, cfg)
		}
		switch {
		case facet:
			c.b.note("a New Relic bar chart of facet values is a Datadog toplist")
			return c.scalar("toplist", orig, starts, cfg)
		case multi:
			c.b.warn("a bar chart of several values is shown as a table")
			return c.scalar("query_table", orig, starts, cfg)
		}
		c.b.note("a New Relic bar chart of one value is shown as a query value")
		return c.scalar("query_value", orig, starts, cfg)
	case "viz.billboard":
		switch {
		case facet:
			c.b.warn("a billboard with FACET shows one value per facet; Datadog query values show one number, so a toplist is used")
			return c.scalar("toplist", orig, starts, cfg)
		case multi:
			c.b.warn("a billboard with %d values is shown as a one-row table; Datadog query values show a single number", len(c.series))
			return c.scalar("query_table", orig, starts, cfg)
		}
		return c.scalar("query_value", orig, starts, cfg)
	case "viz.table":
		return c.scalar("query_table", orig, starts, cfg)
	case "viz.pie":
		return c.scalar("sunburst", orig, starts, cfg)
	}
	c.b.block(BlockerVisualization, viz)
	c.b.manual("visualization %s has no Datadog widget mapping", viz)
	return nil
}

func (c *wctx) refsMetric(formula string) bool {
	for _, r := range queryRefRe.FindAllString(formula, -1) {
		for _, q := range c.queries {
			if q.Name == r && q.Events == nil {
				return true
			}
		}
	}
	return false
}

func (c *wctx) formulaEntries(forceAlias bool) []map[string]any {
	out := make([]map[string]any, 0, len(c.series))
	for _, s := range c.series {
		m := map[string]any{"formula": s.Formula}
		alias := s.Alias
		if alias == "" && forceAlias {
			alias = s.Label
		}
		if alias != "" {
			m["alias"] = alias
		}
		out = append(out, m)
	}
	return out
}

func (c *wctx) timeseries(display string, orig []*nrql.Query, cfg rawCfg) map[string]any {
	q0 := orig[0]
	var interval *nrql.Duration
	if ts := q0.Timeseries; ts != nil {
		interval = ts.Interval
		if ts.Max {
			c.b.note("TIMESERIES MAX (finest resolution) is Datadog's automatic rollup")
		}
		if ts.SlideBy != nil || ts.SlideAuto {
			c.b.warn("SLIDE BY has no Datadog equivalent; the series use plain rollup buckets")
		}
	}
	if interval != nil {
		c.b.note("TIMESERIES %s becomes the query rollup interval", nrql.ExprString(&nrql.DurationLit{Duration: *interval}))
	}
	var limit *int
	if q0.Limit != nil && !q0.Limit.Max && q0.Limit.N > 0 && len(q0.Facet) > 0 {
		n := q0.Limit.N
		limit = &n
	}
	if len(q0.Facet) > 0 && q0.Limit == nil {
		c.b.note("FACET without LIMIT: New Relic charts the top 10 facets, Datadog charts every group")
	}
	if c.latest {
		c.b.warn("latest() in a timeseries is approximated by the per-interval average")
	}
	queries := c.renderQueries(interval, false, limit)

	entries := c.formulaEntries(len(c.series) > 1 || q0.CompareWith != nil)
	if cw := q0.CompareWith; cw != nil {
		var cmpEntries []map[string]any
		if secs, ok := agoSeconds(cw); ok && secs > 0 && len(cw.Ago) > 0 {
			d := nrql.Duration{Value: float64(secs), Unit: "second"}
			if len(cw.Ago) == 1 {
				d = cw.Ago[0]
			}
			label := specLabel(cw)
			for _, e := range entries {
				f, ok := c.shiftFormula(e["formula"].(string), d)
				if !ok {
					continue
				}
				name, _ := e["alias"].(string)
				if name == "" {
					name = "value"
				}
				cmpEntries = append(cmpEntries, map[string]any{"formula": f, "alias": name + " (" + label + ")"})
			}
			entries = append(entries, cmpEntries...)
		} else {
			c.b.warn("COMPARE WITH %s cannot be written as a time shift and was dropped", specLabel(cw))
		}
	}
	if limit != nil {
		for _, e := range entries {
			if f := e["formula"].(string); c.refsMetric(f) {
				e["formula"] = fmt.Sprintf(`top(%s, %d, "mean", "desc")`, f, *limit)
			}
		}
	}
	formulas := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		e["formula"] = c.fix(e["formula"].(string))
		formulas = append(formulas, e)
	}
	def := map[string]any{
		"type": "timeseries",
		"requests": []any{map[string]any{
			"queries": queries, "formulas": formulas, "response_format": "timeseries", "display_type": display,
		}},
	}
	if y := cfg.YAxisLeft; y != nil {
		ax := map[string]any{"scale": "linear", "min": "auto", "max": "auto"}
		if y.Zero != nil {
			ax["include_zero"] = *y.Zero
		}
		if y.Min != nil {
			ax["min"] = fmtNum(*y.Min)
		}
		if y.Max != nil {
			ax["max"] = fmtNum(*y.Max)
		}
		def["yaxis"] = ax
	}
	if l := cfg.Legend; l != nil && l.Enabled != nil && !*l.Enabled {
		def["show_legend"] = false
	}
	return def
}

// sortSpec builds the sort of a scalar widget with FACET and the group limit.
func (c *wctx) sortSpec(q0 *nrql.Query, starts []int) (map[string]any, *int) {
	if len(q0.Facet) == 0 {
		return nil, nil
	}
	n := 10
	switch {
	case q0.Limit != nil && q0.Limit.Max:
		n = 0
	case q0.Limit != nil && q0.Limit.N > 0:
		n = q0.Limit.N
	default:
		c.b.note("FACET without LIMIT: New Relic shows 10 facets by default; limit 10 applied")
	}
	idx, dir := 0, "desc"
	if len(q0.OrderBy) > 0 {
		ob := q0.OrderBy[0]
		found := false
		want := nrql.ExprString(ob.Expr)
		var wantName string
		if id, ok := ob.Expr.(*nrql.Ident); ok {
			wantName = id.Name
		}
		for k, it := range q0.Select {
			if k >= len(starts) {
				break
			}
			if (wantName != "" && it.Alias != "" && strings.EqualFold(it.Alias, wantName)) || nrql.ExprString(it.Expr) == want {
				idx, found = starts[k], true
				break
			}
		}
		if !found {
			c.b.note("ORDER BY %s does not match a SELECT item; the first column is used for ordering", want)
		}
		if ob.Dir == "ASC" {
			dir = "asc"
		}
	}
	sortM := map[string]any{"order_by": []any{map[string]any{"type": "formula", "index": idx, "order": dir}}}
	var limit *int
	if n > 0 {
		sortM["count"] = n
		limit = &n
	}
	return sortM, limit
}

func (c *wctx) scalar(kind string, orig []*nrql.Query, starts []int, cfg rawCfg) map[string]any {
	q0 := orig[0]
	sortM, limit := c.sortSpec(q0, starts)
	if c.percentile && kind == "query_table" {
		// pNN:trace.* are distribution metrics: the scalar "percentile"
		// aggregator computes the percentile over the whole window instead of
		// averaging per-interval percentiles. RollupMethod is only written for
		// TIMESERIES rollups, never for scalar widgets, so it stays as is.
		for i := range c.queries {
			if c.queries[i].Percentile {
				c.queries[i].Aggregator = "percentile"
			}
		}
		c.b.note("the percentile is computed over the whole window from the Datadog distribution metric (aggregator percentile), as New Relic does")
	}
	queries := c.renderQueries(nil, true, limit)
	if c.percentile && kind != "query_table" {
		c.b.warn("a percentile over the whole window is the average of Datadog's per-interval percentiles (metrics have no window-wide percentile aggregator)")
	}
	entries := c.formulaEntries(kind == "query_table" || len(c.series) > 1)
	for _, e := range entries {
		e["formula"] = c.fix(e["formula"].(string))
	}
	req := map[string]any{"queries": queries, "formulas": entries, "response_format": "scalar"}
	if sortM != nil && kind != "query_value" {
		req["sort"] = sortM
	}
	if cf, note := conditionalFormats(cfg.Thresholds); cf != nil && kind != "sunburst" {
		req["conditional_formats"] = cf
		if note != "" {
			c.b.note("%s", note)
		}
	}
	if cw := q0.CompareWith; cw != nil {
		if kind == "query_value" {
			c.comparison(req, q0)
		} else {
			c.b.warn("COMPARE WITH %s is only translated for single-value billboards and was dropped", specLabel(cw))
		}
	}
	def := map[string]any{"type": kind, "requests": []any{req}}
	switch kind {
	case "query_value":
		def["autoscale"] = true
		def["precision"] = 2
	case "query_table":
		def["has_search_bar"] = "auto"
	}
	return def
}

// comparison writes the query-value comparison (New Relic's COMPARE WITH).
func (c *wctx) comparison(req map[string]any, q0 *nrql.Query) {
	cw := q0.CompareWith
	cmpSecs, ok := agoSeconds(cw)
	if !ok || cmpSecs <= 0 {
		c.b.warn("COMPARE WITH %s is not a fixed offset and was dropped", specLabel(cw))
		return
	}
	kind := "previous_timeframe"
	winSecs, wok := agoSeconds(q0.Since)
	switch {
	case wok && winSecs == cmpSecs:
	case cmpSecs == 86400:
		kind = "previous_day"
	case cmpSecs == 7*86400:
		kind = "previous_week"
	case cmpSecs == 30*86400:
		kind = "previous_month"
	default:
		c.b.warn("COMPARE WITH %s differs from the widget window and is not a day/week/month offset; compared with the previous timeframe instead", specLabel(cw))
	}
	req["comparison"] = map[string]any{
		"type": "relative", "directionality": "neutral", "duration": map[string]any{"type": kind},
	}
}

// conditionalFormats converts New Relic billboard thresholds. The direction
// (higher is worse or lower is worse) follows the order of the two values.
func conditionalFormats(th []rawThreshold) ([]map[string]any, string) {
	var crit, warn *float64
	for i := range th {
		v := th[i].Value
		switch strings.ToUpper(th[i].AlertSeverity) {
		case "CRITICAL":
			crit = &v
		case "WARNING":
			warn = &v
		}
	}
	cf := func(cmp string, v float64, palette string) map[string]any {
		return map[string]any{"comparator": cmp, "value": roundNum(v), "palette": palette}
	}
	switch {
	case crit != nil && warn != nil:
		if *crit >= *warn {
			return []map[string]any{cf(">=", *crit, "white_on_red"), cf(">=", *warn, "white_on_yellow"), cf("<", *warn, "white_on_green")}, ""
		}
		return []map[string]any{cf("<=", *crit, "white_on_red"), cf("<=", *warn, "white_on_yellow"), cf(">", *warn, "white_on_green")}, ""
	case crit != nil:
		return []map[string]any{cf(">=", *crit, "white_on_red"), cf("<", *crit, "white_on_green")}, "only a critical threshold is set; assumed higher is worse"
	case warn != nil:
		return []map[string]any{cf(">=", *warn, "white_on_yellow"), cf("<", *warn, "white_on_green")}, "only a warning threshold is set; assumed higher is worse"
	}
	return nil, ""
}

// ---- histogram, heatmap, log table -------------------------------------------

// histogram translates histogram(attr, ceiling, buckets). It returns a function
// that renders the widget after the shared query state is filled.
func (c *wctx) histogram(q *nrql.Query, viz string) (func() map[string]any, error) {
	if len(q.Select) != 1 || q.FromSubquery != nil || len(q.Joins) > 0 || len(q.From) != 1 {
		return nil, cannot("histogram widgets need one histogram() over one event type")
	}
	call, ok := q.Select[0].Expr.(*nrql.Call)
	if !ok || !strings.EqualFold(call.Name, "histogram") || len(call.Args) < 1 {
		return nil, cannot("%s widgets are only translated for histogram(attribute, ceiling, buckets)", viz)
	}
	ev, ok := c.cat.Event(q.From[0])
	if !ok || ev.Kind != mapping.KindAPM {
		return nil, cannotFor(BlockerFunction, "histogram() outside APM data", "histogram() is only translated for APM trace metrics (the Datadog distribution of the trace duration), not for %s", q.From[0])
	}
	ceiling, buckets := 1000.0, 40
	if len(call.Args) > 1 {
		if n, ok := call.Args[1].(*nrql.Number); ok {
			ceiling = n.Float()
		} else {
			return nil, cannot("histogram() ceiling is not a number")
		}
	}
	if len(call.Args) > 2 {
		if n, ok := call.Args[2].(*nrql.Number); ok {
			buckets = int(n.Float())
		} else {
			return nil, cannot("histogram() bucket count is not a number")
		}
	}
	qq := *q
	facet := len(q.Facet) > 0
	if facet && viz == "viz.histogram" {
		qq.Facet = nil
		c.b.warn("FACET on a histogram is ignored: a Datadog distribution widget shows one distribution")
	}
	avg := &nrql.Call{Name: "average", Args: []nrql.Expr{call.Args[0]}}
	c.plainAverage = true
	_, err := c.single(&qq, avg)
	c.plainAverage = false
	if err != nil {
		return nil, err
	}
	m := c.queries[0]
	return func() map[string]any {
		def := map[string]any{}
		if viz == "viz.histogram" || !facet {
			req := map[string]any{"request_type": "histogram", "query": map[string]any{"data_source": "metrics", "name": "query1", "query": c.fix(m.Metric)}}
			if viz == "viz.histogram" {
				def["type"] = "distribution"
				def["requests"] = []any{req}
				def["xaxis"] = map[string]any{"scale": "linear", "min": "auto", "max": fmtNum(ceiling), "include_zero": true, "num_buckets": buckets}
				c.b.note("histogram(%s, %s, %d): Datadog shows the distribution of the trace distribution metric's points; ceiling and bucket count are the axis maximum and bucket target", nrql.ExprString(call.Args[0]), fmtNum(ceiling), buckets)
			} else {
				def["type"] = "heatmap"
				def["requests"] = []any{req}
				c.b.warn("a New Relic heatmap of histogram() bins is shown as a Datadog heatmap of the trace distribution over time; check the shape")
			}
			return def
		}
		c.b.warn("a New Relic heatmap of histogram() per facet is shown as a Datadog heatmap of the per-group average duration over time; the bins differ")
		return map[string]any{
			"type": "heatmap",
			"requests": []any{map[string]any{
				"queries": c.renderQueries(nil, false, nil), "formulas": []any{map[string]any{"formula": "query1"}}, "response_format": "timeseries",
			}},
		}
	}, nil
}

// logTable translates SELECT * FROM Log ... to a log stream.
func (c *wctx) logTable(q *nrql.Query) (map[string]any, error) {
	if q.FromSubquery != nil || len(q.Joins) > 0 || len(q.From) != 1 {
		return nil, cannot("a log table needs one event type")
	}
	ev, ok := c.cat.Event(q.From[0])
	if !ok || ev.Kind != mapping.KindLogs {
		return nil, cannot("log tables are only translated for log data, not %s", q.From[0])
	}
	var conds []string
	if ev.Query != "" {
		conds = append(conds, ev.Query)
	}
	if q.Where != nil {
		s, _, err := c.b.searchExpr(q.Where, ev)
		if err != nil {
			return nil, err
		}
		conds = append(conds, s)
	}
	search := strings.Join(conds, " ")
	cols := []any{map[string]any{"field": "status_line", "width": "auto"}, map[string]any{"field": "timestamp", "width": "auto"}}
	star := len(q.Select) == 1
	if star {
		_, star = q.Select[0].Expr.(*nrql.Star)
	}
	if star {
		cols = append(cols, map[string]any{"field": "content", "width": "compact"})
	} else {
		for _, it := range q.Select {
			id, ok := it.Expr.(*nrql.Ident)
			if !ok {
				return nil, cannot("log table column %s is not a plain attribute", nrql.ExprString(it.Expr))
			}
			f, _, err := c.b.searchField(ev, id.Name)
			if err != nil {
				return nil, err
			}
			cols = append(cols, map[string]any{"field": f, "width": "auto"})
		}
	}
	if q.Limit != nil || len(q.OrderBy) > 0 {
		c.b.note("LIMIT / ORDER BY are not carried over: a Datadog log stream is newest-first and scrolls")
	}
	return map[string]any{
		"type": "list_stream",
		"requests": []any{map[string]any{
			"columns": cols, "response_format": "event_list",
			"query": map[string]any{"data_source": "logs_stream", "query_string": c.fix(search), "indexes": []string{}},
		}},
	}, nil
}
