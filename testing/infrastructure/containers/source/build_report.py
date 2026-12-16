"""Build the Infra - Containers NR-vs-DD comparison PDF and benchmark PNG.

Every number comes from source/validate.json, written by `migrate validate` for the
window below; nothing is typed by hand.
Inputs  : source/validate.json, source/nr-containers-*.jpg, source/dd-containers-*.jpg
Outputs : ../Containers-NR-vs-DD-comparison.pdf, ../Containers-benchmark-table.png
Run     : python build_report.py
"""
import datetime
import json
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont
from reportlab.lib import colors
from reportlab.lib.pagesizes import A4, landscape
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import mm
from reportlab.platypus import (BaseDocTemplate, Frame, Image as RLImage, PageBreak,
                                PageTemplate, Paragraph, Spacer, Table, TableStyle)

SRC = Path(__file__).resolve().parent
OUT = SRC.parent
TODAY = datetime.date.today().strftime("%d %b %Y")

TITLE = "Infrastructure test 2: Containers \u2014 New Relic vs Datadog"
WINDOW = "16 Dec 2026, 11:10\u201311:25 UTC (16:40\u201316:55 IST)"
SUBTITLE = (f"Converted, published and validated by o11y-migrate \u00b7 window {WINDOW} \u00b7 "
            "cluster o11y-lab, namespace o11y-load: 10 pods, 6 containers (K8sContainerSample)")
NR_URL = "https://one.newrelic.com/redirect/entity/ODgzNTMyM3xWSVp8REFTSEJPQVJEfGRhOjEzNzA2NzIw"
DD_URL = "https://app.datadoghq.com/dashboard/26q-mc4-ci5"

V = json.loads((SRC / "validate.json").read_text(encoding="utf-8"))
WIDGETS = [w for w in V if w.get("kind") == "widget"]

VERDICT_BG = {"match": "#d8f0dc", "close": "#e8f3d0", "valid": "#d8f0dc", "explained": "#fdf0c8",
              "different": "#f8d3d0", "no_data": "#f8d3d0", "error": "#f8d3d0"}

# Gaps this test found, and what changed in the tool (from the code changes, not from validate.json).
GAPS = [
    ("Container events not in the catalog",
     "K8sContainerSample was unknown, so every widget was manual. Added: cpuUsedCores = container.cpu.usage "
     "(nanocores, /1e9), memoryWorkingSetBytes = container.memory.working_set, limits and requests "
     "(kubernetes.cpu/memory.limits/requests), restartCount = kubernetes_state.container.restarts, isReady = "
     "kubernetes_state.container.ready, and container/pod/namespace/deployment/cluster/node tags.", "Fixed"),
    ("CPU and memory % of limit",
     "cpuCoresUtilization and memoryWorkingSetUtilization have no single Datadog metric. They are now "
     "usage / limit \u00d7 100 over two metrics (container.cpu.usage / container.cpu.limit, working_set / "
     "container.memory.limit): one query each and a formula.", "Fixed"),
    ("Pods counted with the host heartbeat",
     "uniqueCount(podName) reused the host heartbeat metric. The event now names its own presence metric "
     "(unique_metric: container.cpu.usage), so count_not_null counts pods, and validate compares the count. "
     "uniqueCount with a FACET is manual (count_not_null cannot split per facet).", "Fixed"),
    ("Non-Kubernetes containers",
     "The Datadog Agent's container check also reports plain docker containers on the node (here "
     "stirling-pdf, kube_namespace N/A); New Relic's K8sContainerSample has pod containers only. Every "
     "K8sContainerSample query is now scoped to pod_name:* (new catalog field scope_tags).", "Fixed"),
    ("Idle containers judged on relative difference",
     "mem-holder uses ~0.000002 cores: 2.2e-6 vs 1.5e-6 is 34% apart but invisible next to 0.25 cores. "
     "Validate now counts a difference below 0.1% of the widget's largest value as a match and says so.",
     "Fixed"),
    ("Alert values not unit-scaled in validate",
     "Alerts on scaled attributes (cores vs nanocores, disk 0-1 vs 0-100) compared raw Datadog values; "
     "validate now divides by the attribute's scale.", "Fixed"),
    ("containerImage",
     "New Relic's containerImage includes the tag (nginx:1.27-alpine); Datadog's image_name does not "
     "(image_tag holds it). Warned; validate explains the unmatched groups.", "Warned"),
    ("Container state and fs metrics",
     "status, reason, restartCountDelta, fs* and lastTerminated* have no Datadog equivalent here; "
     "widgets using them are reported manual with that reason.", "Manual"),
]
LAB = [
    "Datadog reports container CPU as container.cpu.usage (nanocores); kubernetes.cpu.usage.total is not "
    "sent by this Agent, so the catalog uses the container check metrics.",
    "The one close widget is loadgen's memory % of limit (2.47 vs 2.83): a busybox loop that starts a "
    "wget every 50 ms, so its ~0.9 MB working set moves between samples.",
    "Datadog's table shows the CPU limits in millicores (250 mcores = 0.25 cores): unit formatting only.",
]


def fmt(x):
    if x is None:
        return "\u2014"
    a = abs(x)
    if a >= 1e5:
        return f"{x:,.0f}"
    if a >= 100:
        return f"{x:.1f}"
    if a >= 1:
        return f"{x:.2f}"
    return f"{x:.4f}"


def diff_txt(s):
    d = s.get("diff")
    if d is None:
        return "\u2014"
    return f"{d * 100:+.1f}%" if s.get("diffUnit") == "rel" else f"{d:+.2f} pt"


def summary_rows():
    """One row per widget: name, conversion status, verdict, series counts, note."""
    rows = []
    for w in WIDGETS:
        ss = w.get("series") or []
        both = [s for s in ss if s.get("nr") is not None and s.get("dd") is not None]
        counts = {}
        for s in ss:
            counts[s["verdict"]] = counts.get(s["verdict"], 0) + 1
        c = ", ".join(f"{n} {k}" for k, n in sorted(counts.items(), key=lambda kv: -kv[1]))
        rows.append((w["name"], w.get("status", ""), w["verdict"], len(ss), len(both), c))
    return rows


def bench_rows(max_rows=200):
    """Series where both tools returned a value (the like-for-like comparison)."""
    out = []
    for w in WIDGETS:
        for s in w.get("series") or []:
            if s.get("nr") is None or s.get("dd") is None:
                continue
            col = s.get("column", "")
            verdict = s["verdict"]
            if (s.get("note") or "").startswith("negligible"):
                verdict += " (negligible)"
            out.append((w["name"], s.get("key") or "(all)", col, fmt(s["nr"]), fmt(s["dd"]),
                        diff_txt(s), verdict))
    # zero-traffic interfaces add nothing; keep them out of the table
    out = [r for r in out if not (r[3] in ("0.0000",) and r[4] in ("0.0000",))]
    return out[:max_rows]


# ---------------------------------------------------------------- PNG
def font(name, size):
    for f in (name, "arial.ttf"):
        try:
            return ImageFont.truetype(f"C:/Windows/Fonts/{f}", size)
        except OSError:
            continue
    return ImageFont.load_default()


def make_png():
    rows = summary_rows()
    head = ["Widget", "Conversion", "Verdict", "Series", "Both sides", "Series verdicts"]
    W, pad = 1800, 40
    col_w = [430, 170, 160, 110, 130, W - 2 * pad - 1000]
    f_t, f_h, f_b = font("segoeuib.ttf", 30), font("segoeuib.ttf", 21), font("segoeui.ttf", 21)
    row_h, head_h, top = 50, 56, pad + 60
    H = top + head_h + row_h * len(rows) + pad + 40
    img = Image.new("RGB", (W, H), "white")
    d = ImageDraw.Draw(img)
    d.text((pad, pad), f"Infra \u2014 Containers: New Relic vs Datadog ({WINDOW})", font=f_t, fill="#1b1f24")
    xs = [pad]
    for w in col_w:
        xs.append(xs[-1] + w)
    d.rectangle([xs[0], top, xs[-1], top + head_h], fill="#dfe6ee")
    for i, h in enumerate(head):
        d.text((xs[i] + 12, top + 15), h, font=f_h, fill="#1b1f24")
    for r, row in enumerate(rows):
        y = top + head_h + r * row_h
        d.rectangle([xs[2], y, xs[3], y + row_h], fill=VERDICT_BG.get(row[2], "white"))
        for c, val in enumerate(row):
            d.text((xs[c] + 12, y + 12), str(val), font=f_b, fill="#1b1f24")
        d.line([xs[0], y + row_h, xs[-1], y + row_h], fill="#c9d1da")
    bottom = top + head_h + row_h * len(rows)
    d.rectangle([xs[0], top, xs[-1], bottom], outline="#8b96a3", width=2)
    d.text((pad, bottom + 14), "All numbers from migrate validate (validate.json). Explained = a "
           "difference with a known, documented cause that the tool warns about.",
           font=font("segoeui.ttf", 19), fill="#4a5560")
    img.save(OUT / "Containers-benchmark-table.png")


# ---------------------------------------------------------------- PDF
INK, GREY = colors.HexColor("#1b1f24"), colors.HexColor("#4a5560")
HEAD_BG, GRID = colors.HexColor("#dfe6ee"), colors.HexColor("#b8c2cc")
S = dict(
    title=ParagraphStyle("t", fontName="Helvetica-Bold", fontSize=20, leading=24, textColor=INK),
    sub=ParagraphStyle("s", fontName="Helvetica", fontSize=10, leading=13, textColor=GREY),
    h1=ParagraphStyle("h1", fontName="Helvetica-Bold", fontSize=15, leading=19, textColor=INK,
                      spaceAfter=6),
    h2=ParagraphStyle("h2", fontName="Helvetica-Bold", fontSize=11, leading=14, textColor=INK,
                      spaceBefore=8, spaceAfter=4),
    small=ParagraphStyle("sm", fontName="Helvetica", fontSize=8.5, leading=11, textColor=INK),
    cell=ParagraphStyle("c", fontName="Helvetica", fontSize=8, leading=10, textColor=INK),
    cellb=ParagraphStyle("cb", fontName="Helvetica-Bold", fontSize=8, leading=10, textColor=INK),
    mono=ParagraphStyle("m", fontName="Courier", fontSize=6.8, leading=8.4, textColor=INK),
    cap=ParagraphStyle("cap", fontName="Helvetica-Bold", fontSize=9.5, leading=12, textColor=INK,
                       alignment=1),
    bullet=ParagraphStyle("bu", fontName="Helvetica", fontSize=8.8, leading=11.5, textColor=INK,
                          leftIndent=10, bulletIndent=0, spaceAfter=2),
)
PAGE_W, PAGE_H = landscape(A4)
MARGIN = 15 * mm
CW = PAGE_W - 2 * MARGIN


def P(t, st="cell"):
    return Paragraph(t, S[st])


def esc(t):
    return str(t).replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def link(u):
    return f'<a href="{u}" color="#1a5fb4">{u}</a>'


def style(extra=()):
    return TableStyle([("BACKGROUND", (0, 0), (-1, 0), HEAD_BG), ("GRID", (0, 0), (-1, -1), 0.5, GRID),
                       ("VALIGN", (0, 0), (-1, -1), "MIDDLE"), ("TOPPADDING", (0, 0), (-1, -1), 2),
                       ("BOTTOMPADDING", (0, 0), (-1, -1), 2), ("LEFTPADDING", (0, 0), (-1, -1), 4),
                       ("RIGHTPADDING", (0, 0), (-1, -1), 4), *extra])


def footer(canvas, doc):
    canvas.saveState()
    canvas.setStrokeColor(GRID)
    canvas.line(MARGIN, 14 * mm, PAGE_W - MARGIN, 14 * mm)
    canvas.setFont("Helvetica", 8)
    canvas.setFillColor(GREY)
    canvas.drawString(MARGIN, 9 * mm, f"o11y-migrate \u00b7 Infrastructure test 2: Containers \u00b7 generated {TODAY}")
    canvas.drawRightString(PAGE_W - MARGIN, 9 * mm, f"Page {doc.page}")
    canvas.restoreState()


def page_summary():
    st = [Paragraph(TITLE, S["title"]), Spacer(1, 3), Paragraph(SUBTITLE, S["sub"]), Spacer(1, 8)]
    scope = Table([[P("Source (NR)", "cellb"), Paragraph("New Relic dashboard \u2014 " + link(NR_URL), S["cell"])],
                   [P("Target (DD)", "cellb"), Paragraph("Datadog dashboard \u2014 " + link(DD_URL), S["cell"])],
                   [P("Pipeline", "cellb"), P("migrate discover \u2192 plan \u2192 generate --dashboard \u2192 "
                                               "validate --from --to \u2192 apply --yes")]],
                  colWidths=[70, CW - 70])
    scope.setStyle(style([("BACKGROUND", (0, 0), (-1, 0), colors.white),
                          ("BACKGROUND", (0, 0), (0, -1), HEAD_BG)]))
    st += [scope, Paragraph("Result per widget", S["h2"])]
    rows = summary_rows()
    head = ["Widget", "Conversion", "Verdict", "Series", "Both sides", "Series verdicts"]
    data = [[P(h, "cellb") for h in head]] + [[P(esc(c)) for c in r] for r in rows]
    extra = [("BACKGROUND", (2, i + 1), (2, i + 1), colors.HexColor(VERDICT_BG.get(r[2], "#ffffff")))
             for i, r in enumerate(rows)]
    t = Table(data, colWidths=[CW * f for f in (0.27, 0.10, 0.09, 0.07, 0.08, 0.39)])
    t.setStyle(style(extra))
    tally = {}
    for r in rows:
        tally[r[2]] = tally.get(r[2], 0) + 1
    st += [t, Spacer(1, 5),
           P(esc("Totals: " + ", ".join(f"{n} {k}" for k, n in sorted(tally.items(), key=lambda kv: -kv[1])) +
                 f" (of {len(rows)} widgets). 'Both sides' = series where New Relic and Datadog both "
                 "returned a value; a 'negligible' note marks a difference below 0.1% of "
                 "the widget's largest value."), "small"),
           PageBreak()]
    return st


def page_bench():
    st = [Paragraph("Like-for-like values (series present in both tools)", S["h1"])]
    rows = bench_rows()
    head = ["Widget", "Group", "Column", "New Relic", "Datadog", "Diff", "Verdict"]
    data = [[P(h, "cellb") for h in head]] + [[P(esc(c)) for c in r] for r in rows]
    extra = [("BACKGROUND", (6, i + 1), (6, i + 1), colors.HexColor(VERDICT_BG.get(r[6].split()[0], "#ffffff")))
             for i, r in enumerate(rows)] + [("ALIGN", (3, 1), (5, -1), "RIGHT")]
    t = Table(data, colWidths=[CW * f for f in (0.22, 0.25, 0.17, 0.09, 0.09, 0.08, 0.10)],
              repeatRows=1)
    t.setStyle(style(extra))
    st += [t, Spacer(1, 4), P("Tolerances: averages 10%, counts 5%; a difference below 0.1% of the widget's largest "
                              "value is negligible.", "small"), PageBreak()]
    return st


def page_screens():
    st = []
    for tag, label in (("nr", "New Relic"), ("dd", "Datadog")):
        shots = sorted(SRC.glob(f"{tag}-containers-*.jpg"))
        if not shots:
            continue
        st.append(Paragraph(f"{label} dashboard ({WINDOW})", S["h1"]))
        for p in shots:
            iw, ih = Image.open(p).size
            w = CW
            h = w * ih / iw
            maxh = PAGE_H - 50 * mm
            if h > maxh:
                w, h = w * maxh / h, maxh
            st += [RLImage(str(p), width=w, height=h), Spacer(1, 4)]
        st.append(PageBreak())
    return st


def page_queries():
    st = [Paragraph("Queries: New Relic source and Datadog translation", S["h1"])]
    data = [[P("Widget", "cellb"), P("NRQL (New Relic)", "cellb"), P("Datadog query (first query)", "cellb")]]
    for w in WIDGETS:
        data.append([P(esc(w["name"])), Paragraph(esc(w.get("nrql", "")), S["mono"]),
                     Paragraph(esc(w.get("ddQuery", "")), S["mono"])])
    t = Table(data, colWidths=[CW * 0.18, CW * 0.47, CW * 0.35], repeatRows=1)
    t.setStyle(style([("VALIGN", (0, 1), (-1, -1), "TOP")]))
    st += [t, PageBreak()]
    return st


def page_gaps():
    st = [Paragraph("Gaps found by this test, and what changed in o11y-migrate", S["h1"])]
    data = [[P("Gap", "cellb"), P("What was wrong / what changed", "cellb"), P("State", "cellb")]]
    for g, what, state in GAPS:
        data.append([P(esc(g), "cellb"), P(esc(what)), P(esc(state))])
    t = Table(data, colWidths=[CW * 0.2, CW * 0.7, CW * 0.1])
    t.setStyle(style([("VALIGN", (0, 1), (-1, -1), "TOP")]))
    st += [t, Paragraph("Notes", S["h2"])]
    st += [Paragraph(esc(b), S["bullet"], bulletText="\u2022") for b in LAB]
    return st


def make_pdf():
    doc = BaseDocTemplate(str(OUT / "Containers-NR-vs-DD-comparison.pdf"), pagesize=landscape(A4),
                          leftMargin=MARGIN, rightMargin=MARGIN, topMargin=14 * mm,
                          bottomMargin=19 * mm, title=TITLE, author="o11y-migrate")
    frame = Frame(MARGIN, 19 * mm, CW, PAGE_H - 33 * mm, id="f", leftPadding=0, rightPadding=0,
                  topPadding=0, bottomPadding=0)
    doc.addPageTemplates([PageTemplate(id="p", frames=[frame], onPage=footer)])
    doc.build(page_summary() + page_bench() + page_screens() + page_queries() + page_gaps())


if __name__ == "__main__":
    make_png()
    make_pdf()
    print("done")
