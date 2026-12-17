package datadog

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"o11y-migrate/internal/mapping"
	"o11y-migrate/internal/model"
	"o11y-migrate/internal/nrql"
)

// signal is the Datadog side of an NRQL query: everything needed to render
// the monitor query for a given evaluation window.
type signal struct {
	monType string // "query alert" | "log alert" | "rum alert"

	// metric monitors
	timeAgg     string // sum, avg, min, max, percentile
	body        string // everything after "<timeAgg>(last_5m):"
	anomalyBody string // body usable inside anomalies(); "" when not possible
	additive    bool   // count/sum style: bucket values add up over a window
	heartbeat   bool   // count(*) of a sample table modelled as an Agent heartbeat

	// ratioNum and ratioDen are set for percentage(): body is "num / den * 100".
	// A monitor must roll each part up separately; summing a per-point ratio
	// over the window gives a meaningless number.
	ratioNum, ratioDen string

	// operands and exprTmpl are set for infra attributes: operands are the bare
	// metric queries (one for a single metric, named "m"; several for an
	// attribute with metrics) and exprTmpl is the transform over their {name}
	// placeholders ("100 - {m}", "{total} - {usable}"; empty = the one operand
	// as is). Dashboards need the bare queries plus the transform as a formula;
	// monitors need each operand rolled up on its own.
	operands []operand
	exprTmpl string

	// decreasing is set when exprTmpl falls as the metric rises (100 - {m}): the
	// metric query then carries the opposite extreme (min: for a New Relic max),
	// and so must any rollup or scalar aggregator applied to it. timeAgg stays
	// the New Relic function: it is applied to the transformed series.
	decreasing bool

	// weightedSum and weightedHits are set for average() of a trace duration
	// distribution. A monitor evaluates the plain avg: body, but a dashboard
	// needs the request-weighted mean New Relic reports: sum of the durations
	// divided by the number of calls, as two queries and the formula
	// weightedSum / weightedHits. avg: over a window would average the
	// per-interval averages, giving a quiet interval the weight of a busy one.
	weightedSum, weightedHits string

	// log / rum monitors
	search  string // search query
	rollup  string // "count" or `"avg", "@duration"` style arguments (already quoted)
	groupBy []string
	source  string // "logs" | "rum"
	index   string

	conv func(float64) float64 // NR threshold -> Datadog threshold
	// unitScale is Datadog value / New Relic value when the attribute is in another
	// unit (cpuUsedCores in cores, container.cpu.usage in nanocores: 1e9); 0 or 1
	// when the values are in the same unit. It is carried to Result.ValueScale.
	unitScale float64
	// check validates the NR operator/value for signals with restricted
	// semantics (heartbeat). nil means anything goes.
	check func(cmp string, v float64) error
	desc  string // short human description for the message
}

// operand is one metric query of a signal; name is its {placeholder} in exprTmpl.
type operand struct{ name, query string }

// expand renders exprTmpl with every {name} replaced by f(operand). Replacement
// is simultaneous, so braces inside a replacement (scope "{host:x}") are safe.
func (s *signal) expand(f func(operand) string) string {
	if s.exprTmpl == "" {
		return ""
	}
	pairs := make([]string, 0, 2*len(s.operands))
	for _, o := range s.operands {
		pairs = append(pairs, "{"+o.name+"}", f(o))
	}
	return strings.NewReplacer(pairs...).Replace(s.exprTmpl)
}

func (s *signal) convert(v float64) float64 {
	if s.conv == nil {
		return v
	}
	return s.conv(v)
}

// lhs renders the query up to (not including) the comparator.
func (s *signal) lhs(w window) string {
	switch s.monType {
	case "log alert", "rum alert":
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s(%q)", s.source, s.search)
		if s.source == "logs" {
			fmt.Fprintf(&sb, ".index(%q)", s.index)
		}
		fmt.Fprintf(&sb, ".rollup(%s)", s.rollup)
		if len(s.groupBy) > 0 {
			fmt.Fprintf(&sb, ".by(%q)", strings.Join(s.groupBy, ","))
		}
		fmt.Fprintf(&sb, ".last(%q)", w.Search())
		return sb.String()
	}
	return fmt.Sprintf("%s(%s):%s", s.timeAgg, w.Metric(), s.body)
}

// TranslateAll translates every rule of the inventory. Policies, workflows and
// notification destinations are linked: a rule is notified through the enabled
// workflows that route its policy.
func TranslateAll(inv *model.Inventory, cat *mapping.Catalog) []Result {
	if inv == nil {
		return nil
	}
	policies := map[string]model.AlertPolicy{}
	for _, p := range inv.Policies {
		policies[p.ID] = p
	}
	dests := map[string]model.NotifyTarget{}
	for _, d := range inv.Destinations {
		dests[d.ID] = d
	}
	byPolicy := map[string][]model.NotifyTarget{}
	seen := map[string]map[string]bool{}
	filterKey := func(f []model.WorkflowFilter) string { return fmt.Sprintf("%v", f) }
	for _, wf := range inv.Workflows {
		if !wf.Enabled {
			continue
		}
		for _, pid := range wf.PolicyIDs {
			for _, tid := range wf.TargetIDs {
				d, ok := dests[tid]
				if !ok {
					continue
				}
				if seen[pid] == nil {
					seen[pid] = map[string]bool{}
				}
				k := tid + "|" + filterKey(wf.Filters)
				if seen[pid][k] {
					continue
				}
				seen[pid][k] = true
				d.Via = wf.Filters
				byPolicy[pid] = append(byPolicy[pid], d)
			}
		}
	}
	out := make([]Result, 0, len(inv.Rules))
	for _, r := range inv.Rules {
		p, ok := policies[r.PolicyID]
		if !ok {
			p = model.AlertPolicy{ID: r.PolicyID}
		}
		t := byPolicy[r.PolicyID]
		sort.SliceStable(t, func(i, j int) bool { return t[i].Name < t[j].Name })
		res := TranslateRule(r, p, t, cat)
		if len(res.Handles) == 0 && res.Status != StatusManual && len(inv.Workflows) > 0 {
			// Notifications are set up in this account, yet none reaches this rule.
			res.Reasons = append(res.Reasons, PrefixWarn+fmt.Sprintf("no enabled workflow notifies for policy %q (or its filters exclude this condition): the monitor would fire silently", p.Name))
			if res.Status == StatusAuto {
				res.Status = StatusAutoWarn
			}
		}
		if !ok {
			res.Reasons = append(res.Reasons, PrefixNote+fmt.Sprintf("policy %q is not in the inventory; nr-policy tag uses the id", r.PolicyID))
		}
		out = append(out, res)
	}
	return out
}

// TranslateRule translates one NRQL alert condition. targets are the
// notification targets routed to the rule's policy.
func TranslateRule(rule model.AlertRule, policy model.AlertPolicy, targets []model.NotifyTarget, cat *mapping.Catalog) Result {
	b := &builder{cat: cat, rule: rule, policy: policy}
	b.res = Result{
		RuleID: rule.ID, RuleName: rule.Name, PolicyID: rule.PolicyID, PolicyName: policy.Name,
		NRQL: rule.NRQL, Status: StatusAuto, Rule: rule, Reasons: []string{},
	}
	name := rule.Name
	if strings.TrimSpace(name) == "" {
		name = "NR condition " + rule.ID
	}
	b.res.Monitor.Name = name
	b.res.Monitor.Priority = 2
	if cat == nil {
		b.manual("no mapping catalog supplied")
		b.res.Monitor.Tags = []string{"migrated-by:o11y-migrate", "source:newrelic", "nr-guid:" + rule.ID}
		return b.res
	}
	b.res.Monitor.Tags = b.tags()
	b.res.Monitor.Options.RequireFullWindow = cat.Defaults.RequireFullWindow
	b.res.Monitor.Options.IncludeTags = cat.Defaults.IncludeTags
	b.res.Monitor.Options.RenotifyInterval = cat.Defaults.RenotifyInterval
	b.wireHandles(targets)
	b.translate()
	b.finish()
	return b.res
}

func (b *builder) wireHandles(targets []model.NotifyTarget) {
	seen := map[string]bool{}
	for _, t := range targets {
		rt := evalFilters(t.Via, b.rule)
		if rt.skip {
			continue
		}
		h, reason := Handle(t)
		if h != "" && !seen[h] {
			seen[h] = true
			b.res.Handles = append(b.res.Handles, h)
			if len(rt.states) > 0 {
				if b.condHandles == nil {
					b.condHandles = map[string][]string{}
				}
				b.condHandles[h] = rt.states
				b.note("%s is notified only for %s (the workflow filters on priority)", h, strings.Join(rt.states, "/"))
			}
		}
		for _, w := range rt.warns {
			b.warn("workflow %q filters on %s; this tool does not translate that filter, so %s is notified for every alert of the policy", t.Name, w, h)
		}
		if reason != "" {
			if strings.HasPrefix(reason, PrefixWarn) {
				b.warned = true
			}
			b.res.Reasons = append(b.res.Reasons, reason)
		}
	}
	if len(b.res.Handles) == 0 {
		b.note("no enabled workflow routes policy %q to a notification target; the monitor message has no @handle", b.policyLabel())
	}
}

func (b *builder) policyLabel() string {
	if b.policy.Name != "" {
		return b.policy.Name
	}
	return b.rule.PolicyID
}

func (b *builder) translate() {
	rule := b.rule
	typ := strings.ToUpper(strings.TrimSpace(rule.Type))
	if typ == "" {
		typ = "STATIC"
	}
	if typ == "OUTLIER" {
		b.block(BlockerConditionType, "OUTLIER")
		b.manual("OUTLIER conditions compare a group against its peers; Datadog outlier monitors need a hand-built group-by query (NRQL: %s)", rule.NRQL)
		return
	}
	if typ != "STATIC" && typ != "BASELINE" {
		b.block(BlockerConditionType, rule.Type)
		b.manual("unknown condition type %q", rule.Type)
		return
	}
	crit, warn, err := pickTerms(rule.Terms)
	if err != nil {
		b.manual("%v", err)
		return
	}
	q, err := nrql.Parse(rule.NRQL)
	if err != nil {
		var u *nrql.UnsupportedError
		if errors.As(err, &u) {
			b.block(BlockerNRQLUnmodeled, u.Construct)
			b.manual("NRQL uses a construct this tool does not model (%s): %s", u.Construct, u.Reason)
		} else {
			b.block(BlockerNRQLParse, "")
			b.manual("NRQL does not parse: %v", err)
		}
		return
	}
	if !rule.Enabled {
		b.res.Monitor.DraftStatus = "draft"
		b.note("the New Relic condition is disabled: the monitor is created as a draft (it never evaluates or notifies); publish it in Datadog when you want it live (tagged nr-enabled:false)")
	}
	b.ignoredFields(q)

	secs := crit.ThresholdDuration
	if secs <= 0 {
		secs = rule.AggregationWindow
	}
	if secs <= 0 {
		secs = 300
	}
	w := pickWindow(secs, b.cat.Defaults.AllowedWindowMins)
	if w.Adjust != "" {
		b.note("%s", w.Adjust)
	}
	b.commonOptions(w)

	if typ == "BASELINE" {
		b.occurrenceNote(crit, w)
		b.baseline(q, crit, warn, w)
		return
	}
	sig, err := b.standard(q)
	if err != nil {
		var cm *cannotMap
		if !errors.As(err, &cm) {
			b.manual("%v", err)
			return
		}
		b.occurrenceNote(crit, w)
		b.ddsqlFallback(q, crit, warn, w, cm)
		return
	}
	b.applyStatic(sig, crit, warn, w)
}

// ignoredFields adds a reason for every New Relic setting with no direct
// Datadog equivalent, so nothing is dropped silently.
func (b *builder) ignoredFields(q *nrql.Query) {
	r := b.rule
	if r.SlideBy > 0 {
		b.note("slide_by=%ds ignored: Datadog re-evaluates a rolling window every minute", r.SlideBy)
	}
	switch strings.ToUpper(r.AggregationMethod) {
	case "":
	case "EVENT_FLOW":
		b.note("aggregation_method=EVENT_FLOW has no Datadog setting; aggregation_delay is mapped to evaluation_delay")
	case "EVENT_TIMER":
		b.note("aggregation_method=EVENT_TIMER (aggregation_timer=%ds) ignored: Datadog evaluates every minute with no per-event timer", r.AggregationTimer)
	case "CADENCE":
		b.note("aggregation_method=CADENCE ignored: Datadog evaluates every minute")
	default:
		b.note("aggregation_method=%s ignored", r.AggregationMethod)
	}
	if r.AggregationTimer > 0 && !strings.EqualFold(r.AggregationMethod, "EVENT_TIMER") {
		b.note("aggregation_timer=%ds ignored", r.AggregationTimer)
	}
	switch strings.ToUpper(r.FillOption) {
	case "STATIC":
		v := "the fill value"
		if r.FillValue != nil {
			v = fmtNum(*r.FillValue)
		}
		b.warn("gap filling is STATIC (%s): empty buckets count as that value in New Relic, but this monitor query treats them as missing, so it can stay quiet (or resolve differently) where New Relic fires. Add .fill(zero) or default_zero() to the query if %s is zero", v, v)
	case "LAST_VALUE":
		b.warn("gap filling is LAST_VALUE: New Relic repeats the last value across empty buckets; add .fill(last) to the Datadog query to match")
	}
	if r.ViolationTimeLimitSeconds > 0 && r.ViolationTimeLimitSeconds < 7*24*3600 {
		b.warn("violation_time_limit=%ds: New Relic closes and re-opens a violation (and notifies again) after this long; the monitor has renotify_interval=%d minutes from the catalog default instead", r.ViolationTimeLimitSeconds, b.cat.Defaults.RenotifyInterval)
	}
	if strings.EqualFold(b.policy.IncidentPreference, "PER_POLICY") {
		b.note("policy incident_preference PER_POLICY has no monitor-level equivalent: Datadog raises one alert per monitor group, not one per policy")
	}
	var clauses []string
	if q.Since != nil {
		clauses = append(clauses, "SINCE")
	}
	if q.Until != nil {
		clauses = append(clauses, "UNTIL")
	}
	if q.Timeseries != nil {
		clauses = append(clauses, "TIMESERIES")
	}
	if q.Timezone != "" {
		clauses = append(clauses, "WITH TIMEZONE")
	}
	if q.Extrapolate {
		clauses = append(clauses, "EXTRAPOLATE")
	}
	if len(q.OrderBy) > 0 {
		clauses = append(clauses, "ORDER BY")
	}
	if q.Limit != nil {
		clauses = append(clauses, "LIMIT")
	}
	if q.Offset != nil {
		clauses = append(clauses, "OFFSET")
	}
	if len(clauses) > 0 {
		b.note("NRQL clauses ignored by alert evaluation: %s (the evaluation window comes from the condition's terms)", strings.Join(clauses, ", "))
	}
}

// occurrenceNote explains how New Relic's "N consecutive windows" semantics
// differ from Datadog's single rolling window.
func (b *builder) occurrenceNote(crit *model.Threshold, w window) {
	agg := b.rule.AggregationWindow
	if agg <= 0 || w.Minutes*60 <= agg {
		return
	}
	occ := crit.ThresholdOccurrences
	if occ == "" {
		occ = "ALL"
	}
	b.warn("New Relic evaluates %ds buckets over %ds (occurrences=%s); Datadog evaluates one aggregate over the whole %s window, so firing differs", agg, crit.ThresholdDuration, occ, w.Metric())
}

// commonOptions sets evaluation delay and no-data handling.
func (b *builder) commonOptions(w window) {
	r := b.rule
	o := &b.res.Monitor.Options
	if r.AggregationDelay > 0 {
		o.EvaluationDelay = r.AggregationDelay
	}
	if r.ExpirationDuration > 0 {
		mins := (r.ExpirationDuration + 59) / 60
		if mins < 2 {
			mins = 2
		}
		switch {
		case r.OpenViolationOnExpiration:
			o.NotifyNoData = true
			o.NoDataTimeframe = mins
			if mins < 2*w.Minutes {
				b.note("no_data_timeframe=%dm is shorter than twice the %s evaluation window; Datadog recommends at least 2x to avoid flapping", mins, w.Metric())
			}
			if r.CloseViolationsOnExpiration {
				b.note("both open and close violation on expiration were set; Datadog notifies on no data and the open behaviour wins")
			}
		case r.CloseViolationsOnExpiration:
			o.OnMissingData = "resolve"
			b.note("close_violations_on_expiration=true: on_missing_data=resolve, so the monitor closes when data stops, like New Relic")
		default:
			b.note("expiration_duration=%ds set without open/close on expiration: no no-data notification created", r.ExpirationDuration)
		}
	} else if r.OpenViolationOnExpiration || r.CloseViolationsOnExpiration {
		b.note("open/close violation on expiration is set but expiration_duration is 0; no no-data handling created")
	}
}

// applyStatic fills the monitor for a STATIC condition.
func (b *builder) applyStatic(sig *signal, crit, warn *model.Threshold, w window) {
	cmp, ok := comparator(crit.Operator)
	if !ok {
		b.manual("unknown threshold operator %q", crit.Operator)
		return
	}
	if sig.check != nil {
		if err := sig.check(cmp, crit.Value); err != nil {
			b.manual("%v", err)
			return
		}
	}
	sig, _ = b.occurrence(sig, crit, cmp, w)
	m := &b.res.Monitor
	m.Type = sig.monType
	cv := sig.convert(crit.Value)
	if sig.unitScale > 0 && sig.unitScale != 1 {
		b.res.ValueScale = sig.unitScale
	}
	m.Query = fmt.Sprintf("%s %s %s", sig.lhs(w), cmp, fmtNum(cv))
	m.Options.Thresholds.Critical = fptr(cv)
	if sig.heartbeat && !m.Options.NotifyNoData {
		m.Options.NotifyNoData = true
		m.Options.NoDataTimeframe = 2 * w.Minutes
		b.warn("heartbeat monitor without loss-of-signal settings: notify_no_data enabled with no_data_timeframe=%dm so the monitor can fire when the host stops reporting", m.Options.NoDataTimeframe)
	}
	b.warningTerm(sig, crit, warn, cmp, cv)
}

func (b *builder) warningTerm(sig *signal, crit, warn *model.Threshold, cmp string, cv float64) {
	if warn == nil {
		return
	}
	wcmp, ok := comparator(warn.Operator)
	if !ok {
		b.warn("WARNING term has unknown operator %q and was dropped", warn.Operator)
		return
	}
	if wcmp != cmp {
		b.warn("WARNING operator %s differs from the CRITICAL operator %s; Datadog warning thresholds share the monitor's comparator, so the warning term was dropped", wcmp, cmp)
		return
	}
	if cmp == "==" || cmp == "!=" {
		b.warn("Datadog has no warning threshold for %s comparisons; the WARNING term was dropped", cmp)
		return
	}
	wv := sig.convert(warn.Value)
	m := &b.res.Monitor
	m.Options.Thresholds.Warning = fptr(wv)
	if (!isBelow(cmp) && wv >= cv) || (isBelow(cmp) && wv <= cv) {
		b.note("WARNING threshold %s is not on the lenient side of CRITICAL %s; Datadog will reject or ignore it", fmtNum(wv), fmtNum(cv))
	}
	if warn.ThresholdDuration != crit.ThresholdDuration && warn.ThresholdDuration != 0 {
		b.warn("WARNING term lasts %ds but CRITICAL lasts %ds; Datadog has one evaluation window, so the CRITICAL window is used for both", warn.ThresholdDuration, crit.ThresholdDuration)
	}
}

// baseline translates a BASELINE condition into an anomalies() monitor.
func (b *builder) baseline(q *nrql.Query, crit, warn *model.Threshold, w window) {
	sig, err := b.standard(q)
	if err != nil {
		b.blockErr(err)
		b.manual("BASELINE condition: the NRQL has no standard metric form (%v) and DDSQL alerts cannot do anomaly detection", err)
		return
	}
	if sig.monType != "query alert" || sig.anomalyBody == "" {
		b.block(BlockerConditionType, baselineBlockerName(sig))
		b.manual("BASELINE condition on %s: Datadog anomalies() needs a single metric query; log and RUM monitors have no anomaly mode. "+
			"Create a log-based / RUM-based custom metric for this query and put an anomaly monitor on it (NRQL: %s)", sigKindName(sig), b.rule.NRQL)
		return
	}
	an := b.cat.Defaults.Anomaly
	dir := "both"
	switch strings.ToUpper(b.rule.BaselineDirection) {
	case "UPPER_ONLY":
		dir = "above"
	case "LOWER_ONLY":
		dir = "below"
	case "UPPER_AND_LOWER", "":
		dir = "both"
	default:
		b.note("unknown baseline_direction %q; using both", b.rule.BaselineDirection)
	}
	bounds := crit.Value
	if bounds <= 0 {
		bounds = an.DefaultBounds
	}
	interval := b.rule.AggregationWindow
	if interval < 60 {
		interval = 60
	}
	extra := ""
	if an.Seasonality != "" && an.Algorithm != "basic" {
		extra = fmt.Sprintf(", seasonality='%s'", an.Seasonality)
	}
	zero := "false"
	if an.CountDefaultZero {
		zero = "true"
	}
	m := &b.res.Monitor
	m.Type = "query alert"
	m.Query = fmt.Sprintf("avg(%s):anomalies(%s, '%s', %s, direction='%s', interval=%d, alert_window='%s', count_default_zero='%s'%s) >= 1",
		an.EvalWindow, sig.anomalyBody, an.Algorithm, fmtNum(bounds), dir, interval, w.Metric(), zero, extra)
	m.Options.Thresholds.Critical = fptr(1)
	m.Options.Thresholds.CriticalRecovery = fptr(0)
	m.Options.ThresholdWindows = &ThresholdWindows{TriggerWindow: w.Metric(), RecoveryWindow: w.Metric()}
	b.warn("BASELINE condition mapped to anomalies() with algorithm %q and %s bounds; New Relic's learned baseline and deviation threshold (%s) are not equivalent to Datadog's model, so tune bounds and algorithm against real data",
		an.Algorithm, fmtNum(bounds), fmtNum(crit.Value))
	if warn != nil {
		b.warn("WARNING term (%s) dropped: anomaly monitors have a single bounds setting", fmtNum(warn.Value))
	}
	if crit.Operator != "" && !strings.EqualFold(crit.Operator, "ABOVE") {
		b.note("baseline term operator %s ignored; direction=%s comes from baseline_direction", crit.Operator, dir)
	}
}

// baselineBlockerName names the unsupported BASELINE form for reports.
func baselineBlockerName(s *signal) string {
	switch s.monType {
	case "log alert":
		return "BASELINE on log data"
	case "rum alert":
		return "BASELINE on browser (RUM) data"
	}
	return "BASELINE without a single metric query"
}

func sigKindName(s *signal) string {
	switch s.monType {
	case "log alert":
		return "Log data"
	case "rum alert":
		return "browser (RUM) data"
	}
	return "this query"
}

// finish settles the status and composes the message.
func (b *builder) finish() {
	if b.res.Status != StatusManual {
		switch {
		case b.res.DDSQL != "":
			b.res.Status = StatusAutoDDSQL
		case b.warned:
			b.res.Status = StatusAutoWarn
		default:
			b.res.Status = StatusAuto
		}
	}
	if b.res.Status == StatusManual {
		b.res.Monitor.Query = ""
		b.res.Monitor.Type = ""
	}
	if b.res.Status != StatusManual && strings.Contains(b.res.Monitor.Query, " by {") &&
		strings.EqualFold(b.policy.IncidentPreference, "PER_CONDITION") {
		b.res.Monitor.Options.NotifyBy = []string{"*"}
		b.note("policy incident_preference PER_CONDITION: notify_by=[\"*\"] sends one notification for the whole monitor instead of one per group, like one New Relic issue per condition")
	}
	b.res.Monitor.Message = b.message()
	b.res.Monitor.Options.NotifyAudit = false
}

func (b *builder) message() string {
	r := b.rule
	o := b.res.Monitor.Options
	var sb strings.Builder
	if strings.TrimSpace(r.Description) != "" {
		sb.WriteString(b.templateVars(strings.TrimSpace(r.Description)))
		sb.WriteString("\n\n")
	}
	fmt.Fprintf(&sb, "{{#is_alert}}CRITICAL: %s{{/is_alert}}\n", b.res.Monitor.Name)
	if o.Thresholds.Warning != nil {
		fmt.Fprintf(&sb, "{{#is_warning}}WARNING: %s{{override_priority 'P3'}}{{/is_warning}}\n", b.res.Monitor.Name)
	}
	if o.NotifyNoData {
		fmt.Fprintf(&sb, "{{#is_no_data}}NO DATA: %s stopped reporting.{{/is_no_data}}\n", b.res.Monitor.Name)
	}
	fmt.Fprintf(&sb, "{{#is_recovery}}RECOVERED: %s{{/is_recovery}}\n\n", b.res.Monitor.Name)
	if r.RunbookURL != "" {
		fmt.Fprintf(&sb, "Runbook: %s\n\n", r.RunbookURL)
	}
	fmt.Fprintf(&sb, "Migrated from New Relic condition %q (id %s, policy %q).", r.Name, r.ID, b.policyLabel())
	var plain, gated []string
	for _, h := range b.res.Handles {
		if st, ok := b.condHandles[h]; ok {
			gated = append(gated, stateBlocks(h, st))
		} else {
			plain = append(plain, h)
		}
	}
	if len(plain)+len(gated) > 0 {
		sb.WriteString("\n\nNotify: ")
		sb.WriteString(strings.Join(append(plain, gated...), " "))
	}
	return sb.String()
}
