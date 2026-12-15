"""Build the Percentiles step 2 NR-vs-DD comparison PDF and benchmark PNG.

Inputs  : source/nr-percentiles-step2.jpg, source/dd-percentiles-step2.jpg
Outputs : ../Percentiles-step2-NR-vs-DD-comparison.pdf, ../Percentiles-step2-benchmark-table.png
          source/crops/*.png (intermediate crops)
Run     : python build_report.py
"""
import datetime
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
CROPS = SRC / "crops"
CROPS.mkdir(exist_ok=True)

TODAY = datetime.date.today().strftime("%d %b %Y")
TITLE = "Percentiles step 2: New Relic vs Datadog widget comparison"
SUBTITLE = ("Converted by o11y-migrate \u00b7 window 15 Dec 2026, 12:00\u201312:15 UTC "
            "(17:30\u201317:45 IST) \u00b7 5 services \u00b7 ~8 min of traffic")
NR_URL = "https://one.newrelic.com/redirect/entity/ODgzNTMyM3xWSVp8REFTSEJPQVJEfGRhOjEzNjk5NDE2"
DD_URL = "https://app.datadoghq.com/dashboard/kmc-2dn-fus"
DOCS_URL = "https://docs.datadoghq.com/metrics/distributions/"
SERVICES = ["api-gateway", "order-service", "inventory-service", "pricing-service",
            "notification-service"]
THRESH = 0.15

# ---------------------------------------------------------------- data (seconds)
# overall: percentile -> (NR, DD accurate, DD as migrated)
OVERALL = [
    ("p50", 0.0139, 0.0132, 0.0158),
    ("p90", 0.0918, 0.0890, 0.1010),
    ("p95", 0.1113, 0.1040, 0.1370),
    ("p99", 0.2070, 0.2089, 0.2216),
]
# service -> {pct: (NR, DD before fix = avg, DD now = percentile)}
BENCH = [
    ("order-service", {"p50": (0.0645, 0.0736, 0.0623), "p95": (0.1445, 0.1908, 0.1462),
                       "p99": (0.4453, 0.2690, 0.4397)}),
    ("api-gateway", {"p50": (0.0200, 0.0252, 0.0201), "p95": (0.1445, 0.1802, 0.1440),
                     "p99": (0.3672, 0.2528, 0.3484)}),
    ("notification-service", {"p50": (0.0409, 0.0415, 0.0410), "p95": (0.0624, 0.0599, 0.0614),
                              "p99": (0.0647, 0.0621, 0.0643)}),
    ("inventory-service", {"p50": (0.0096, 0.0119, 0.0094), "p95": (0.0337, 0.0279, 0.0301),
                           "p99": (0.0591, 0.0375, 0.0551)}),
    ("pricing-service", {"p50": (0.0018, 0.0017, 0.0017), "p95": (0.0029, 0.0030, 0.0028),
                         "p99": (0.0042, 0.0037, 0.0043)}),
]
PCTS = ["p50", "p95", "p99"]
FOOTNOTE = ("DD = the migrated dashboard after the o11y-migrate table fix (aggregator percentile). "
            "Differences >15% vs New Relic would be highlighted.")


def fmt(v):
    return f"{v:.4f}"


def diff(nr, other):
    return abs(other - nr) / nr


def pct(nr, other):
    return f"{diff(nr, other) * 100:.1f}%"


def bad(nr, other):
    return diff(nr, other) > THRESH


# ---------------------------------------------------------------- crops
# widget borders (incl. faint outline) per source image
NR_BOXES = [(226, 178, 664, 490), (670, 178, 1109, 490), (1115, 178, 1553, 490)]
DD_BOXES = [(170, 144, 617, 402), (629, 144, 1076, 402), (1088, 144, 1535, 402)]
WIDGETS = ["latency", "p95", "table"]


def make_crops():
    out = {}
    for tag, fname, boxes in (("nr", "nr-percentiles-step2.jpg", NR_BOXES),
                              ("dd", "dd-percentiles-step2.jpg", DD_BOXES)):
        im = Image.open(SRC / fname).convert("RGB")
        for w, box in zip(WIDGETS, boxes):
            p = CROPS / f"{tag}-{w}.png"
            c = im.crop(box)
            if tag == "nr" and w == "table":
                # widget is mostly empty below the table: trim and redraw the bottom border
                bc = im.getpixel((1330, 488))
                c = c.crop((0, 0, c.width, 276))
                ImageDraw.Draw(c).line([(4, 275), (c.width - 5, 275)], fill=bc, width=1)
            c.save(p)
            out[(tag, w)] = p
    return out


# ---------------------------------------------------------------- PNG table
def font(name, size):
    for f in (name, "arial.ttf"):
        try:
            return ImageFont.truetype(f"C:/Windows/Fonts/{f}", size)
        except OSError:
            continue
    return ImageFont.load_default()


def make_png():
    W = 1800
    pad = 40
    f_title, f_head = font("segoeuib.ttf", 30), font("segoeuib.ttf", 21)
    f_body, f_note = font("segoeui.ttf", 22), font("segoeui.ttf", 20)
    title = ("Percentiles step 2 \u2014 New Relic vs Datadog "
             "(15 Dec 2026, 12:00\u201312:15 UTC, seconds)")
    first = 300
    cw = (W - 2 * pad - first) // 6
    col_w = [first] + [cw] * 6
    col_w[-1] += (W - 2 * pad) - sum(col_w)
    row_h, head_h = 58, 52
    top = pad + 60
    H = top + 2 * head_h + row_h * len(BENCH) + 22 + 40 + pad
    img = Image.new("RGB", (W, H), "white")
    d = ImageDraw.Draw(img)
    d.text((pad, pad), title, font=f_title, fill="#1b1f24")
    xs = [pad]
    for w in col_w:
        xs.append(xs[-1] + w)
    bottom = top + 2 * head_h + row_h * len(BENCH)

    def ctext(x0, x1, y, text, f, fill="#1b1f24"):
        tw = d.textlength(text, font=f)
        d.text((x0 + (x1 - x0 - tw) / 2, y), text, font=f, fill=fill)

    # header (two rows: groups, then sub-columns)
    d.rectangle([xs[0], top, xs[-1], top + 2 * head_h], fill="#dfe6ee")
    d.text((xs[0] + 16, top + head_h - 14), "Service", font=f_head, fill="#1b1f24")
    for g, p in enumerate(PCTS):
        x_a, x_b = xs[1 + 2 * g], xs[3 + 2 * g]
        ctext(x_a, x_b, top + (head_h - 28) // 2, p, f_head)
        d.line([x_a, top + head_h, x_b, top + head_h], fill="#b8c2cc", width=1)
        for k, sub in enumerate(("NR", "DD")):
            ctext(xs[1 + 2 * g + k], xs[2 + 2 * g + k], top + head_h + (head_h - 28) // 2,
                  sub, f_head)
    # rows
    y0 = top + 2 * head_h
    for r, (svc, vals) in enumerate(BENCH):
        y = y0 + r * row_h
        d.text((xs[0] + 16, y + (row_h - 28) // 2), svc, font=f_body, fill="#1b1f24")
        for g, p in enumerate(PCTS):
            nr, _, dd = vals[p]
            for k, v in enumerate((nr, dd)):
                c = 1 + 2 * g + k
                if k == 1 and bad(nr, dd):
                    d.rectangle([xs[c], y, xs[c + 1], y + row_h], fill="#f8d0d0")
                ctext(xs[c], xs[c + 1], y + (row_h - 28) // 2, fmt(v), f_body)
        d.line([xs[0], y + row_h, xs[-1], y + row_h], fill="#c9d1da", width=1)
    # borders and separators
    d.rectangle([xs[0], top, xs[-1], bottom], outline="#8b96a3", width=2)
    d.line([xs[0], y0, xs[-1], y0], fill="#8b96a3", width=2)
    for i, x in enumerate(xs[1:-1], start=1):
        if i in (1, 3, 5):
            d.line([x, top, x, bottom], fill="#8b96a3", width=2)
        else:
            d.line([x, top + head_h, x, bottom], fill="#dde3ea", width=1)
    d.text((pad, bottom + 22), FOOTNOTE, font=f_note, fill="#4a5560")
    img.save(OUT / "Percentiles-step2-benchmark-table.png")


# ---------------------------------------------------------------- PDF
INK = colors.HexColor("#1b1f24")
GREY = colors.HexColor("#4a5560")
HEAD_BG = colors.HexColor("#dfe6ee")
RED_BG = colors.HexColor("#f8d0d0")
GRID = colors.HexColor("#b8c2cc")
LINK = colors.HexColor("#1a5fb4")

S = dict(
    title=ParagraphStyle("title", fontName="Helvetica-Bold", fontSize=20, leading=24, textColor=INK),
    sub=ParagraphStyle("sub", fontName="Helvetica", fontSize=10, leading=13, textColor=GREY),
    h1=ParagraphStyle("h1", fontName="Helvetica-Bold", fontSize=16, leading=20, textColor=INK,
                      spaceAfter=6),
    h2=ParagraphStyle("h2", fontName="Helvetica-Bold", fontSize=11, leading=14, textColor=INK,
                      spaceBefore=8, spaceAfter=4),
    body=ParagraphStyle("body", fontName="Helvetica", fontSize=9.5, leading=13, textColor=INK),
    small=ParagraphStyle("small", fontName="Helvetica", fontSize=8.5, leading=11, textColor=INK),
    cap=ParagraphStyle("cap", fontName="Helvetica-Bold", fontSize=9.5, leading=12, textColor=INK,
                       alignment=1, spaceBefore=3),
    mono=ParagraphStyle("mono", fontName="Courier", fontSize=7.6, leading=10, textColor=INK),
    cell=ParagraphStyle("cell", fontName="Helvetica", fontSize=8.5, leading=11, textColor=INK),
    cellb=ParagraphStyle("cellb", fontName="Helvetica-Bold", fontSize=8.5, leading=11, textColor=INK),
    cellbc=ParagraphStyle("cellbc", fontName="Helvetica-Bold", fontSize=8.5, leading=11,
                          textColor=INK, alignment=1),
    bullet=ParagraphStyle("bullet", fontName="Helvetica", fontSize=9, leading=12, textColor=INK,
                          leftIndent=10, bulletIndent=0, spaceAfter=3),
)


def link(url):
    return f'<a href="{url}" color="#1a5fb4">{url}</a>'


def esc(t):
    return t.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def footer(canvas, doc):
    canvas.saveState()
    w, h = landscape(A4)
    canvas.setStrokeColor(GRID)
    canvas.line(15 * mm, 14 * mm, w - 15 * mm, 14 * mm)
    canvas.setFont("Helvetica", 8)
    canvas.setFillColor(GREY)
    canvas.drawString(15 * mm, 9 * mm, f"o11y-migrate \u00b7 Percentiles step 2 \u00b7 generated {TODAY}")
    canvas.drawRightString(w - 15 * mm, 9 * mm, f"Page {doc.page}")
    canvas.restoreState()


def base_table_style(extra=()):
    return TableStyle([
        ("BACKGROUND", (0, 0), (-1, 0), HEAD_BG),
        ("GRID", (0, 0), (-1, -1), 0.5, GRID),
        ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
        ("TOPPADDING", (0, 0), (-1, -1), 3),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 3),
        ("LEFTPADDING", (0, 0), (-1, -1), 6),
        ("RIGHTPADDING", (0, 0), (-1, -1), 6),
        *extra,
    ])


def P(t, st="cell"):
    return Paragraph(t, S[st])


PAGE_W, PAGE_H = landscape(A4)
MARGIN = 15 * mm
CONTENT_W = PAGE_W - 2 * MARGIN


def bench_table(width):
    """Grouped benchmark table (p50 / p95 / p99, each NR | DD migrated | DD accurate)."""
    g = [P("Service", "cellb")]
    for p in PCTS:
        g += [P(p, "cellbc"), ""]
    sub = [""]
    for _ in PCTS:
        sub += [P("NR", "cellbc"), P("DD", "cellbc")]
    data = [g, sub]
    extra = [("SPAN", (0, 0), (0, 1)), ("BACKGROUND", (0, 0), (-1, 1), HEAD_BG),
             ("ALIGN", (1, 2), (-1, -1), "CENTER"),
             ("LEFTPADDING", (1, 0), (-1, -1), 3), ("RIGHTPADDING", (1, 0), (-1, -1), 3)]
    for i in range(3):
        c = 1 + 2 * i
        extra += [("SPAN", (c, 0), (c + 1, 0)), ("LINEBEFORE", (c, 0), (c, -1), 1.2, GREY)]
    for r, (svc, vals) in enumerate(BENCH, start=2):
        row = [svc]
        for g_i, p in enumerate(PCTS):
            nr, _, dd = vals[p]
            row += [fmt(nr), fmt(dd)]
            if bad(nr, dd):
                extra.append(("BACKGROUND", (2 + 2 * g_i, r), (2 + 2 * g_i, r), RED_BG))
        data.append(row)
    first = width * 0.22
    other = (width - first) / 6
    t = Table(data, colWidths=[first] + [other] * 6)
    t.setStyle(base_table_style(extra))
    return t


QUERIES = {
    "latency": (
        "SELECT percentile(duration, 50, 90, 95, 99) FROM Transaction "
        "WHERE appName IN ({svc}) TIMESERIES AUTO",
        "Timeseries, 4 queries: p50, p90, p95, p99:trace.servlet.request{{service IN ({svc})}}"),
    "p95": (
        "SELECT percentile(duration, 95) FROM Transaction "
        "WHERE appName IN ({svc}) FACET appName TIMESERIES AUTO",
        "p95:trace.servlet.request{{service IN ({svc})}} by {{service}}"),
    "table": (
        "SELECT percentile(duration, 50, 95, 99) FROM Transaction "
        "WHERE appName IN ({svc}) FACET appName",
        "query_table, 3 queries: p50, p95, p99:trace.servlet.request{{service IN ({svc})}} "
        "by {{service}}, aggregator \"percentile\""),
}

LINE_NOTES = [
    "Line charts plot a percentile per time interval, so the table aggregator fix (page 5) "
    "does not change them.",
    "Datadog peaks look higher (e.g. {ex}) because Datadog plots ~10\u201320 s points and New "
    "Relic 1-minute buckets for a 15-minute window; short spikes are smoothed in New Relic.",
    "Datadog draws dashed grey lines over the idle period before traffic started.",
]
NOTES = {
    "latency": [n.format(ex="711 ms vs about 0.6 s for p99") if "{ex}" in n else n
                for n in LINE_NOTES],
    "p95": [n.format(ex="658 ms vs about 0.45 s for the order-service p95") if "{ex}" in n else n
            for n in LINE_NOTES],
    "table": [
        "Converted with aggregator percentile: Datadog computes one percentile over all requests "
        "in the window, as New Relic does.",
        "Before the fix the tool used aggregator avg (average of per-interval percentiles), which "
        "was off by up to ~40% on p99 \u2014 see page 5.",
        "The New Relic table scrolls horizontally, so only part of the p50 column is visible in "
        "the screenshot. Datadog shows milliseconds, New Relic seconds.",
    ],
}
LABELS = {"latency": "Latency percentiles - all services (s)",
          "p95": "p95 response time by service (s)",
          "table": "p50 / p95 / p99 by service (s)"}
KINDS = {"latency": "line chart", "p95": "line chart", "table": "table"}


def widget_page(w, crops):
    story = [Paragraph(f"{LABELS[w]} \u2014 {KINDS[w]}", S["h1"])]
    img_w = min((CONTENT_W - 10 * mm) / 2, 275 if w == "table" else 360)

    def im(tag):
        p = crops[(tag, w)]
        iw, ih = Image.open(p).size
        return RLImage(str(p), width=img_w, height=img_w * ih / iw)

    nr_im, dd_im = im("nr"), im("dd")
    cell_h = max(nr_im.drawHeight, dd_im.drawHeight)
    t = Table([[nr_im, dd_im], [P("New Relic", "cap"), P("Datadog", "cap")]],
              colWidths=[CONTENT_W / 2, CONTENT_W / 2], rowHeights=[cell_h + 2, 16])
    t.setStyle(TableStyle([
        ("ALIGN", (0, 0), (-1, -1), "CENTER"), ("VALIGN", (0, 0), (-1, 0), "MIDDLE"),
        ("TOPPADDING", (0, 0), (-1, -1), 0), ("BOTTOMPADDING", (0, 0), (-1, -1), 0),
    ]))
    story += [t, Spacer(1, 8)]

    svc = ", ".join(f"'{s}'" for s in SERVICES)
    svc_dd = ", ".join(SERVICES)
    nrql = QUERIES[w][0].format(svc=svc)
    dd = QUERIES[w][1].format(svc=svc_dd)
    q = Table([[P("NRQL (New Relic)", "cellb"), P("Datadog query", "cellb")],
               [Paragraph(esc(nrql), S["mono"]), Paragraph(esc(dd), S["mono"])]],
              colWidths=[CONTENT_W / 2, CONTENT_W / 2])
    q.setStyle(base_table_style([("BACKGROUND", (0, 1), (-1, 1), colors.HexColor("#f6f8fa")),
                                 ("VALIGN", (0, 1), (-1, 1), "TOP")]))
    story += [q, Spacer(1, 8)]

    notes = [P("Notes", "cellb")] + [Paragraph(esc(n), S["bullet"], bulletText="\u2022")
                                      for n in NOTES[w]]
    if w == "table":
        bt = bench_table(CONTENT_W)
        bt.setStyle(TableStyle([("TOPPADDING", (0, 0), (-1, -1), 2),
                                ("BOTTOMPADDING", (0, 0), (-1, -1), 2)]))
        story += [bt, Spacer(1, 10)]
        story += notes
    else:
        if w == "latency":
            head = [P("Percentile", "cellb"), P("NR (s)", "cellb"), P("DD (s)", "cellb"),
                    P("Diff", "cellb")]
            rows = [[p, fmt(nr), fmt(acc), pct(nr, acc)] for p, nr, acc, _ in OVERALL]
        else:
            head = [P("Service (p95)", "cellb"), P("NR (s)", "cellb"),
                    P("DD (s)", "cellb"), P("Diff", "cellb")]
            rows = [[s, fmt(v["p95"][0]), fmt(v["p95"][2]), pct(v["p95"][0], v["p95"][2])]
                    for s, v in BENCH]
        cw = [105, 55, 80, 45]
        st = Table([head] + rows, colWidths=cw)
        st.setStyle(base_table_style([("ALIGN", (1, 0), (-1, -1), "CENTER")]))
        note_w = CONTENT_W - sum(cw) - 24
        note_tbl = Table([[n] for n in notes], colWidths=[note_w])
        note_tbl.setStyle(TableStyle([("LEFTPADDING", (0, 0), (-1, -1), 0),
                                      ("TOPPADDING", (0, 0), (-1, -1), 1),
                                      ("BOTTOMPADDING", (0, 0), (-1, -1), 1),
                                      ("VALIGN", (0, 0), (-1, -1), "TOP")]))
        bottom = Table([[st, note_tbl]], colWidths=[sum(cw) + 24, note_w])
        bottom.setStyle(TableStyle([("VALIGN", (0, 0), (-1, -1), "TOP"),
                                    ("LEFTPADDING", (0, 0), (-1, -1), 0)]))
        story.append(bottom)
    story.append(PageBreak())
    return story


def first_page():
    st = [Paragraph(TITLE, S["title"]), Spacer(1, 3), Paragraph(SUBTITLE, S["sub"]),
          Spacer(1, 10), Paragraph("Scope", S["h2"])]
    scope = Table([
        [P("Source (NR)", "cellb"), Paragraph("New Relic dashboard \u2014 " + link(NR_URL), S["cell"])],
        [P("Target (DD)", "cellb"), Paragraph("Datadog dashboard \u2014 " + link(DD_URL), S["cell"])],
        [P("Services", "cellb"), P(", ".join(SERVICES))],
    ], colWidths=[70, CONTENT_W - 70])
    scope.setStyle(base_table_style([("BACKGROUND", (0, 0), (-1, 0), colors.white),
                                     ("BACKGROUND", (0, 0), (0, -1), HEAD_BG)]))
    st += [scope, Paragraph("Result at a glance", S["h2"])]
    res = Table([
        [P(h, "cellb") for h in ("Widget", "Conversion status", "Verdict")],
        [P("Latency percentiles - all services"), P("auto_warn (converted, no code change)"),
         P("Match (shape and level; Datadog shows finer 10\u201320 s points)")],
        [P("p95 by service"), P("auto_warn (converted)"),
         P("Match (shape and level; same rollup caveat)")],
        [P("p50/p95/p99 table"), P("auto (converted after table fix)"),
         P("Match (within ~7%; largest inventory-service p99 0.0551 vs 0.0591 s)")],
    ], colWidths=[CONTENT_W * f for f in (0.24, 0.26, 0.50)])
    res.setStyle(base_table_style())
    st += [res, Paragraph("Benchmark", S["h2"]), bench_table(CONTENT_W),
           Spacer(1, 4), Paragraph(FOOTNOTE, S["small"]), PageBreak()]
    return st


def last_page():
    st = [Paragraph("Table fix in o11y-migrate", S["h1"])]
    txt = (
        "<b>Before:</b> the tool converted a percentile over the whole window into a query_table "
        "with aggregator \"avg\", which averages the per-interval p95/p99 values. That was off by "
        "up to ~40% (order-service p99 0.269 vs 0.445 s) and came with a warning that Datadog "
        "metrics have no window-wide percentile aggregator. The docs say otherwise: "
        "trace.servlet.request is a distribution metric, and distributions give globally accurate "
        "percentiles \u201cover any timeframe\u201d (" + link(DOCS_URL) + ")."
    )
    after = (
        "<b>After:</b> the table widget (query_table) is converted with aggregator "
        "\"percentile\", status auto, and the avg warning is gone. Values are within ~7% of New "
        "Relic (largest: inventory-service p99, 0.0551 vs 0.0591 s). The fix is in "
        "internal/translate/datadog/dashboard_widgets.go (scalar(), query_table only) and "
        "dashboard_query.go (Percentile flag). query_value and toplist are unchanged; the two line "
        "charts are unchanged (auto_warn)."
    )
    body = ParagraphStyle("b2", parent=S["body"], fontSize=10.5, leading=15, spaceAfter=8)
    st += [Paragraph(txt, body), Paragraph(after, body), Spacer(1, 4)]
    data = [[P(h, "cellb") for h in ("Service", "p99 NR (s)", "p99 DD before fix (avg)",
                                      "p99 DD after fix (percentile)")]]
    extra = [("ALIGN", (1, 0), (-1, -1), "CENTER"), ("FONTSIZE", (0, 1), (-1, -1), 9)]
    for i, (svc, v) in enumerate(BENCH, start=1):
        nr, mig, acc = v["p99"]
        data.append([svc, fmt(nr), f"{fmt(mig)}  ({pct(nr, mig)})", f"{fmt(acc)}  ({pct(nr, acc)})"])
        if bad(nr, mig):
            extra.append(("BACKGROUND", (2, i), (2, i), RED_BG))
    t = Table(data, colWidths=[150, 100, 170, 190])
    t.setStyle(base_table_style(extra))
    t.hAlign = "LEFT"
    st += [t, Spacer(1, 4),
           Paragraph("Percentages are the absolute difference vs New Relic. Highlighted: more than "
                     "15% off.", S["small"]),
           Spacer(1, 14), Paragraph("References", S["h2"]),
           Paragraph(link(DOCS_URL), S["small"])]
    return st


def make_pdf(crops):
    doc = BaseDocTemplate(str(OUT / "Percentiles-step2-NR-vs-DD-comparison.pdf"),
                          pagesize=landscape(A4), leftMargin=MARGIN, rightMargin=MARGIN,
                          topMargin=14 * mm, bottomMargin=19 * mm,
                          title=TITLE, author="o11y-migrate")
    frame = Frame(MARGIN, 19 * mm, CONTENT_W, PAGE_H - 33 * mm, id="f", leftPadding=0,
                  rightPadding=0, topPadding=0, bottomPadding=0)
    doc.addPageTemplates([PageTemplate(id="p", frames=[frame], onPage=footer)])
    story = first_page()
    for w in WIDGETS:
        story += widget_page(w, crops)
    story += last_page()
    doc.build(story)


if __name__ == "__main__":
    crops = make_crops()
    make_png()
    make_pdf(crops)
    print("done")
