// Package model holds the vendor-neutral types shared by every source,
// translator and target. Sources fill an Inventory; translators read it.
package model

import (
	"encoding/json"
	"time"
)

// Inventory is everything discovered in one source account.
type Inventory struct {
	Source     string    `json:"source"` // "newrelic"
	Region     string    `json:"region,omitempty"`
	AccountID  int64     `json:"accountId"`
	CapturedAt time.Time `json:"capturedAt"`

	Entities     []Entity       `json:"entities"`
	Dashboards   []Dashboard    `json:"dashboards"`
	Policies     []AlertPolicy  `json:"policies"`
	Rules        []AlertRule    `json:"rules"`
	Workflows    []Workflow     `json:"workflows"`
	Destinations []NotifyTarget `json:"destinations"`
}

// Entity is a monitored thing: APM app, host, browser app, workload...
type Entity struct {
	GUID   string              `json:"guid"`
	Name   string              `json:"name"`
	Type   string              `json:"type"`   // APM_APPLICATION_ENTITY, HOST_ENTITY, BROWSER_APPLICATION_ENTITY...
	Domain string              `json:"domain"` // APM, INFRA, BROWSER...
	Tags   map[string][]string `json:"tags,omitempty"`
	// Permalink is the New Relic UI link to the entity (used by `compare`).
	Permalink string `json:"permalink,omitempty"`
}

type Dashboard struct {
	GUID        string     `json:"guid"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Pages       []Page     `json:"pages"`
	Variables   []Variable `json:"variables,omitempty"`
	// Permalink is the New Relic UI link to the dashboard (used by `compare`).
	Permalink string `json:"permalink,omitempty"`
}

type Page struct {
	GUID        string   `json:"guid"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Widgets     []Widget `json:"widgets"`
}

type Widget struct {
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Visualization string          `json:"visualization"` // e.g. viz.line, viz.billboard, viz.markdown
	Layout        Layout          `json:"layout"`
	Queries       []Query         `json:"queries,omitempty"`
	Markdown      string          `json:"markdown,omitempty"`
	RawConfig     json.RawMessage `json:"rawConfiguration,omitempty"` // thresholds, units, etc. kept verbatim
}

type Layout struct {
	Column int `json:"column"`
	Row    int `json:"row"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Query struct {
	AccountIDs []int64 `json:"accountIds,omitempty"`
	NRQL       string  `json:"nrql"`
}

// Variable is a dashboard template variable.
type Variable struct {
	Name                string   `json:"name"`
	Title               string   `json:"title,omitempty"`
	Type                string   `json:"type"` // NRQL, ENUM, STRING
	NRQL                string   `json:"nrql,omitempty"`
	Options             []string `json:"options,omitempty"`
	Default             []string `json:"default,omitempty"`
	MultiSelect         bool     `json:"multiSelect,omitempty"`
	ReplacementStrategy string   `json:"replacementStrategy,omitempty"`
}

type AlertPolicy struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	IncidentPreference string `json:"incidentPreference,omitempty"`
}

// AlertRule is one NRQL alert condition.
type AlertRule struct {
	ID          string `json:"id"`
	PolicyID    string `json:"policyId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Type        string `json:"type"` // STATIC | BASELINE | OUTLIER
	NRQL        string `json:"nrql"`

	Terms []Threshold `json:"terms"`

	// Signal settings, all in seconds unless noted.
	AggregationWindow int    `json:"aggregationWindow,omitempty"`
	AggregationMethod string `json:"aggregationMethod,omitempty"` // EVENT_FLOW | EVENT_TIMER | CADENCE
	AggregationDelay  int    `json:"aggregationDelay,omitempty"`
	AggregationTimer  int    `json:"aggregationTimer,omitempty"`
	SlideBy           int    `json:"slideBy,omitempty"`

	// Loss of signal.
	ExpirationDuration          int  `json:"expirationDuration,omitempty"`
	OpenViolationOnExpiration   bool `json:"openViolationOnExpiration,omitempty"`
	CloseViolationsOnExpiration bool `json:"closeViolationsOnExpiration,omitempty"`

	BaselineDirection string `json:"baselineDirection,omitempty"` // UPPER_ONLY | LOWER_ONLY | UPPER_AND_LOWER

	// FillOption says what New Relic evaluates for a bucket with no data:
	// NONE | STATIC | LAST_VALUE (FillValue is the static value).
	FillOption string   `json:"fillOption,omitempty"`
	FillValue  *float64 `json:"fillValue,omitempty"`
	// ViolationTimeLimitSeconds closes a violation after this long (New Relic then
	// opens a new one and notifies again).
	ViolationTimeLimitSeconds int    `json:"violationTimeLimitSeconds,omitempty"`
	RunbookURL                string `json:"runbookUrl,omitempty"`
}

type Threshold struct {
	Priority             string  `json:"priority"` // CRITICAL | WARNING
	Operator             string  `json:"operator"` // ABOVE | BELOW | EQUALS | ABOVE_OR_EQUALS | BELOW_OR_EQUALS | NOT_EQUALS
	Value                float64 `json:"value"`
	ThresholdDuration    int     `json:"thresholdDuration"`              // seconds
	ThresholdOccurrences string  `json:"thresholdOccurrences,omitempty"` // ALL | AT_LEAST_ONCE
}

// Workflow routes issues from policies to notification targets.
type Workflow struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Enabled   bool     `json:"enabled"`
	PolicyIDs []string `json:"policyIds,omitempty"`
	TargetIDs []string `json:"targetIds,omitempty"` // NotifyTarget.ID
	// Filters are the issuesFilter predicates other than "policy is X": priority,
	// condition name, tags, state... A workflow only notifies for issues that
	// match all of them.
	Filters []WorkflowFilter `json:"filters,omitempty"`
}

// WorkflowFilter is one issuesFilter predicate of a workflow.
type WorkflowFilter struct {
	Attribute string   `json:"attribute"`
	Operator  string   `json:"operator,omitempty"`
	Values    []string `json:"values,omitempty"`
}

// NotifyTarget is a channel resolved with its destination.
type NotifyTarget struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`    // EMAIL | WEBHOOK | SLACK | PAGERDUTY | OTHER
	Address string `json:"address"` // email address or URL (empty if not exposed)
	// Via lists the workflow filters that gate this target for one policy. It is
	// filled in per policy during translation, not by discovery.
	Via []WorkflowFilter `json:"-"`
}
