package report

// pageTemplate is the whole report. It has no <script>, no external
// stylesheet, font or image, and a CSP that forbids loading anything.
const pageTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>Migration report</title>
<style>
:root {
  --bg: #ffffff; --fg: #1b1f24; --muted: #5b6573; --line: #d8dee4;
  --card: #f5f7fa; --accent: #5b3fd1; --ok: #1a7f37; --off: #9a6700;
  --code: #eef1f5;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0f1318; --fg: #e6e9ee; --muted: #9aa5b4; --line: #2b333d;
    --card: #171d25; --accent: #a99bff; --ok: #56d364; --off: #e3b341;
    --code: #1d242d;
  }
}
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--fg); font: 15px/1.5 system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
main { max-width: 1100px; margin: 0 auto; padding: 24px 20px 64px; }
h1 { font-size: 1.7rem; margin: 0 0 4px; }
h2 { font-size: 1.25rem; margin: 40px 0 12px; padding-bottom: 6px; border-bottom: 1px solid var(--line); }
h3 { font-size: 1.05rem; margin: 24px 0 6px; }
.meta, .muted { color: var(--muted); }
.lead { font-size: 1.05rem; margin: 12px 0 20px; }
nav { margin: 16px 0 0; display: flex; flex-wrap: wrap; gap: 6px 16px; }
a { color: var(--accent); }
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 10px; }
.card { background: var(--card); border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; }
.card b { display: block; font-size: 1.6rem; line-height: 1.2; }
.card span { color: var(--muted); font-size: .85rem; }
.scroll { overflow-x: auto; }
table { border-collapse: collapse; width: 100%; margin: 8px 0; }
th, td { text-align: left; vertical-align: top; padding: 6px 10px; border-bottom: 1px solid var(--line); }
th { font-size: .8rem; text-transform: uppercase; letter-spacing: .04em; color: var(--muted); white-space: nowrap; }
td.num, th.num { text-align: right; font-variant-numeric: tabular-nums; }
code, .mono { font-family: ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace; font-size: .85em; }
code { background: var(--code); padding: 1px 5px; border-radius: 4px; }
code.nrql { display: block; white-space: pre-wrap; word-break: break-word; padding: 6px 8px; }
ul.terms { margin: 0; padding-left: 16px; }
.on { color: var(--ok); font-weight: 600; }
.off { color: var(--off); font-weight: 600; }
.empty { color: var(--muted); font-style: italic; }
.placeholder { border: 1px dashed var(--line); border-radius: 8px; padding: 14px 16px; background: var(--card); }
footer { margin-top: 48px; color: var(--muted); font-size: .85rem; }
</style>
</head>
<body>
<main>
<header>
<h1>Migration report</h1>
<div class="meta">Source: {{if .Source}}{{.Source}}{{else}}unknown{{end}}{{if .Region}} · region {{.Region}}{{end}}{{if .AccountID}} · account {{.AccountID}}{{end}}{{if .Captured}} · captured {{.Captured}}{{end}}</div>
<nav>
<a href="#summary">Summary</a>
<a href="#entities">Entities</a>
<a href="#dashboards">Dashboards</a>
<a href="#alerts">Alert policies</a>
<a href="#notifications">Workflows and destinations</a>
<a href="#translation">Translation status</a>
</nav>
</header>

<section id="summary">
<h2>Summary</h2>
<p class="lead">{{.Summary}}</p>
<div class="cards">
{{range .Cards}}<div class="card"><b>{{.Value}}</b><span>{{.Label}}</span></div>
{{end}}</div>
</section>

<section id="entities">
<h2>Entities</h2>
{{if .Entities}}<div class="scroll"><table>
<thead><tr><th>Name</th><th>Kind</th><th>Entity type</th><th>GUID</th><th>Tags</th></tr></thead>
<tbody>
{{range .Entities}}<tr><td>{{.Name}}</td><td>{{.Kind}}</td><td><span class="mono">{{.Type}}</span></td><td><span class="mono">{{.GUID}}</span></td><td>{{.Tags}}</td></tr>
{{end}}</tbody>
</table></div>
<p class="muted">Dashboards are listed in their own section.</p>
{{else}}<p class="empty">No entities discovered.</p>{{end}}
</section>

<section id="dashboards">
<h2>Dashboards</h2>
{{if .Dashboards}}<div class="scroll"><table>
<thead><tr><th>Dashboard</th><th class="num">Pages</th><th class="num">Widgets</th><th class="num">Variables</th><th>Widget types</th></tr></thead>
<tbody>
{{range .Dashboards}}<tr><td>{{.Name}}{{if .Description}}<div class="muted">{{.Description}}</div>{{end}}</td><td class="num">{{.Pages}}</td><td class="num">{{.Widgets}}</td><td class="num">{{.Variables}}</td><td><span class="mono">{{.Types}}</span></td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No dashboards discovered.</p>{{end}}
</section>

<section id="alerts">
<h2>Alert policies</h2>
{{range .Policies}}<h3>{{.Name}}</h3>
<div class="muted">{{if .Preference}}Incident preference: {{.Preference}}{{end}}{{if .Workflows}}{{if .Preference}} · {{end}}Workflows: {{.Workflows}}{{end}}</div>
{{if .Conditions}}<div class="scroll"><table>
<thead><tr><th>Condition</th><th>State</th><th>Type</th><th>NRQL</th><th>Thresholds</th><th>Signal</th></tr></thead>
<tbody>
{{range .Conditions}}<tr><td>{{.Name}}</td><td>{{if .Enabled}}<span class="on">enabled</span>{{else}}<span class="off">disabled</span>{{end}}</td><td>{{.Type}}</td><td><code class="nrql">{{.NRQL}}</code></td><td>{{if .Thresholds}}<ul class="terms">{{range .Thresholds}}<li>{{.}}</li>{{end}}</ul>{{else}}<span class="muted">none</span>{{end}}</td><td>{{if .Signal}}{{.Signal}}{{else}}<span class="muted">defaults</span>{{end}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No conditions in this policy.</p>{{end}}
{{else}}<p class="empty">No alert policies discovered.</p>{{end}}
</section>

<section id="notifications">
<h2>Workflows and destinations</h2>
<h3>Workflows</h3>
{{if .Workflows}}<div class="scroll"><table>
<thead><tr><th>Workflow</th><th>State</th><th>Policies</th><th>Sends to</th></tr></thead>
<tbody>
{{range .Workflows}}<tr><td>{{.Name}}</td><td>{{if .Enabled}}<span class="on">enabled</span>{{else}}<span class="off">disabled</span>{{end}}</td><td>{{.Policies}}</td><td>{{.Targets}}</td></tr>
{{end}}</tbody>
</table></div>
{{else}}<p class="empty">No workflows discovered.</p>{{end}}
<h3>Destinations</h3>
{{if .Destinations}}<div class="scroll"><table>
<thead><tr><th>Name</th><th>Kind</th><th>Address</th></tr></thead>
<tbody>
{{range .Destinations}}<tr><td>{{.Name}}</td><td>{{.Kind}}</td><td><span class="mono">{{.Address}}</span></td></tr>
{{end}}</tbody>
</table></div>
<p class="muted">Webhook URLs are shortened to scheme, host and first path segment; query strings, user info and token-like values are hidden.</p>
{{else}}<p class="empty">No destinations discovered.</p>{{end}}
</section>

<section id="translation">
<h2>Translation status</h2>
<div class="placeholder">Translation status appears here after <code>migrate plan</code> has run. It will show, for every condition and widget, whether it converts automatically, with a warning, or needs manual work.</div>
</section>

<footer>Generated by o11y-migrate. This file is self-contained: it loads nothing from the network.</footer>
</main>
</body>
</html>
`
