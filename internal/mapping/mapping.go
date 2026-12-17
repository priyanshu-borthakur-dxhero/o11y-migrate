// Package mapping holds the YAML catalog that maps New Relic event types,
// attributes and NRQL aggregation functions to Datadog metrics, tags, log/RUM
// facets and monitor settings. The catalog is data: a migration extends it
// with an override file instead of changing Go code.
//
//	cat, err := mapping.Default()                       // embedded default.yaml
//	cat, err := mapping.LoadFileWithOverride("my.yaml") // default + user override
//
// Override semantics: the override document is deep-merged onto the default
// one before decoding. Mappings merge key by key (so you can add one attribute
// to one event), scalars and lists replace. The merged document is decoded
// strictly: unknown keys are errors, so a typo never silently falls back.
//
// Event definitions can inherit with "extends: <Event>". Resolution copies
// every field the child leaves empty and merges the attribute maps.
package mapping

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"o11y-migrate/internal/config"
)

//go:embed default.yaml
var defaultYAML []byte

// DefaultYAML returns the embedded default catalog document.
func DefaultYAML() []byte { return append([]byte(nil), defaultYAML...) }

// Kinds of NR event types the catalog knows how to translate.
const (
	KindAPM   = "apm"   // APM trace metrics (query alert)
	KindInfra = "infra" // host/system metrics (query alert)
	KindLogs  = "logs"  // Datadog Logs (log alert)
	KindRUM   = "rum"   // Datadog RUM (rum alert)
)

// Aggregation forms.
const (
	FormSimple      = "simple"
	FormPercentile  = "percentile"
	FormRate        = "rate"
	FormApdex       = "apdex"
	FormFilter      = "filter"
	FormPercentage  = "percentage"
	FormUnsupported = "unsupported"
)

// Catalog is the whole mapping document.
type Catalog struct {
	Version      int                     `yaml:"version"`
	Defaults     Defaults                `yaml:"defaults"`
	APM          APM                     `yaml:"apm"`
	Events       map[string]*Event       `yaml:"events"`
	Aggregations map[string]*Aggregation `yaml:"aggregations"`
}

// Defaults are monitor-wide settings.
type Defaults struct {
	Team              string  `yaml:"team"`
	RequireFullWindow bool    `yaml:"require_full_window"`
	IncludeTags       bool    `yaml:"include_tags"`
	RenotifyInterval  int     `yaml:"renotify_interval"`
	LogsIndex         string  `yaml:"logs_index"`
	SearchPercentiles []int   `yaml:"search_percentiles"`
	Anomaly           Anomaly `yaml:"anomaly"`
	AllowedWindowMins []int   `yaml:"allowed_window_minutes"`
	// Assessment holds the settings of `migrate assess`; it does not change any
	// translation.
	Assessment Assessment `yaml:"assessment"`
}

// Assessment configures the effort estimate of `migrate assess`.
type Assessment struct {
	Minutes AssessmentMinutes `yaml:"minutes"`
}

// AssessmentMinutes are review-time weights: the minutes a consultant is
// assumed to need per item, by translation status. They estimate human effort,
// not tool run time.
type AssessmentMinutes struct {
	Auto      float64 `yaml:"auto"`
	AutoWarn  float64 `yaml:"auto_warn"`
	AutoDDSQL float64 `yaml:"auto_ddsql"`
	Manual    float64 `yaml:"manual"`
}

// Anomaly configures baseline -> anomalies() translation.
type Anomaly struct {
	Algorithm        string  `yaml:"algorithm"`
	EvalWindow       string  `yaml:"eval_window"`
	DefaultBounds    float64 `yaml:"default_bounds"`
	CountDefaultZero bool    `yaml:"count_default_zero"`
	Seasonality      string  `yaml:"seasonality"`
}

// APM holds trace-metric settings.
type APM struct {
	DefaultOperation string             `yaml:"default_operation"`
	Percentiles      []int              `yaml:"percentiles"`
	Services         map[string]Service `yaml:"services"`
}

// Service is a per-service override.
type Service struct {
	Operation string `yaml:"operation"`
}

// DDSQLSource says how to read an event type with DDSQL.
type DDSQLSource struct {
	Function string `yaml:"function"` // dd.spans | dd.logs | dd.rum
	Filter   string `yaml:"filter"`   // fixed filter => argument
}

// Event maps one NR event type.
type Event struct {
	Kind              string `yaml:"kind"`
	Description       string `yaml:"description"`
	Extends           string `yaml:"extends"`
	CountMetric       string `yaml:"count_metric"`
	ErrorsMetric      string `yaml:"errors_metric"`
	ApdexMetric       string `yaml:"apdex_metric"`
	ErrorAttribute    string `yaml:"error_attribute"`
	DurationAttribute string `yaml:"duration_attribute"`
	ErrorsOnly        bool   `yaml:"errors_only"`
	HeartbeatMetric   string `yaml:"heartbeat_metric"`
	UniqueMetric      string `yaml:"unique_metric"`
	// EntityAttribute and EntityCountMetric make uniqueCount(<EntityAttribute>) an
	// exact count: the metric reports 1 per entity, so sum:<metric>{scope} by
	// {facet tags} is the number of entities and works with a FACET (unique_metric
	// cannot split per facet). Set both or neither; the count wins over unique_metric.
	EntityAttribute   string                `yaml:"entity_attribute"`
	EntityCountMetric string                `yaml:"entity_count_metric"`
	ScopeTags         []string              `yaml:"scope_tags"` // "tag:value" terms added to every metric scope of the event
	Operation         string                `yaml:"operation"`  // fixed <op> of the trace metrics (else from the service)
	Query             string                `yaml:"query"`      // fixed log/RUM search prefix
	PassthroughPrefix string                `yaml:"passthrough_prefix"`
	DDSQL             DDSQLSource           `yaml:"ddsql"`
	Attributes        map[string]*Attribute `yaml:"attributes"`

	Name string `yaml:"-"` // event type name (map key)
}

// Attribute maps one NR attribute. A dimension has Tag; a measure has Metric
// (a metric name for apm/infra, a facet for logs/rum).
type Attribute struct {
	Tag    string `yaml:"tag"`
	Metric string `yaml:"metric"`
	// Metrics makes the attribute an arithmetic of several Datadog metrics: the
	// map is placeholder name -> metric, and Expr combines the placeholders
	// ("{total} - {usable}"). Mutually exclusive with Metric and with {m}. Each
	// metric is queried with the same aggregator, scope and group-by.
	Metrics map[string]string `yaml:"metrics"`
	Expr    string            `yaml:"expr"` // metric transform, {m} is the aggregated metric
	// Decreasing marks an Expr that falls as {m} rises (100 - {m}). New Relic's
	// max/min of the attribute then are the Datadog metric's min/max, so the
	// translator swaps max and min on the metric query. Requires Expr.
	Decreasing bool `yaml:"decreasing"`
	// Warn is a reason the translator adds (as a warn:) whenever the attribute
	// is used to filter, group or aggregate.
	Warn string `yaml:"warn"`
	// Space forces the Datadog space aggregator (avg|sum|min|max) of the attribute's
	// metric(s) whatever the NRQL function is; the function still drives the time
	// and scalar aggregation (average(runningPods) over a metric split per series:
	// space: sum gives sum:<metric> read with an avg time aggregator).
	Space       string              `yaml:"space"`
	Multiply    float64             `yaml:"multiply"` // NR value * Multiply = Datadog value
	Divide      float64             `yaml:"divide"`   // NR value / Divide = Datadog value
	Unit        string              `yaml:"unit"`
	Values      map[string][]string `yaml:"values"`
	DDSQL       string              `yaml:"ddsql"` // DDSQL column
	Unsupported string              `yaml:"unsupported"`
}

// placeholderRe matches the {name} placeholders of an Expr.
var placeholderRe = regexp.MustCompile(`\{([^{}]*)\}`)

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ExprNames lists the distinct {name} placeholders of expr in order of first
// appearance.
func ExprNames(expr string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range placeholderRe.FindAllStringSubmatch(expr, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// Operand is one metric of a multi-metric attribute.
type Operand struct {
	Name   string // placeholder name in Expr
	Metric string // Datadog metric
}

// Operands returns the metrics of a multi-metric attribute in order of first
// appearance in Expr; nil for any other attribute.
func (a *Attribute) Operands() []Operand {
	if a == nil || len(a.Metrics) == 0 {
		return nil
	}
	var out []Operand
	for _, n := range ExprNames(a.Expr) {
		if m, ok := a.Metrics[n]; ok {
			out = append(out, Operand{Name: n, Metric: m})
		}
	}
	return out
}

// IsMeasure reports whether the attribute maps to one or several metrics.
func (a *Attribute) IsMeasure() bool {
	return a != nil && (a.Metric != "" || len(a.Metrics) > 0)
}

// ToDD converts an NR-side number to the Datadog unit.
func (a *Attribute) ToDD(v float64) float64 {
	if a == nil {
		return v
	}
	if a.Multiply != 0 {
		v *= a.Multiply
	}
	if a.Divide != 0 {
		v /= a.Divide
	}
	return v
}

// Scaled reports whether ToDD changes values.
func (a *Attribute) Scaled() bool {
	return a != nil && (a.Multiply != 0 && a.Multiply != 1 || a.Divide != 0 && a.Divide != 1)
}

// Aggregation maps one NRQL function.
type Aggregation struct {
	Form       string   `yaml:"form"`
	Space      string   `yaml:"space"`
	Time       string   `yaml:"time"`
	Additive   bool     `yaml:"additive"`
	Rollup     string   `yaml:"rollup"`
	Modifier   string   `yaml:"modifier"`
	DDSQL      string   `yaml:"ddsql"`
	Percentile int      `yaml:"percentile"`
	Kinds      []string `yaml:"kinds"` // restrict to these event kinds; empty = all
	Reason     string   `yaml:"reason"`

	Name string `yaml:"-"`
}

// Supports reports whether the function can be used with an event kind.
func (a *Aggregation) Supports(kind string) bool {
	if len(a.Kinds) == 0 {
		return true
	}
	for _, k := range a.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Default returns the embedded default catalog.
func Default() (*Catalog, error) { return Load(bytes.NewReader(defaultYAML)) }

// MustDefault is Default that panics; the embedded file is covered by tests.
func MustDefault() *Catalog {
	c, err := Default()
	if err != nil {
		panic(err)
	}
	return c
}

// Load decodes and resolves a standalone catalog (no default merged in).
func Load(r io.Reader) (*Catalog, error) {
	var c Catalog
	if err := config.DecodeStrict(r, &c); err != nil {
		return nil, fmt.Errorf("mapping: %w", err)
	}
	if err := c.resolve(); err != nil {
		return nil, err
	}
	return &c, nil
}

// LoadFile loads a standalone catalog from a file.
func LoadFile(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mapping: %w", err)
	}
	return Load(bytes.NewReader(b))
}

// LoadWithOverride merges override on top of the embedded default.
func LoadWithOverride(override io.Reader) (*Catalog, error) {
	b, err := io.ReadAll(override)
	if err != nil {
		return nil, fmt.Errorf("mapping: %w", err)
	}
	merged, err := mergeYAML(defaultYAML, b)
	if err != nil {
		return nil, err
	}
	return Load(bytes.NewReader(merged))
}

// LoadFileWithOverride merges the override file at path onto the default.
// An empty path returns the default.
func LoadFileWithOverride(path string) (*Catalog, error) {
	if path == "" {
		return Default()
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("mapping: %w", err)
	}
	defer f.Close()
	return LoadWithOverride(f)
}

// mergeYAML deep-merges override onto base at the YAML node level and returns
// the merged document.
func mergeYAML(base, override []byte) ([]byte, error) {
	var b, o yaml.Node
	if err := yaml.Unmarshal(base, &b); err != nil {
		return nil, fmt.Errorf("mapping: base: %w", err)
	}
	if err := yaml.Unmarshal(override, &o); err != nil {
		return nil, fmt.Errorf("mapping: override: %w", err)
	}
	if o.Kind == 0 { // empty override
		return base, nil
	}
	if b.Kind != yaml.DocumentNode || o.Kind != yaml.DocumentNode || len(b.Content) == 0 || len(o.Content) == 0 {
		return nil, errors.New("mapping: override must be a YAML mapping")
	}
	if o.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("mapping: override must be a YAML mapping at the top level")
	}
	b.Content[0] = mergeNode(b.Content[0], o.Content[0])
	out, err := yaml.Marshal(&b)
	if err != nil {
		return nil, fmt.Errorf("mapping: merge: %w", err)
	}
	return out, nil
}

func mergeNode(base, over *yaml.Node) *yaml.Node {
	if base.Kind != yaml.MappingNode || over.Kind != yaml.MappingNode {
		return over // scalars, sequences and type changes replace
	}
	for i := 0; i+1 < len(over.Content); i += 2 {
		k, v := over.Content[i], over.Content[i+1]
		found := false
		for j := 0; j+1 < len(base.Content); j += 2 {
			if base.Content[j].Value == k.Value {
				base.Content[j+1] = mergeNode(base.Content[j+1], v)
				found = true
				break
			}
		}
		if !found {
			base.Content = append(base.Content, k, v)
		}
	}
	return base
}

func (c *Catalog) resolve() error {
	if c.Version != 1 {
		return fmt.Errorf("mapping: unsupported catalog version %d (want 1)", c.Version)
	}
	for name, e := range c.Events {
		if e == nil {
			return fmt.Errorf("mapping: event %q is empty", name)
		}
		e.Name = name
	}
	// Resolve extends with cycle detection.
	done := map[string]bool{}
	var resolve func(name string, stack []string) error
	resolve = func(name string, stack []string) error {
		e := c.Events[name]
		if done[name] {
			return nil
		}
		for _, s := range stack {
			if s == name {
				return fmt.Errorf("mapping: event %q extends itself via %s", name, strings.Join(append(stack, name), " -> "))
			}
		}
		if e.Extends != "" {
			p, ok := c.Events[e.Extends]
			if !ok {
				return fmt.Errorf("mapping: event %q extends unknown event %q", name, e.Extends)
			}
			if err := resolve(e.Extends, append(stack, name)); err != nil {
				return err
			}
			inheritEvent(e, p)
		}
		done[name] = true
		return nil
	}
	names := make([]string, 0, len(c.Events))
	for n := range c.Events {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := resolve(n, nil); err != nil {
			return err
		}
	}
	for _, n := range names {
		if err := c.validateEvent(c.Events[n]); err != nil {
			return err
		}
	}
	for name, a := range c.Aggregations {
		if a == nil {
			return fmt.Errorf("mapping: aggregation %q is empty", name)
		}
		a.Name = name
		switch a.Form {
		case FormSimple, FormPercentile, FormRate, FormApdex, FormFilter, FormPercentage, FormUnsupported:
		default:
			return fmt.Errorf("mapping: aggregation %q has unknown form %q", name, a.Form)
		}
		if a.Form == FormUnsupported && a.Reason == "" {
			return fmt.Errorf("mapping: unsupported aggregation %q needs a reason", name)
		}
	}
	if c.Defaults.Team == "" {
		return errors.New("mapping: defaults.team is required")
	}
	if len(c.Defaults.AllowedWindowMins) == 0 {
		return errors.New("mapping: defaults.allowed_window_minutes is required")
	}
	return nil
}

func inheritEvent(e, p *Event) {
	if e.Kind == "" {
		e.Kind = p.Kind
	}
	if e.Description == "" {
		e.Description = p.Description
	}
	if e.CountMetric == "" {
		e.CountMetric = p.CountMetric
	}
	if e.ErrorsMetric == "" {
		e.ErrorsMetric = p.ErrorsMetric
	}
	if e.ApdexMetric == "" {
		e.ApdexMetric = p.ApdexMetric
	}
	if e.ErrorAttribute == "" {
		e.ErrorAttribute = p.ErrorAttribute
	}
	if e.DurationAttribute == "" {
		e.DurationAttribute = p.DurationAttribute
	}
	if e.HeartbeatMetric == "" {
		e.HeartbeatMetric = p.HeartbeatMetric
	}
	if e.ScopeTags == nil {
		e.ScopeTags = p.ScopeTags
	}
	if e.UniqueMetric == "" {
		e.UniqueMetric = p.UniqueMetric
	}
	if e.EntityAttribute == "" {
		e.EntityAttribute = p.EntityAttribute
	}
	if e.EntityCountMetric == "" {
		e.EntityCountMetric = p.EntityCountMetric
	}
	if e.Operation == "" {
		e.Operation = p.Operation
	}
	if e.Query == "" {
		e.Query = p.Query
	}
	if e.PassthroughPrefix == "" {
		e.PassthroughPrefix = p.PassthroughPrefix
	}
	if e.DDSQL.Function == "" {
		e.DDSQL.Function = p.DDSQL.Function
	}
	if e.DDSQL.Filter == "" {
		e.DDSQL.Filter = p.DDSQL.Filter
	}
	merged := map[string]*Attribute{}
	for k, v := range p.Attributes {
		merged[k] = v
	}
	for k, v := range e.Attributes {
		merged[k] = v
	}
	e.Attributes = merged
}

func (c *Catalog) validateEvent(e *Event) error {
	switch e.Kind {
	case KindAPM:
		if e.CountMetric == "" {
			return fmt.Errorf("mapping: apm event %q needs count_metric", e.Name)
		}
	case KindInfra, KindLogs, KindRUM:
	default:
		return fmt.Errorf("mapping: event %q has unknown kind %q", e.Name, e.Kind)
	}
	if (e.EntityAttribute == "") != (e.EntityCountMetric == "") {
		return fmt.Errorf("mapping: event %q: entity_attribute and entity_count_metric must be set together", e.Name)
	}
	if e.EntityAttribute != "" && e.Kind != KindInfra {
		return fmt.Errorf("mapping: event %q: entity_attribute and entity_count_metric are only for infra events", e.Name)
	}
	for an, a := range e.Attributes {
		if a == nil {
			return fmt.Errorf("mapping: event %q attribute %q is empty", e.Name, an)
		}
		switch a.Space {
		case "":
		case "avg", "sum", "min", "max":
			if !a.IsMeasure() {
				return fmt.Errorf("mapping: event %q attribute %q: space needs a metric or metrics", e.Name, an)
			}
		default:
			return fmt.Errorf("mapping: event %q attribute %q: space %q is not one of avg, sum, min, max", e.Name, an, a.Space)
		}
		if a.Multiply < 0 || a.Divide < 0 {
			return fmt.Errorf("mapping: event %q attribute %q: multiply/divide must be positive", e.Name, an)
		}
		if a.Multiply != 0 && a.Divide != 0 {
			return fmt.Errorf("mapping: event %q attribute %q: set multiply or divide, not both", e.Name, an)
		}
		if a.Decreasing && a.Expr == "" {
			return fmt.Errorf("mapping: event %q attribute %q: decreasing needs an expr", e.Name, an)
		}
		if a.Decreasing && a.Space != "" {
			return fmt.Errorf("mapping: event %q attribute %q: decreasing and space cannot be combined", e.Name, an)
		}
		if err := validateExpr(a); err != nil {
			return fmt.Errorf("mapping: event %q attribute %q: %w", e.Name, an, err)
		}
	}
	return nil
}

// validateExpr checks metric/metrics/expr: a single-metric expr uses only {m};
// a multi-metric attribute names every operand under metrics and uses exactly
// those names in expr.
func validateExpr(a *Attribute) error {
	if len(a.Metrics) == 0 {
		if a.Expr == "" {
			return nil
		}
		names := ExprNames(a.Expr)
		if len(names) == 0 {
			return errors.New("expr must contain {m}")
		}
		for _, n := range names {
			if n != "m" {
				return fmt.Errorf("expr placeholder {%s} needs a metrics map (a single-metric expr only uses {m})", n)
			}
		}
		return nil
	}
	if a.Metric != "" {
		return errors.New("metric and metrics are mutually exclusive")
	}
	if a.Tag != "" {
		return errors.New("a multi-metric attribute is a measure and cannot also have a tag")
	}
	if a.Decreasing {
		return errors.New("decreasing is not supported with metrics")
	}
	if a.Expr == "" {
		return errors.New("metrics needs an expr combining the placeholders")
	}
	for n, m := range a.Metrics {
		switch {
		case !identRe.MatchString(n):
			return fmt.Errorf("metrics name %q is not an identifier", n)
		case n == "m":
			return errors.New(`metrics name "m" is reserved for the single-metric {m} form`)
		case m == "":
			return fmt.Errorf("metrics %q has no metric name", n)
		}
	}
	used := map[string]bool{}
	for _, n := range ExprNames(a.Expr) {
		if n == "m" {
			return errors.New("{m} cannot be used with metrics; use the names listed under metrics")
		}
		if _, ok := a.Metrics[n]; !ok {
			return fmt.Errorf("expr references {%s}, which is not listed under metrics", n)
		}
		used[n] = true
	}
	for n := range a.Metrics {
		if !used[n] {
			return fmt.Errorf("metrics %q is not used in expr", n)
		}
	}
	return nil
}

// Event looks up an NR event type (exact name first, then case-insensitive).
func (c *Catalog) Event(name string) (*Event, bool) {
	if e, ok := c.Events[name]; ok {
		return e, true
	}
	for n, e := range c.Events {
		if strings.EqualFold(n, name) {
			return e, true
		}
	}
	return nil, false
}

// Aggregation looks up an NRQL function (case-insensitive).
func (c *Catalog) Aggregation(name string) (*Aggregation, bool) {
	if a, ok := c.Aggregations[name]; ok {
		return a, true
	}
	for n, a := range c.Aggregations {
		if strings.EqualFold(n, name) {
			return a, true
		}
	}
	return nil, false
}

// Attribute looks up an NR attribute of the event (exact, then case-insensitive).
func (e *Event) Attribute(name string) (*Attribute, bool) {
	if a, ok := e.Attributes[name]; ok {
		return a, true
	}
	for n, a := range e.Attributes {
		if strings.EqualFold(n, name) {
			return a, true
		}
	}
	return nil, false
}

// Operation returns the APM operation name for a service (the <op> in
// trace.<op>.hits), falling back to apm.default_operation.
func (c *Catalog) Operation(service string) string {
	if s, ok := c.APM.Services[service]; ok && s.Operation != "" {
		return s.Operation
	}
	return c.APM.DefaultOperation
}

// MetricName expands {op} in a metric template.
func MetricName(tmpl, op string) string { return strings.ReplaceAll(tmpl, "{op}", op) }
