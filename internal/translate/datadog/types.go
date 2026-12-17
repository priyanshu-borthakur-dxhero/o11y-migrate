// Package datadog translates vendor-neutral New Relic alert conditions
// (internal/model) into Datadog monitors. NRQL is parsed with internal/nrql
// and mapped through the YAML catalog in internal/mapping.
//
// Every translated item carries a Status, a list of Reasons and the produced
// object. Nothing is dropped silently: fields that Datadog has no equivalent
// for (slide_by, aggregation_method, ...) add a Reason.
//
// Reasons are plain strings with a prefix that says how serious they are:
//
//	"note: "    informational; the translation is faithful or the difference is cosmetic
//	"warn: "    behaviour may differ from New Relic; status is at best auto_warn
//	"ddsql: "   why the standard monitor form was not possible and DDSQL was used
//	"manual: "  a human must finish this item
package datadog

import (
	"fmt"
	"strings"

	"o11y-migrate/internal/model"
)

// Status says how far a translation got, in order of preference.
type Status string

const (
	// StatusAuto: a standard Datadog monitor query, faithful to the NRQL.
	StatusAuto Status = "auto"
	// StatusAutoDDSQL: no standard form; a DDSQL draft was produced that a
	// human adds to Datadog by hand (no public API/Terraform support yet).
	StatusAutoDDSQL Status = "auto_ddsql"
	// StatusAutoWarn: translated, but an approximation a human should review
	// (baseline -> anomalies, apdex, dropped warning terms, ...).
	StatusAutoWarn Status = "auto_warn"
	// StatusManual: not translated; see Reasons.
	StatusManual Status = "manual"
)

// Statuses lists every status in report order.
var Statuses = []Status{StatusAuto, StatusAutoDDSQL, StatusAutoWarn, StatusManual}

// Reason prefixes.
const (
	PrefixNote   = "note: "
	PrefixWarn   = "warn: "
	PrefixDDSQL  = "ddsql: "
	PrefixManual = "manual: "
)

// Blocker is the structured cause of a manual item, recorded next to the
// reason text so reports can group items by what blocks them ("event type
// Transaction is not in the catalog") without parsing prose. Reason strings
// and statuses are unaffected.
type Blocker struct {
	Kind string `json:"kind"`           // one of the Blocker* kinds
	Name string `json:"name,omitempty"` // the event type, attribute, function, ... that blocks
}

// Blocker kinds.
const (
	BlockerEventType     = "event_type"     // event type not in the mapping catalog (Name: the event type)
	BlockerAttribute     = "attribute"      // attribute not mapped or unsupported (Name: Event.attribute)
	BlockerFunction      = "function"       // NRQL function not in the catalog or not supported for the event (Name: function)
	BlockerMetric        = "metric"         // custom Metric name not mapped (Name: metric)
	BlockerNRQLClause    = "nrql_clause"    // NRQL clause or form with no Datadog equivalent (Name: what)
	BlockerNRQLUnmodeled = "nrql_unmodeled" // valid NRQL the parser deliberately does not model (Name: construct)
	BlockerNRQLParse     = "nrql_parse"     // NRQL does not parse
	BlockerConditionType = "condition_type" // unsupported alert condition type (Name: type)
	BlockerVisualization = "visualization"  // widget type with no Datadog widget (Name: viz id)
	BlockerVariable      = "variable"       // dashboard variable that could not be migrated (Name: variable)
	BlockerNoQuery       = "no_query"       // widget without an NRQL query
)

// Thresholds are the Datadog monitor thresholds (options.thresholds).
type Thresholds struct {
	Critical         *float64 `json:"critical,omitempty"`
	Warning          *float64 `json:"warning,omitempty"`
	CriticalRecovery *float64 `json:"critical_recovery,omitempty"`
}

// ThresholdWindows is options.threshold_windows (anomaly monitors).
type ThresholdWindows struct {
	TriggerWindow  string `json:"trigger_window"`
	RecoveryWindow string `json:"recovery_window"`
}

// Options are the monitor options this tool sets.
type Options struct {
	Thresholds       Thresholds        `json:"thresholds"`
	ThresholdWindows *ThresholdWindows `json:"threshold_windows,omitempty"`
	EvaluationDelay  int               `json:"evaluation_delay,omitempty"`
	NotifyNoData     bool              `json:"notify_no_data"`
	NoDataTimeframe  int               `json:"no_data_timeframe,omitempty"`
	// OnMissingData is Datadog's behaviour when the query returns no data:
	// "resolve" closes the alert (New Relic's close-on-expiration).
	OnMissingData string `json:"on_missing_data,omitempty"`
	// NotifyBy is ["*"] to send one notification per monitor rather than per group.
	NotifyBy          []string `json:"notify_by,omitempty"`
	RenotifyInterval  int      `json:"renotify_interval,omitempty"`
	RequireFullWindow bool     `json:"require_full_window"`
	IncludeTags       bool     `json:"include_tags"`
	NotifyAudit       bool     `json:"notify_audit"`
}

// Monitor mirrors the Datadog monitor API object (the fields we set).
type Monitor struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Query   string   `json:"query"`
	Message string   `json:"message"`
	Tags    []string `json:"tags"`
	Options Options  `json:"options"`
	// DraftStatus is "draft" for conditions that are disabled in New Relic: a
	// draft monitor exists but never evaluates or notifies.
	DraftStatus string `json:"draft_status,omitempty"`
	// Priority is the Datadog monitor priority (1 highest). New Relic's critical
	// threshold maps to P2 and its warning threshold to P3 (via override_priority).
	Priority int `json:"priority,omitempty"`
}

// Result is the translation of one alert condition.
type Result struct {
	RuleID     string `json:"ruleId"`
	RuleName   string `json:"ruleName"`
	PolicyID   string `json:"policyId"`
	PolicyName string `json:"policyName"`
	PolicySlug string `json:"policySlug"`
	NRQL       string `json:"nrql"`

	Status  Status   `json:"status"`
	Reasons []string `json:"reasons"`
	// Blockers are the structured causes behind a manual status, alongside the
	// reason text (see Blocker). Empty when the cause is not classified.
	Blockers []Blocker `json:"blockers,omitempty"`

	// Monitor is always filled with what could be derived. It is a deployable
	// monitor only when Status is auto or auto_warn and Monitor.Query is not
	// empty; for auto_ddsql and manual it is a draft.
	Monitor Monitor `json:"monitor"`

	// DDSQL is the DDSQL draft (status auto_ddsql) and DDSQLPlacement says
	// where a human puts it.
	DDSQL          string `json:"ddsql,omitempty"`
	DDSQLPlacement string `json:"ddsqlPlacement,omitempty"`

	// ValueScale is set when the monitor query is in another unit than the New
	// Relic value: the query value is the New Relic value times ValueScale (the
	// thresholds are already scaled). container.cpu.usage is nanocores, New
	// Relic's cpuUsedCores is cores: 1e9. Validation divides the Datadog value by
	// it. 0 means the same unit.
	ValueScale float64 `json:"valueScale,omitempty"`

	// Handles are the @handles written into the message body.
	Handles []string `json:"handles,omitempty"`

	// Rule is the source condition, kept so drafts carry the original terms.
	Rule model.AlertRule `json:"rule"`
}

// Deployable reports whether the result becomes a datadog_monitor resource.
func (r Result) Deployable() bool {
	return (r.Status == StatusAuto || r.Status == StatusAutoWarn) && r.Monitor.Query != ""
}

// Summary counts results per status.
type Summary struct {
	Total  int            `json:"total"`
	Counts map[Status]int `json:"counts"`
}

// Summarize counts results per status; every status is present (maybe 0).
func Summarize(rs []Result) Summary {
	s := Summary{Total: len(rs), Counts: map[Status]int{}}
	for _, st := range Statuses {
		s.Counts[st] = 0
	}
	for _, r := range rs {
		s.Counts[r.Status]++
	}
	return s
}

// String renders "6 items: auto=3 auto_ddsql=0 auto_warn=2 manual=1".
func (s Summary) String() string {
	parts := make([]string, 0, len(Statuses))
	for _, st := range Statuses {
		parts = append(parts, fmt.Sprintf("%s=%d", st, s.Counts[st]))
	}
	return fmt.Sprintf("%d items: %s", s.Total, strings.Join(parts, " "))
}

// DDSQLPlacement is where DDSQL drafts go.
const DDSQLPlacementText = "Datadog UI: Monitors > New Monitor > DDSQL alert (supported sources: logs, metrics, RUM, spans, Product Analytics). " +
	"No public API or Terraform resource for DDSQL alerts was confirmed on 2026-12-10, so a human adds this draft by hand; " +
	"copy the evaluation window, thresholds, tags and message from the draft JSON."
