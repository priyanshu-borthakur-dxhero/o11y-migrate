package assess

import (
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	tdd "o11y-migrate/internal/translate/datadog"
)

// Card is one headline number.
type Card struct {
	Label string
	Value int
}

// Cards returns the headline numbers.
func (a *Assessment) Cards() []Card {
	c := a.Counts
	cards := []Card{
		{"APM services", c.Services}, {"Hosts", c.Hosts}, {"Browser apps", c.BrowserApps},
		{"Dashboards", c.Dashboards}, {"Widgets", c.Widgets},
		{"Alert policies", c.Policies}, {"Alert conditions", c.Conditions},
		{"Workflows", c.Workflows}, {"Destinations", c.Destinations},
	}
	if c.Workloads > 0 {
		cards = append(cards, Card{"Workloads", c.Workloads})
	}
	if c.OtherEntities > 0 {
		cards = append(cards, Card{"Other entities", c.OtherEntities})
	}
	return cards
}

var htmlFuncs = template.FuncMap{
	"statusClass": func(s tdd.Status) string {
		switch BucketOf(s) {
		case BucketAuto:
			return "st-auto"
		case BucketManual:
			return "st-manual"
		}
		return "st-review"
	},
	"pct": func(n, total int) string {
		if total == 0 {
			return "0%"
		}
		return fmt.Sprintf("%.1f%%", float64(n)*100/float64(total))
	},
	"num1":  func(f float64) string { return fmt.Sprintf("%.1f", f) },
	"join":  func(sep string, s []string) string { return strings.Join(s, sep) },
	"blk":   BlockerLabels,
	"yesno": yesNo,
	"ts": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	},
}

var pageTmpl = template.Must(template.New("assessment").Funcs(htmlFuncs).Parse(pageTemplate))

// HTML writes the self-contained HTML assessment to w. Every value is
// escaped by html/template; the page has no script and loads nothing.
func (a *Assessment) HTML(w io.Writer) error {
	if err := pageTmpl.Execute(w, a); err != nil {
		return fmt.Errorf("assess: render html: %w", err)
	}
	return nil
}

const pageTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>Migration assessment</title>
<style>
:root {
  --bg: #ffffff; --fg: #1b1f24; --muted: #5b6573; --line: #d8dee4;
  --card: #f5f7fa; --accent: #5b3fd1; --code: #eef1f5;
  --auto: #1a7f37; --auto-bg: #dcf5e1; --review: #9a6700; --review-bg: #fff1c2; --manual: #b42318; --manual-bg: #fde0dc;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0f1318; --fg: #e6e9ee; --muted: #9aa5b4; --line: #2b333d;
    --card: #171d25; --accent: #a99bff; --code: #1d242d;
    --auto: #56d364; --auto-bg: #12301a; --review: #e3b341; --review-bg: #3a2f0b; --manual: #ff8b80; --manual-bg: #3d1713;
  }
}
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--fg); font: 15px/1.5 system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
main { max-width: 1280px; margin: 0 auto; padding: 24px 20px 64px; }
h1 { font-size: 1.7rem; margin: 0 0 4px; }
h2 { font-size: 1.25rem; margin: 36px 0 12px; padding-bottom: 6px; border-bottom: 1px solid var(--line); break-after: avoid; }
h3 { font-size: 1.05rem; margin: 20px 0 6px; break-after: avoid; }
.meta, .muted { color: var(--muted); }
.lead { font-size: 1.05rem; margin: 12px 0 20px; }
nav { margin: 16px 0 0; display: flex; flex-wrap: wrap; gap: 6px 16px; }
a { color: var(--accent); }
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 10px; }
.card { background: var(--card); border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; break-inside: avoid; }
.card b { display: block; font-size: 1.6rem; line-height: 1.2; }
.card span { color: var(--muted); font-size: .85rem; }
.scroll { overflow-x: auto; }
table { border-collapse: collapse; width: 100%; margin: 8px 0; }
th, td { text-align: left; vertical-align: top; padding: 5px 9px; border-bottom: 1px solid var(--line); }
th { font-size: .78rem; text-transform: uppercase; letter-spacing: .04em; color: var(--muted); white-space: nowrap; }
td.num, th.num { text-align: right; font-variant-numeric: tabular-nums; }
code, .mono { font-family: ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace; font-size: .85em; }
code { background: var(--code); padding: 1px 5px; border-radius: 4px; }
code.nrql { display: block; white-space: pre-wrap; word-break: break-word; padding: 5px 7px; margin: 0 0 4px; }
ul.list { margin: 0; padding-left: 16px; }
.wrap { word-break: break-word; }
.empty { color: var(--muted); font-style: italic; }
.on { color: var(--auto); font-weight: 600; }
.off { color: var(--review); font-weight: 600; }
.st { display: inline-block; padding: 1px 8px; border-radius: 10px; font-size: .8rem; font-weight: 600; white-space: nowrap; }
.st-auto { color: var(--auto); background: var(--auto-bg); }
.st-review { color: var(--review); background: var(--review-bg); }
.st-manual { color: var(--manual); background: var(--manual-bg); }
.n-auto { color: var(--auto); font-weight: 600; }
.n-review { color: var(--review); font-weight: 600; }
.n-manual { color: var(--manual); font-weight: 600; }
.bar { display: flex; width: 100%; min-width: 120px; height: 12px; border-radius: 6px; overflow: hidden; background: var(--line); }
.bar span { display: block; height: 100%; }
.bar .b-auto { background: var(--auto); }
.bar .b-review { background: #d4a72c; }
.bar .b-manual { background: var(--manual); }
.note { border: 1px dashed var(--line); border-radius: 8px; padding: 10px 14px; background: var(--card); margin: 8px 0; }
footer { margin-top: 48px; color: var(--muted); font-size: .85rem; }
@page { size: A4 landscape; margin: 12mm; }
@media print {
  :root { --bg: #fff; --fg: #111; --muted: #444; --line: #bbb; --card: #f3f3f3; --accent: #1a3fa0; --code: #f0f0f0;
    --auto: #14692d; --auto-bg: #dcf5e1; --review: #7d5200; --review-bg: #fff1c2; --manual: #9b1c12; --manual-bg: #fde0dc; }
  body { font-size: 10pt; line-height: 1.35; -webkit-print-color-adjust: exact; print-color-adjust: exact; }
  main { max-width: none; padding: 0; }
  nav { display: none; }
  .scroll { overflow: visible; }
  h2 { margin-top: 18px; }
  table { font-size: 9pt; }
  tr, .card, .note { break-inside: avoid; page-break-inside: avoid; }
  thead { display: table-header-group; }
  th, td { padding: 3px 6px; }
  a { color: inherit; text-decoration: none; }
  .detail { break-before: page; }
  footer { margin-top: 16px; }
}
</style>
</head>
<body>
<main>
<header>
<h1>Migration assessment</h1>
<div class="meta">Source: {{if .Account.Source}}{{.Account.Source}}{{else}}unknown{{end}}{{if .Account.Region}} · region {{.Account.Region}}{{end}}{{if .Account.ID}} · account {{.Account.ID}}{{end}}{{if not .Account.CapturedAt.IsZero}} · captured {{ts .Account.CapturedAt}}{{end}}</div>
<div class="meta">Mapping catalog: {{.Account.CatalogSource}}{{if .Account.ToolVersion}} · migrate {{.Account.ToolVersion}}{{end}}{{if not .Account.GeneratedAt.IsZero}} · generated {{ts .Account.GeneratedAt}}{{end}}</div>
<nav>
<a href="#summary">Summary</a>
<a href="#readiness">Readiness</a>
<a href="#effort">Effort</a>
<a href="#blockers">Blockers</a>
<a href="#not-assessed">Not assessed</a>
<a href="#entities">Entities</a>
<a href="#dashboards">Dashboards</a>
<a href="#widgets">Widgets</a>
<a href="#conditions">Alert conditions</a>
<a href="#policies">Policies and workflows</a>
<a href="#destinations">Destinations</a>
</nav>
</header>

<section id="summary">
<h2>Summary</h2>
<p class="lead">Stage 1 of the migration: what exists in the New Relic account, how much of it the tool converts without help, and what is left for a consultant. Statuses come from the same translation as <code>migrate plan</code>.</p>
<div class="cards">
{{range .Cards}}<div class="card"><b>{{.Value}}</b><span>{{.Label}}</span></div>
{{end}}</div>
</section>

<section id="readiness">
<h2>Readiness</h2>
<div class="scroll"><table>
<thead><tr><th>Category</th><th class="num">Total</th><th class="num">Auto</th><th class="num">Review</th><th class="num">Manual</th><th style="width:30%">Share</th></tr></thead>
<tbody>
{{range .Readiness}}<tr><td>{{.Category}}</td><td class="num">{{.Total}}</td><td class="num n-auto">{{.Auto}}</td><td class="num n-review">{{.Review}}</td><td class="num n-manual">{{.Manual}}</td>
<td>{{if .Total}}<div class="bar" title="auto {{.Auto}}, review {{.Review}}, manual {{.Manual}}"><span class="b-auto" style="width:{{pct .Auto .Total}}"></span><span class="b-review" style="width:{{pct .Review .Total}}"></span><span class="b-manual" style="width:{{pct .Manual .Total}}"></span></div>{{else}}<span class="muted">nothing found</span>{{end}}</td></tr>
{{end}}</tbody>
</table></div>
<p class="muted"><b>Auto</b>: converts as is. <b>Review</b>: auto_warn (an approximation) or auto_ddsql (a DDSQL draft that is added to Datadog by hand); a human checks it. <b>Manual</b>: a human does the work.</p>
</section>

<section id="effort">
<h2>Effort estimate</h2>
<div class="scroll"><table>
<thead><tr><th>Category</th><th class="num">Items</th><th class="num">auto</th><th class="num">auto_warn</th><th class="num">auto_ddsql</th><th class="num">manual</th><th class="num">Minutes</th><th class="num">Hours</th></tr></thead>
<tbody>
{{range .Effort.Lines}}<tr><td>{{.Category}}</td><td class="num">{{.Items}}</td><td class="num">{{.Auto}}</td><td class="num">{{.AutoWarn}}</td><td class="num">{{.AutoDDSQL}}</td><td class="num">{{.Manual}}</td><td class="num">{{num1 .Minutes}}</td><td class="num">{{num1 .Hours}}</td></tr>
{{end}}<tr><td><b>Total</b></td><td></td><td></td><td></td><td></td><td></td><td class="num"><b>{{num1 .Effort.Minutes}}</b></td><td class="num"><b>{{num1 .Effort.Hours}}</b></td></tr>
</tbody>
</table></div>
<h3>Weights</h3>
<div class="scroll"><table style="width:auto">
<thead><tr><th>Status</th><th class="num">Minutes per item</th></tr></thead>
<tbody>
<tr><td>auto</td><td class="num">{{num1 .Effort.Weights.Auto}}</td></tr>
<tr><td>auto_warn</td><td class="num">{{num1 .Effort.Weights.AutoWarn}}</td></tr>
<tr><td>auto_ddsql</td><td class="num">{{num1 .Effort.Weights.AutoDDSQL}}</td></tr>
<tr><td>manual</td><td class="num">{{num1 .Effort.Weights.Manual}}</td></tr>
</tbody>
</table></div>
<p class="muted">Review-time weights from the mapping catalog (<code>defaults.assessment.minutes</code>; override them with <code>--mapping</code>). They estimate consultant time per item, not tool run time. Entities, policies, workflows and destinations are not weighted.</p>
</section>

<section id="blockers">
<h2>Top blockers</h2>
{{if .Blockers}}<div class="scroll"><table>
<thead><tr><th>Cause</th><th class="num">Blocks</th><th class="num">Widgets</th><th class="num">Conditions</th><th>Examples</th><th>What to do</th></tr></thead>
<tbody>
{{range .TopBlockers 10}}<tr><td class="wrap">{{.Label}}</td><td class="num"><b>{{.Total}}</b></td><td class="num">{{.Widgets}}</td><td class="num">{{.Conditions}}</td><td class="wrap">{{join "; " .Examples}}</td><td class="wrap">{{.Remedy}}</td></tr>
{{end}}</tbody>
</table></div>
{{if gt (len .Blockers) 10}}<p class="muted">{{len .Blockers}} causes in total; all are listed in the Excel workbook (sheet Blockers).</p>{{end}}
{{else}}<p class="empty">No manual items: every widget and condition converts automatically or with a review.</p>{{end}}
</section>

<section id="not-assessed">
<h2>Not assessed</h2>
<p class="muted">These are not read by <code>migrate discover</code>, so the scope above does not include them. The consultant has to cover them with the customer.</p>
<div class="scroll"><table>
<thead><tr><th>Item</th><th>Note</th></tr></thead>
<tbody>
{{range .NotAssessed}}<tr><td>{{.Item}}</td><td class="wrap">{{.Note}}</td></tr>
{{end}}</tbody>
</table></div>
</section>

<section id="entities" class="detail">
<h2>Entities</h2>
{{if .Entities}}<div class="scroll"><table>
<thead><tr><th>Name</th><th>Kind</th><th>Language</th><th>Agent</th><th>Environment</th><th>Key tags</th><th>Entity type</th><th>GUID</th></tr></thead>
<tbody>
{{range .Entities}}<tr><td class="wrap">{{if .Permalink}}<a href="{{.Permalink}}">{{.Name}}</a>{{else}}{{.Name}}{{end}}</td><td>{{.Kind}}</td><td>{{.Language}}</td><td>{{.AgentVersion}}</td><td>{{.Env}}</td><td class="wrap">{{.KeyTags}}</td><td><span class="mono wrap">{{.Type}}</span></td><td><span class="mono wrap">{{.GUID}}</span></td></tr>
{{end}}</tbody>
</table></div>
<p class="muted">Dashboards are listed in their own section.</p>
{{else}}<p class="empty">No entities discovered.</p>{{end}}
</section>

<section id="dashboards">
<h2>Dashboards</h2>
{{if .Dashboards}}<div class="scroll"><table>
<thead><tr><th>Dashboard</th><th>Status</th><th class="num">Pages</th><th class="num">Widgets</th><th class="num">Variables</th><th class="num">Auto</th><th class="num">Review</th><th class="num">Manual</th></tr></thead>
<tbody>
{{range .Dashboards}}<tr><td class="wrap">{{if .Link}}<a href="{{.Link}}">{{.Name}}</a>{{else}}{{.Name}}{{end}}</td><td><span class="st {{statusClass .Status}}">{{.Status}}</span></td><td class="num">{{.Pages}}</td><td class="num">{{.Widgets}}</td><td class="num">{{.Variables}}</td><td class="num n-auto">{{.Auto}}</td><td class="num n-review">{{.Review}}</td><td class="num n-manual">{{.Manual}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No dashboards discovered.</p>{{end}}
</section>

<section id="widgets" class="detail">
<h2>Widgets</h2>
{{if .Widgets}}<div class="scroll"><table>
<thead><tr><th>Dashboard / page / widget</th><th>Type</th><th>NRQL</th><th>Event types</th><th>Status</th><th>Reasons</th></tr></thead>
<tbody>
{{range .Widgets}}<tr><td class="wrap"><b>{{.Title}}</b><div class="muted">{{.Dashboard}} / {{.Page}}</div></td><td><span class="mono">{{.Viz}}</span></td><td>{{if .NRQL}}<code class="nrql">{{.NRQL}}</code>{{end}}</td><td class="wrap">{{join ", " .EventTypes}}</td><td><span class="st {{statusClass .Status}}">{{.Status}}</span></td><td class="wrap">{{if .Blockers}}<div><b>{{blk .Blockers}}</b></div>{{end}}{{if .Reasons}}<ul class="list">{{range .Reasons}}<li>{{.}}</li>{{end}}</ul>{{end}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No widgets.</p>{{end}}
</section>

<section id="conditions" class="detail">
<h2>Alert conditions</h2>
{{if .Conditions}}<div class="scroll"><table>
<thead><tr><th>Policy / condition</th><th>Type</th><th>State</th><th>NRQL</th><th>Thresholds</th><th>Workflows</th><th>Status</th><th>Reasons</th></tr></thead>
<tbody>
{{range .Conditions}}<tr><td class="wrap"><b>{{.Name}}</b><div class="muted">{{.Policy}}</div></td><td>{{.Type}}</td><td>{{if .Enabled}}<span class="on">enabled</span>{{else}}<span class="off">disabled</span>{{end}}</td><td><code class="nrql">{{.NRQL}}</code>{{if .EventTypes}}<div class="muted">reads {{join ", " .EventTypes}}</div>{{end}}</td><td>{{if .Thresholds}}<ul class="list">{{range .Thresholds}}<li>{{.}}</li>{{end}}</ul>{{else}}<span class="muted">none</span>{{end}}</td><td class="wrap">{{if .Workflows}}{{join ", " .Workflows}}{{else}}<span class="muted">none</span>{{end}}</td><td><span class="st {{statusClass .Status}}">{{.Status}}</span></td><td class="wrap">{{if .Blockers}}<div><b>{{blk .Blockers}}</b></div>{{end}}{{if .Reasons}}<ul class="list">{{range .Reasons}}<li>{{.}}</li>{{end}}</ul>{{end}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No alert conditions discovered.</p>{{end}}
</section>

<section id="policies">
<h2>Policies and workflows</h2>
<h3>Alert policies</h3>
{{if .Policies}}<div class="scroll"><table>
<thead><tr><th>Policy</th><th>Incident preference</th><th class="num">Conditions</th><th class="num">Auto</th><th class="num">Review</th><th class="num">Manual</th><th>Workflows</th></tr></thead>
<tbody>
{{range .Policies}}<tr><td class="wrap">{{.Name}}</td><td>{{.IncidentPreference}}</td><td class="num">{{.Conditions}}</td><td class="num n-auto">{{.Auto}}</td><td class="num n-review">{{.Review}}</td><td class="num n-manual">{{.Manual}}</td><td class="wrap">{{join ", " .Workflows}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No alert policies discovered.</p>{{end}}
<h3>Workflows</h3>
{{if .Workflows}}<div class="scroll"><table>
<thead><tr><th>Workflow</th><th>State</th><th>Policies</th><th>Destinations</th><th>Filters</th></tr></thead>
<tbody>
{{range .Workflows}}<tr><td class="wrap">{{.Name}}</td><td>{{if .Enabled}}<span class="on">enabled</span>{{else}}<span class="off">disabled</span>{{end}}</td><td class="wrap">{{join ", " .Policies}}</td><td class="wrap">{{join ", " .Destinations}}</td><td class="wrap">{{join "; " .Filters}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No workflows discovered.</p>{{end}}
</section>

<section id="destinations">
<h2>Destinations</h2>
{{if .Destinations}}<div class="scroll"><table>
<thead><tr><th>Name</th><th>Kind</th><th>Address</th><th>Workflows</th></tr></thead>
<tbody>
{{range .Destinations}}<tr><td class="wrap">{{.Name}}</td><td>{{.Kind}}</td><td><span class="mono wrap">{{.Address}}</span></td><td class="wrap">{{join ", " .Workflows}}</td></tr>
{{end}}</tbody>
</table></div>
<p class="muted">Webhook URLs are shortened to scheme, host and first path segment; query strings, user info and token-like values are hidden.</p>
{{else}}<p class="empty">No destinations discovered.</p>{{end}}
</section>

<footer>Generated by o11y-migrate (<code>migrate assess</code>). This file is self-contained: it loads nothing from the network.</footer>
</main>
</body>
</html>
`
