"""Build the RED step 1 NR-vs-DD comparison PDF and benchmark PNG.

Inputs  : source/nr-red-step1.jpg, source/dd-red-step1.jpg
Outputs : ../RED-step1-NR-vs-DD-comparison.pdf, ../RED-step1-benchmark-table.png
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
from reportlab.platypus import (BaseDocTemplate, Frame, Image as RLImage, KeepTogether,
                                PageBreak, PageTemplate, Paragraph, Spacer, Table, TableStyle)

SRC = Path(__file__).resolve().parent
OUT = SRC.parent
CROPS = SRC / "crops"
CROPS.mkdir(exist_ok=True)

TODAY = datetime.date.today().strftime("%d %b %Y")
TITLE = "RED step 1: New Relic vs Datadog widget comparison"
SUBTITLE = ("Converted by o11y-migrate \u00b7 window 15 Dec 2026, 11:36\u201311:51 UTC "
            "(17:06\u201317:21 IST) \u00b7 5 services")
NR_URL = "https://one.newrelic.com/redirect/entity/ODgzNTMyM3xWSVp8REFTSEJPQVJEfGRhOjEzNjk5MjQ1"
DD_URL = "https://app.datadoghq.com/dashboard/32h-cru-82z"
SERVICES = ["api-gateway", "order-service", "inventory-service", "pricing-service",
            "notification-service"]

# service, rate NR, rate DD, err NR, err DD, dur NR, dur DD
BENCH = [
    ("inventory-service", "2148", "2163", "226", "0", "0.0135", "0.0136"),
    ("api-gateway", "1996", "2016", "459", "0", "0.0543", "0.0544"),
    ("order-service", "1381", "1400", "232", "0", "0.0667", "0.0671"),
    ("pricing-service", "655", "667", "0", "0", "0.0024", "0.0023"),
    ("notification-service", "654", "667", "0", "0", "0.0407", "0.0407"),
]
BENCH_HEAD = ["Service", "Rate NR (rpm)", "Rate DD (rpm)", "Errors NR", "Errors DD",
              "Duration NR (s)", "Duration DD (s)"]
FOOTNOTE = ("Errors differ because Datadog's Java tracer counts only HTTP 5xx as errors; "
            "New Relic counts HTTP 400 too.")

# ---------------------------------------------------------------- crops
NR_BOX = (228, 180, 1552, 488)
DD_BOX = (172, 146, 1534, 402)
# per-widget x ranges inside the cropped image (include the faint widget borders)
NR_SPLIT = [(0, 438), (441, 883), (886, 1324)]
DD_SPLIT = [(0, 447), (453, 907), (913, 1362)]
WIDGETS = ["rate", "errors", "duration"]


def make_crops():
    out = {}
    for tag, fname, box, splits in (("nr", "nr-red-step1.jpg", NR_BOX, NR_SPLIT),
                                    ("dd", "dd-red-step1.jpg", DD_BOX, DD_SPLIT)):
        full = Image.open(SRC / fname).convert("RGB").crop(box)
        p = CROPS / f"{tag}-full.png"
        full.save(p)
        out[(tag, "full")] = p
        for w, (x0, x1) in zip(WIDGETS, splits):
            p = CROPS / f"{tag}-{w}.png"
            full.crop((x0, 0, x1, full.height)).save(p)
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
    W = 1600
    pad = 40
    f_title, f_head = font("segoeuib.ttf", 30), font("segoeuib.ttf", 21)
    f_body, f_note = font("segoeui.ttf", 22), font("segoeui.ttf", 20)
    title = "RED step 1 \u2014 New Relic vs Datadog (15 Dec 2026, 11:36\u201311:51 UTC)"
    col_w = [330] + [(W - 2 * pad - 330) // 6] * 6
    col_w[-1] += (W - 2 * pad) - sum(col_w)
    row_h, head_h = 58, 70
    top = pad + 60
    H = top + head_h + row_h * len(BENCH) + 30 + 40 + pad
    img = Image.new("RGB", (W, H), "white")
    d = ImageDraw.Draw(img)
    d.text((pad, pad), title, font=f_title, fill="#1b1f24")
    x0 = pad
    xs = [x0]
    for w in col_w:
        xs.append(xs[-1] + w)
    # header
    d.rectangle([xs[0], top, xs[-1], top + head_h], fill="#dfe6ee")
    for i, h in enumerate(BENCH_HEAD):
        parts = h.split(" (")
        lines = [parts[0]] + (["(" + parts[1]] if len(parts) > 1 else [])
        lh = 26
        y = top + (head_h - lh * len(lines)) // 2
        for ln in lines:
            tw = d.textlength(ln, font=f_head)
            tx = xs[i] + 16 if i == 0 else xs[i] + (col_w[i] - tw) / 2
            d.text((tx, y), ln, font=f_head, fill="#1b1f24")
            y += lh
    # rows
    for r, row in enumerate(BENCH):
        y = top + head_h + r * row_h
        for c, val in enumerate(row):
            if c == 4 and val == "0" and int(row[3]) > 0:
                d.rectangle([xs[c], y, xs[c + 1], y + row_h], fill="#f8d0d0")
            tw = d.textlength(val, font=f_body)
            tx = xs[c] + 16 if c == 0 else xs[c] + (col_w[c] - tw) / 2
            d.text((tx, y + (row_h - 28) // 2), val, font=f_body, fill="#1b1f24")
        d.line([xs[0], y + row_h, xs[-1], y + row_h], fill="#c9d1da", width=1)
    # outer border + column separators
    bottom = top + head_h + row_h * len(BENCH)
    d.rectangle([xs[0], top, xs[-1], bottom], outline="#8b96a3", width=2)
    d.line([xs[0], top + head_h, xs[-1], top + head_h], fill="#8b96a3", width=2)
    for x in xs[1:-1]:
        d.line([x, top, x, bottom], fill="#dde3ea", width=1)
    d.text((pad, bottom + 22), FOOTNOTE, font=f_note, fill="#4a5560")
    img.save(OUT / "RED-step1-benchmark-table.png")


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
    canvas.drawString(15 * mm, 9 * mm, f"o11y-migrate \u00b7 RED step 1 \u00b7 generated {TODAY}")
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


def bench_table(width):
    head = [P(h.replace(" (", "<br/>("), "cellb") for h in BENCH_HEAD]
    data = [head] + [list(r) for r in BENCH]
    cw = [width * 0.22] + [width * 0.13] * 6
    cw[-1] += width - sum(cw)
    extra = [("ALIGN", (1, 1), (-1, -1), "CENTER"), ("ALIGN", (1, 0), (-1, 0), "CENTER"),
             ("FONTNAME", (0, 1), (-1, -1), "Helvetica"), ("FONTSIZE", (0, 1), (-1, -1), 8.5)]
    for i, r in enumerate(BENCH, start=1):
        if r[4] == "0" and int(r[3]) > 0:
            extra.append(("BACKGROUND", (4, i), (4, i), RED_BG))
    t = Table(data, colWidths=cw)
    t.setStyle(base_table_style(extra))
    return t


def pct(a, b):
    a, b = float(a), float(b)
    return f"{abs(b - a) / a * 100:.1f}%"


QUERIES = {
    "rate": (
        "SELECT rate(count(apm.service.transaction.duration), 1 minute) FROM Metric "
        "WHERE appName IN ({svc}) AND transactionType = 'Web' FACET appName TIMESERIES AUTO",
        "sum:trace.servlet.request.hits{{service IN ({svc})}} by {{service}}.as_rate(), "
        "formula (query1 * 60)"),
    "errors": (
        "SELECT count(apm.service.error.count) FROM Metric "
        "WHERE appName IN ({svc}) FACET appName TIMESERIES AUTO",
        "sum:trace.servlet.request.errors{{service IN ({svc})}} by {{service}}.as_count()"),
    "duration": (
        "SELECT average(apm.service.transaction.duration) FROM Metric "
        "WHERE appName IN ({svc}) AND transactionType = 'Web' FACET appName TIMESERIES AUTO",
        "avg:trace.servlet.request{{service IN ({svc})}} by {{service}}"),
}

NOTES = {
    "rate": [
        "Values match within 2%. The Datadog chart looks noisier because it plots ~10\u201320 s points "
        "while New Relic plots 1-minute buckets for a 15-minute window; the totals are the same.",
        "The transactionType = 'Web' filter is implicit in Datadog: web transactions are the "
        "servlet.request entry spans.",
    ],
    "errors": [
        "New Relic shows 917 errors in the window; Datadog shows 0. All New Relic errors are "
        "HTTP 400 responses; Datadog receives the same 400s but flags only HTTP 5xx on server "
        "spans by default (see page 5).",
        "The conversion itself is correct; the difference is how each agent defines an error.",
    ],
    "duration": [
        "Values match within 4.2% (pricing-service, 0.0024 vs 0.0023 s \u2014 a 0.1 ms difference); "
        "the other services are within 1%.",
        "Datadog shows the axis in milliseconds; New Relic in seconds.",
    ],
}

PAGE_W, PAGE_H = landscape(A4)
MARGIN = 15 * mm
CONTENT_W = PAGE_W - 2 * MARGIN


def widget_page(w, crops, label):
    story = [Paragraph(f"{label} widget", S["h1"])]
    img_w = (CONTENT_W - 10 * mm) / 2
    img_w = min(img_w, 360)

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
        ("ROWBACKGROUNDS", (0, 0), (-1, 0), [colors.white]),
    ]))
    story.append(t)
    story.append(Spacer(1, 8))

    svc = ", ".join(f"'{s}'" for s in SERVICES)
    svc_dd = ", ".join(SERVICES)
    nrql = QUERIES[w][0].format(svc=svc)
    dd = QUERIES[w][1].format(svc=svc_dd)
    q = Table([[P("NRQL (New Relic)", "cellb"), P("Datadog query", "cellb")],
               [Paragraph(esc(nrql), S["mono"]), Paragraph(esc(dd), S["mono"])]],
              colWidths=[CONTENT_W / 2, CONTENT_W / 2])
    q.setStyle(base_table_style([("BACKGROUND", (0, 1), (-1, 1), colors.HexColor("#f6f8fa")),
                                 ("VALIGN", (0, 1), (-1, 1), "TOP")]))
    story.append(q)
    story.append(Spacer(1, 8))

    # per-service numbers
    idx = {"rate": (1, 2), "errors": (3, 4), "duration": (5, 6)}[w]
    unit = {"rate": "rpm", "errors": "errors", "duration": "s"}[w]
    if w == "errors":
        head = [P("Service", "cellb"), P("NR (errors)", "cellb"), P("DD (errors)", "cellb")]
        rows = [[r[0], r[idx[0]], r[idx[1]]] for r in BENCH]
        cw = [120, 70, 70]
    else:
        head = [P("Service", "cellb"), P(f"NR ({unit})", "cellb"), P(f"DD ({unit})", "cellb"),
                P("Diff", "cellb")]
        rows = [[r[0], r[idx[0]], r[idx[1]], pct(r[idx[0]], r[idx[1]])] for r in BENCH]
        cw = [120, 65, 65, 50]
    extra = [("ALIGN", (1, 0), (-1, -1), "CENTER")]
    if w == "errors":
        for i, r in enumerate(BENCH, start=1):
            if r[4] == "0" and int(r[3]) > 0:
                extra.append(("BACKGROUND", (2, i), (2, i), RED_BG))
    st = Table([head] + rows, colWidths=cw)
    st.setStyle(base_table_style(extra + [("FONTSIZE", (0, 1), (-1, -1), 8.5)]))

    notes = [P("Notes", "cellb")] + [Paragraph(esc(n), S["bullet"], bulletText="\u2022")
                                      for n in NOTES[w]]
    note_tbl = Table([[n] for n in notes], colWidths=[CONTENT_W - sum(cw) - 24])
    note_tbl.setStyle(TableStyle([("LEFTPADDING", (0, 0), (-1, -1), 0),
                                  ("TOPPADDING", (0, 0), (-1, -1), 1),
                                  ("BOTTOMPADDING", (0, 0), (-1, -1), 1),
                                  ("VALIGN", (0, 0), (-1, -1), "TOP")]))
    bottom = Table([[st, note_tbl]], colWidths=[sum(cw) + 24, CONTENT_W - sum(cw) - 24])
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
        [P(h, "cellb") for h in ("Widget", "Conversion status", "Values", "Verdict")],
        [P("Rate"), P("auto_warn (converted)"), P("NR vs DD within 0.7\u20132.0%"), P("Match")],
        [P("Errors"), P("auto_warn (converted)"), P("NR 917 vs DD 0 errors"),
         P("Differs (error definition)")],
        [P("Duration"), P("auto_warn (converted)"), P("NR vs DD within 0\u20134.2%"), P("Match")],
    ], colWidths=[CONTENT_W * f for f in (0.14, 0.26, 0.32, 0.28)])
    res.setStyle(base_table_style([("BACKGROUND", (3, 2), (3, 2), RED_BG)]))
    st += [res, Paragraph("Benchmark", S["h2"]), bench_table(CONTENT_W),
           Spacer(1, 4), Paragraph(FOOTNOTE, S["small"]), PageBreak()]
    return st


def last_page():
    st = [Paragraph("Why the errors differ", S["h1"])]
    txt = (
        "New Relic reported 917 errors in the window; Datadog reported 0. All New Relic errors "
        "are HTTP 400 responses (api-gateway 440, order-service 236, inventory-service 207 "
        "\u2014 from Transaction events; the Errors widget metric counted 459 / 232 / 226). "
        "Datadog received the same 400 responses (api-gateway 485, order-service 237, "
        "inventory-service 246) but does not mark them as errors: the Datadog Java tracer only "
        "flags HTTP 5xx on server spans by default (DD_TRACE_HTTP_SERVER_ERROR_STATUSES = "
        "500-599). New Relic's Java agent counts 4xx as errors except codes on its ignore list "
        "(404 is ignored in this test bed's newrelic.yml)."
    )
    fix = (
        "<b>Fix on the Datadog side:</b> set DD_TRACE_HTTP_SERVER_ERROR_STATUSES=400-403,405-599 "
        "on the services (keeps 404 excluded, like New Relic), or accept the difference and "
        "document it."
    )
    body = ParagraphStyle("b2", parent=S["body"], fontSize=10.5, leading=15, spaceAfter=8)
    st += [Paragraph(txt, body), Paragraph(fix, body), Spacer(1, 4)]
    t = Table([
        [P(h, "cellb") for h in ("Service", "NR errors (HTTP 400)", "DD requests with HTTP 400",
                                 "DD errors")],
        ["api-gateway", "440", "485", "0"],
        ["order-service", "236", "237", "0"],
        ["inventory-service", "207", "246", "0"],
    ], colWidths=[150, 130, 160, 80])
    t.setStyle(base_table_style([("ALIGN", (1, 0), (-1, -1), "CENTER"),
                                 ("BACKGROUND", (3, 1), (3, 3), RED_BG),
                                 ("FONTSIZE", (0, 1), (-1, -1), 9)]))
    t.hAlign = "LEFT"
    st += [t, Spacer(1, 14), Paragraph("References", S["h2"]),
           Paragraph(link("https://docs.datadoghq.com/tracing/trace_collection/library_config/java/"),
                     S["small"]),
           Spacer(1, 3),
           Paragraph(link("https://docs.newrelic.com/docs/apm/agents/java-agent/configuration/"
                          "java-agent-configuration-config-file/"), S["small"])]
    return st


def make_pdf(crops):
    doc = BaseDocTemplate(str(OUT / "RED-step1-NR-vs-DD-comparison.pdf"),
                          pagesize=landscape(A4), leftMargin=MARGIN, rightMargin=MARGIN,
                          topMargin=14 * mm, bottomMargin=19 * mm,
                          title=TITLE, author="o11y-migrate")
    frame = Frame(MARGIN, 19 * mm, CONTENT_W, PAGE_H - 33 * mm, id="f", leftPadding=0,
                  rightPadding=0, topPadding=0, bottomPadding=0)
    doc.addPageTemplates([PageTemplate(id="p", frames=[frame], onPage=footer)])
    story = first_page()
    for w, label in zip(WIDGETS, ("Rate", "Errors", "Duration")):
        story += widget_page(w, crops, label)
    story += last_page()
    doc.build(story)


if __name__ == "__main__":
    crops = make_crops()
    make_png()
    make_pdf(crops)
    print("done")
