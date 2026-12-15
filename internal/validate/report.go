package validate

import (
	"fmt"
	"html/template"
	"io"
	"strconv"
	"time"
)

var verdictOrder = []Verdict{VerdictMatch, VerdictClose, VerdictExplained, VerdictDifferent, VerdictNoData, VerdictError, VerdictValid, VerdictSkipped}

// Window is the interval both platforms were asked about.
type Window struct{ From, To time.Time }

func (w Window) String() string {
	return fmt.Sprintf("%s to %s UTC (%s)", w.From.UTC().Format(time.RFC3339), w.To.UTC().Format(time.RFC3339), w.To.Sub(w.From).Round(time.Second))
}

// VerdictOrder lists the verdicts in the order summaries show them.
func VerdictOrder() []Verdict { return append([]Verdict(nil), verdictOrder...) }

type htmlSeries struct {
	SeriesResult
	NRText, DDText, DiffText string
}

type htmlRow struct {
	Item
	NRText, DDText, DiffText string
	Rows                     []htmlSeries
}

type htmlData struct {
	Generated string
	Window    string
	Counts    []struct {
		Verdict Verdict
		N       int
	}
	Rows []htmlRow
}

func num(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'g', 5, 64)
}

func pct(p *float64) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%.0f%%", *p*100)
}

var page = template.Must(template.New("p").Parse(`<!doctype html><html><head><meta charset="utf-8"><title>o11y-migrate parity report</title>
<style>body{font:14px system-ui,sans-serif;margin:24px;color:#222}table{border-collapse:collapse;width:100%}th,td{border:1px solid #ddd;padding:6px 8px;text-align:left;vertical-align:top}
th{background:#f4f4f4}.match{background:#e6f4ea}.close{background:#fff8e1}.explained{background:#eef6e0}.different,.error,.no_data{background:#fde7e9}.valid{background:#e8f0fe}.skipped{color:#777}
.pill{display:inline-block;padding:2px 8px;border-radius:10px;margin-right:6px;border:1px solid #ccc}small{color:#666}
table.s{margin:6px 0 2px;font-size:13px}table.s td,table.s th{padding:3px 6px}td.n{text-align:right;font-variant-numeric:tabular-nums}</style></head><body>
<h1>Parity report</h1><p>Generated {{.Generated}}. Both platforms were asked over {{.Window}}. Numbers come from two separate app copies, so a tolerance applies.</p>
<p>{{range .Counts}}<span class="pill {{.Verdict}}">{{.Verdict}}: {{.N}}</span>{{end}}</p>
<table><tr><th>Kind</th><th>Where</th><th>Item</th><th>Status</th><th>Verdict</th><th>New Relic</th><th>Datadog</th><th>Diff</th><th>Detail</th></tr>
{{range .Rows}}<tr class="{{.Verdict}}"><td>{{.Kind}}</td><td>{{.Parent}}</td><td>{{.Name}}</td><td>{{.Status}}</td><td><b>{{.Verdict}}</b></td><td>{{.NRText}}</td><td>{{.DDText}}</td><td>{{.DiffText}}</td><td>{{.Detail}}{{range .Checks}}<br><small>{{.}}</small>{{end}}
{{if .Rows}}<table class="s"><tr><th>Group</th><th>Column</th><th>Kind</th><th>New Relic</th><th>Datadog</th><th>Diff</th><th>Verdict</th><th>Note</th></tr>
{{range .Rows}}<tr class="{{.Verdict}}"><td>{{.Key}}</td><td>{{.Column}}</td><td>{{.Kind}}</td><td class="n">{{.NRText}}</td><td class="n">{{.DDText}}</td><td class="n">{{.DiffText}}</td><td>{{.Verdict}}</td><td>{{.Note}}</td></tr>
{{end}}</table>{{end}}</td></tr>
{{end}}</table></body></html>`))

// WriteHTML renders the parity report.
func WriteHTML(w io.Writer, items []Item, win Window, now time.Time) error {
	d := htmlData{Generated: now.UTC().Format(time.RFC3339), Window: win.String()}
	sum := Summary(items)
	for _, v := range verdictOrder {
		if n := sum[v]; n > 0 {
			d.Counts = append(d.Counts, struct {
				Verdict Verdict
				N       int
			}{v, n})
		}
	}
	for _, it := range items {
		row := htmlRow{Item: it, NRText: num(it.NR), DDText: num(it.DD), DiffText: pct(it.RelDiff)}
		for _, s := range it.Series {
			row.Rows = append(row.Rows, htmlSeries{SeriesResult: s, NRText: num(s.NR), DDText: num(s.DD), DiffText: fmtDiff(s)})
		}
		d.Rows = append(d.Rows, row)
	}
	return page.Execute(w, d)
}
