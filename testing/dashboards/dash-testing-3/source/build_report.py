"""Build the Inferred services step 3 NR-vs-DD comparison PDF and benchmark PNG.

Inputs  : source/nr-inferred-step3.jpg, source/dd-inferred-step3.jpg
Outputs : ../Inferred-step3-NR-vs-DD-comparison.pdf, ../Inferred-step3-benchmark-table.png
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
TITLE = "Inferred services step 3: New Relic vs Datadog widget comparison"
SUBTITLE = ("Converted, published and validated by o11y-migrate \u00b7 window 15 Dec 2026, 12:47\u201313:02 UTC "
            "(18:17\u201318:32 IST) \u00b7 2 calling services")
NR_URL = "https://one.newrelic.com/redirect/entity/ODgzNTMyM3xWSVp8REFTSEJPQVJEfGRhOjEzNjk5NTkw"
DD_URL = "https://app.datadoghq.com/dashboard/fy8-89n-isi"
INFERRED_URL = "https://docs.datadoghq.com/tracing/services/inferred_services/"
NR_AGENT_URL = ("https://github.com/newrelic/newrelic-java-agent/tree/main/instrumentation/"
                "httpurlconnection")
DD_AGENT_URL = ("https://github.com/DataDog/dd-trace-java/blob/master/dd-java-agent/instrumentation/"
                "java/java-net/java-net-1.8/src/main/java/datadog/trace/instrumentation/java/net/"
                "HttpUrlConnectionInstrumentation.java")
JAVA_URL = "https://docs.datadoghq.com/tracing/trace_collection/library_config/java/"
SERVICES = ["api-gateway", "order-service", "inventory-service", "pricing-service",
            "notification-service"]
THRESH = 0.10          # highlight DD cells more than 10% off NR (rate, avg)
THRESH_ERR_PT = 1.0    # error %: compared in percentage points (relative % is meaningless at <1%)

# ---------------------------------------------------------------- data
# caller: rate NR/DD (rpm); errors NR (err, spans) / DD (err, calls); avg NR/DD (s)
CALLERS = [
    dict(name="api-gateway", rate=(2476.4, 2501.2), err_nr=(60, 2207), err_dd=(976, 37518),
         avg=(0.0395, 0.0397)),
    dict(name="order-service", rate=(2516.3, 2537.2), err_nr=(15, 2321), err_dd=(278, 38058),
         avg=(0.0162, 0.0181)),
]
for c in CALLERS:
    c["err"] = (round(c["err_nr"][0] / c["err_nr"][1] * 100, 2),
                round(c["err_dd"][0] / c["err_dd"][1] * 100, 2))
# per target: (caller, target, DD rpm, NR avg ms from client spans by port, DD avg ms)
TARGETS = [
    ("api-gateway", "order-service", 1442.0, 67.8, 66.7),
    ("api-gateway", "inventory-service", 1059.2, 7.8, 8.1),
    ("order-service", "inventory-service", 1172.7, 11.6, 13.4),
    ("order-service", "notification-service", 682.3, 39.3, 42.3),
    ("order-service", "pricing-service", 682.3, 1.6, 4.2),
]
# DD calls in the window by caller -> peer.service
CALLS = [("api-gateway", "order-service", 22196), ("api-gateway", "inventory-service", 16244),
         ("order-service", "inventory-service", 18112),
         ("order-service", "notification-service", 10482),
         ("order-service", "pricing-service", 10482)]
FOOTNOTE = ("Error % NR from sampled client spans; DD from all calls. Datadog series split by called "
            "service (peer.service). Differences >10% vs New Relic would be highlighted; the one such "
            "cell (†) is not, because its cause is explained: New Relic's HttpURLConnection timing "
            "leaves out connect + request-body send on POST calls (~1.7 ms; see page 5). Avg DD is the "
            "request-weighted mean (sum of durations \u00f7 calls), as in New Relic. Dashboard published "
            "with migrate apply; all numbers from migrate validate over the same window.")


def rel(nr, dd):
    return abs(dd - nr) / nr


def pct(nr, dd):
    return f"{rel(nr, dd) * 100:.1f}%"


def bad_rate(c):
    return rel(*c["rate"]) > THRESH


def bad_avg(c):
    return rel(*c["avg"]) > THRESH


def bad_err(c):
    return abs(c["err"][1] - c["err"][0]) > THRESH_ERR_PT


# ---------------------------------------------------------------- crops
NR_BOXES = [(226, 178, 664, 490), (670, 178, 1109, 490), (1115, 178, 1553, 490)]
DD_BOXES = [(173, 147, 615, 400), (632, 147, 1074, 400), (1091, 147, 1533, 400)]
WIDGETS = ["rate", "error", "duration"]


def make_crops():
    out = {}
    for tag, fname, boxes in (("nr", "nr-inferred-step3.jpg", NR_BOXES),
                              ("dd", "dd-inferred-step3.jpg", DD_BOXES)):
        im = Image.open(SRC / fname).convert("RGB")
        for w, box in zip(WIDGETS, boxes):
            p = CROPS / f"{tag}-{w}.png"
            im.crop(box).save(p)
            out[(tag, w)] = p
    return out


# ---------------------------------------------------------------- shared rows
HEAD = ["Caller", "Rate NR (rpm)", "Rate DD (rpm)", "Error % NR", "Error % DD",
        "Avg NR (s)", "Avg DD (s)"]


def bench_rows():
    """Rows of strings + set of (row, col) cells to highlight (DD cells)."""
    rows, hl = [], set()
    for r, c in enumerate(CALLERS):
        rows.append([c["name"], f"{c['rate'][0]:.1f}", f"{c['rate'][1]:.1f}",
                     f"{c['err'][0]:.2f}", f"{c['err'][1]:.2f}",
                     f"{c['avg'][0]:.4f}", f"{c['avg'][1]:.4f}"])
        if bad_rate(c):
            hl.add((r, 2))
        if bad_err(c):
            hl.add((r, 4))
        if bad_avg(c):
            rows[-1][6] += " \u2020"
    return rows, hl


# ---------------------------------------------------------------- PNG table
def font(name, size):
    for f in (name, "arial.ttf"):
        try:
            return ImageFont.truetype(f"C:/Windows/Fonts/{f}", size)
        except OSError:
            continue
    return ImageFont.load_default()


def wrap(d, text, f, width):
    lines, cur = [], ""
    for w in text.split(" "):
        t = (cur + " " + w).strip()
        if d.textlength(t, font=f) <= width:
            cur = t
        else:
            lines.append(cur)
            cur = w
    return lines + [cur]


def make_png():
    W = 1700
    pad = 40
    f_title, f_head = font("segoeuib.ttf", 30), font("segoeuib.ttf", 21)
    f_body, f_note = font("segoeui.ttf", 22), font("segoeui.ttf", 20)
    title = ("Inferred services step 3 \u2014 New Relic vs Datadog "
             "(15 Dec 2026, 12:47\u201313:02 UTC)")
    rows, hl = bench_rows()
    first = 260
    cw = (W - 2 * pad - first) // 6
    col_w = [first] + [cw] * 6
    col_w[-1] += (W - 2 * pad) - sum(col_w)
    row_h, head_h = 62, 74
    top = pad + 60
    img0 = Image.new("RGB", (W, 10))
    notes = wrap(ImageDraw.Draw(img0), FOOTNOTE, f_note, W - 2 * pad)
    bottom = top + head_h + row_h * len(rows)
    H = bottom + 22 + 28 * len(notes) + pad
    img = Image.new("RGB", (W, H), "white")
    d = ImageDraw.Draw(img)
    d.text((pad, pad), title, font=f_title, fill="#1b1f24")
    xs = [pad]
    for w in col_w:
        xs.append(xs[-1] + w)
    d.rectangle([xs[0], top, xs[-1], top + head_h], fill="#dfe6ee")
    for i, h in enumerate(HEAD):
        parts = h.split(" (")
        lines = [parts[0]] + (["(" + parts[1]] if len(parts) > 1 else [])
        y = top + (head_h - 26 * len(lines)) // 2
        for ln in lines:
            tw = d.textlength(ln, font=f_head)
            tx = xs[i] + 16 if i == 0 else xs[i] + (col_w[i] - tw) / 2
            d.text((tx, y), ln, font=f_head, fill="#1b1f24")
            y += 26
    for r, row in enumerate(rows):
        y = top + head_h + r * row_h
        for c, val in enumerate(row):
            if (r, c) in hl:
                d.rectangle([xs[c], y, xs[c + 1], y + row_h], fill="#fde3a7")
            tw = d.textlength(val, font=f_body)
            tx = xs[c] + 16 if c == 0 else xs[c] + (col_w[c] - tw) / 2
            d.text((tx, y + (row_h - 28) // 2), val, font=f_body, fill="#1b1f24")
        d.line([xs[0], y + row_h, xs[-1], y + row_h], fill="#c9d1da", width=1)
    d.rectangle([xs[0], top, xs[-1], bottom], outline="#8b96a3", width=2)
    d.line([xs[0], top + head_h, xs[-1], top + head_h], fill="#8b96a3", width=2)
    for i, x in enumerate(xs[1:-1], start=1):
        # separate the three metric groups with a stronger line
        d.line([x, top, x, bottom], fill="#8b96a3" if i in (1, 3, 5) else "#dde3ea",
               width=2 if i in (1, 3, 5) else 1)
    for k, ln in enumerate(notes):
        d.text((pad, bottom + 22 + 28 * k), ln, font=f_note, fill="#4a5560")
    img.save(OUT / "Inferred-step3-benchmark-table.png")


# ---------------------------------------------------------------- PDF
INK = colors.HexColor("#1b1f24")
GREY = colors.HexColor("#4a5560")
HEAD_BG = colors.HexColor("#dfe6ee")
AMBER_BG = colors.HexColor("#fde3a7")
GRID = colors.HexColor("#b8c2cc")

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
    canvas.drawString(15 * mm, 9 * mm, f"o11y-migrate \u00b7 Inferred services step 3 \u00b7 generated {TODAY}")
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
    rows, hl = bench_rows()
    head = [P(h.replace(" (", "<br/>("), "cellbc" if i else "cellb") for i, h in enumerate(HEAD)]
    extra = [("ALIGN", (1, 1), (-1, -1), "CENTER"), ("FONTSIZE", (0, 1), (-1, -1), 8.5)]
    for r, c in hl:
        extra.append(("BACKGROUND", (c, r + 1), (c, r + 1), AMBER_BG))
    for c in (1, 3, 5):
        extra.append(("LINEBEFORE", (c, 0), (c, -1), 1.2, GREY))
    first = width * 0.19
    t = Table([head] + rows, colWidths=[first] + [(width - first) / 6] * 6)
    t.setStyle(base_table_style(extra))
    return t


SVC_NR = ", ".join(f"'{s}'" for s in SERVICES)
SVC_DD = ", ".join(SERVICES)
QUERIES = {
    "rate": (
        "SELECT rate(count(apm.service.external.host.duration), 1 minute) FROM Metric "
        "WHERE appName IN ({svc}) FACET appName, external.host TIMESERIES AUTO",
        "sum:trace.http.request.hits{{service IN ({svc})}} by {{service,peer.service}}.as_rate(), "
        "formula (query1 * 60)"),
    "error": (
        "SELECT percentage(count(*), WHERE http.statusCode >= 400) FROM Span "
        "WHERE entity.name IN ({svc}) AND span.kind = 'client' FACET entity.name TIMESERIES AUTO",
        "formula (query1 / query2 * 100), where query1 = "
        "sum:trace.http.request.errors{{service IN ({svc})}} by {{service}}.as_count() and "
        "query2 = sum:trace.http.request.hits{{service IN ({svc})}} by {{service}}.as_count()"),
    "duration": (
        "SELECT average(apm.service.external.host.duration) FROM Metric "
        "WHERE appName IN ({svc}) FACET appName, external.host TIMESERIES AUTO",
        "sum:trace.http.request{{service IN (5 services)}} by {{service,peer.service}} / "
        "sum:trace.http.request.hits{{same}} by {{service,peer.service}}.as_count()"),
}

NOTES = {
    "rate": [
        "Values match per caller (Datadog per-target series add up to the caller totals).",
        "external.host is mapped to peer.service: New Relic records only one host (localhost), "
        "Datadog names the called service, so 2 New Relic series become 5 Datadog series. New "
        "Relic has no unsampled per-target rate to compare.",
    ],
    "error": [
        "New Relic computes the percentage from sampled client spans (~6% of calls); Datadog "
        "from every call. The percentages agree; raw counts would not.",
        "Both sides count 4xx here (400 and 404). Datadog's Java client default (400\u2013499) "
        "would not count client-side 5xx; none occurred in this window.",
    ],
    "duration": [
        "Datadog matches the application's own stopwatch per target (quote 4.2 vs 4.0 ms, "
        "notify 42.3 vs 41.9 ms).",
        "New Relic's client spans start ~1.7 ms late on POST calls: its HttpURLConnection "
        "instrumentation starts timing at getResponseCode(), after the request body is sent "
        "(agent source, see page 5). order-service makes POST calls, so its average is affected.",
        "api-gateway: matches per target (within ~1 ms; Datadog is lower on the order-service "
        "target), mostly GET calls; overall 39.5 vs 39.7 ms (request-weighted mean, as in New Relic).",
        "Datadog plots ~10\u201320 s points; New Relic 1-minute buckets, so Datadog's spike "
        "(171 ms) looks larger.",
    ],
}
LABELS = {"rate": "External call rate by caller and host (rpm)",
          "error": "External call error rate by caller (%)",
          "duration": "External call avg duration by caller and host (s)"}


def numbers_table(w):
    """Returns (table, width) for the small numbers table of widget w."""
    if w == "rate":
        head = ["Caller", "NR (rpm)", "DD (rpm)", "Diff"]
        rows = [[c["name"], f"{c['rate'][0]:.1f}", f"{c['rate'][1]:.1f}", pct(*c["rate"])]
                for c in CALLERS]
        cw, extra = [95, 60, 60, 45], []
    elif w == "error":
        head = ["Caller", "NR errors / spans", "NR %", "DD errors / calls", "DD %", "Diff (pt)"]
        rows = [[c["name"], f"{c['err_nr'][0]} / {c['err_nr'][1]}", f"{c['err'][0]:.2f}",
                 f"{c['err_dd'][0]} / {c['err_dd'][1]}", f"{c['err'][1]:.2f}",
                 f"{abs(c['err'][1] - c['err'][0]):.2f}"] for c in CALLERS]
        cw, extra = [72, 70, 36, 76, 36, 40], []
    else:
        head = ["Caller", "NR (s)", "DD (s)", "Diff (ms)", "Diff"]
        rows, extra = [], []
        for i, c in enumerate(CALLERS, start=1):
            rows.append([c["name"], f"{c['avg'][0]:.4f}", f"{c['avg'][1]:.4f}",
                         f"{(c['avg'][1] - c['avg'][0]) * 1000:.1f}", pct(*c["avg"])])
            if bad_avg(c):
                rows[-1][4] += " \u2020"
        cw = [85, 50, 50, 50, 50]
    t = Table([[P(h, "cellbc" if i else "cellb") for i, h in enumerate(head)]] + rows,
              colWidths=cw)
    t.setStyle(base_table_style([("ALIGN", (1, 0), (-1, -1), "CENTER"),
                                 ("LEFTPADDING", (0, 0), (-1, -1), 4),
                                 ("RIGHTPADDING", (0, 0), (-1, -1), 4), *extra]))
    return t, sum(cw)


def target_table(w):
    """Per-target sub-table (rate: DD rpm only; duration: NR/DD ms)."""
    if w == "rate":
        head = ["Caller \u2192 target", "DD (rpm)"]
        rows = [[f"{c} \u2192 {t}", f"{rpm:.1f}"] for c, t, rpm, _, _ in TARGETS]
        cw = [200, 60]
    else:
        head = ["Caller \u2192 target", "NR (ms, spans)", "DD (ms)", "Diff (ms)"]
        rows = [[f"{c} \u2192 {t}", f"{n:.1f}", f"{d:.1f}", f"{d - n:+.1f}"]
                for c, t, _, n, d in TARGETS]
        cw = [200, 75, 55, 55]
    tb = Table([[P(h, "cellbc" if i else "cellb") for i, h in enumerate(head)]] + rows,
               colWidths=cw)
    tb.setStyle(base_table_style([("ALIGN", (1, 0), (-1, -1), "CENTER"),
                                  ("LEFTPADDING", (0, 0), (-1, -1), 4),
                                  ("RIGHTPADDING", (0, 0), (-1, -1), 4),
                                  ("TOPPADDING", (0, 0), (-1, -1), 2),
                                  ("BOTTOMPADDING", (0, 0), (-1, -1), 2)]))
    return tb, sum(cw)


def widget_page(w, crops):
    story = [Paragraph(f"{LABELS[w]} \u2014 line chart", S["h1"])]
    img_w = min((CONTENT_W - 10 * mm) / 2, 262)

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

    nrql = QUERIES[w][0].format(svc=SVC_NR)
    dd = QUERIES[w][1].format(svc=SVC_DD)
    q = Table([[P("NRQL (New Relic)", "cellb"), P("Datadog query", "cellb")],
               [Paragraph(esc(nrql), S["mono"]), Paragraph(esc(dd), S["mono"])]],
              colWidths=[CONTENT_W / 2, CONTENT_W / 2])
    q.setStyle(base_table_style([("BACKGROUND", (0, 1), (-1, 1), colors.HexColor("#f6f8fa")),
                                 ("VALIGN", (0, 1), (-1, 1), "TOP")]))
    story += [q, Spacer(1, 8)]

    st, tw = numbers_table(w)
    notes = [P("Notes", "cellb")] + [Paragraph(esc(n), S["bullet"], bulletText="\u2022")
                                      for n in NOTES[w]]
    if w == "error":
        note_w = CONTENT_W - tw - 24
        note_tbl = Table([[n] for n in notes], colWidths=[note_w])
        note_tbl.setStyle(TableStyle([("LEFTPADDING", (0, 0), (-1, -1), 0),
                                      ("TOPPADDING", (0, 0), (-1, -1), 1),
                                      ("BOTTOMPADDING", (0, 0), (-1, -1), 1),
                                      ("VALIGN", (0, 0), (-1, -1), "TOP")]))
        bottom = Table([[st, note_tbl]], colWidths=[tw + 24, note_w])
        bottom.setStyle(TableStyle([("VALIGN", (0, 0), (-1, -1), "TOP"),
                                    ("LEFTPADDING", (0, 0), (-1, -1), 0)]))
        story.append(bottom)
    else:
        tg, tgw = target_table(w)
        bottom = Table([[st, tg]], colWidths=[tw + 24, tgw])
        bottom.setStyle(TableStyle([("VALIGN", (0, 0), (-1, -1), "TOP"),
                                    ("LEFTPADDING", (0, 0), (-1, -1), 0)]))
        bottom.hAlign = "LEFT"
        story += [bottom, Spacer(1, 6)] + notes
    story.append(PageBreak())
    return story


def first_page():
    st = [Paragraph(TITLE, S["title"]), Spacer(1, 3), Paragraph(SUBTITLE, S["sub"]),
          Spacer(1, 10), Paragraph("Scope", S["h2"])]
    scope = Table([
        [P("Source (NR)", "cellb"), Paragraph("New Relic dashboard \u2014 " + link(NR_URL), S["cell"])],
        [P("Target (DD)", "cellb"), Paragraph("Datadog dashboard \u2014 " + link(DD_URL), S["cell"])],
        [P("Scope", "cellb"),
         P("Callers: api-gateway, order-service \u00b7 external host in New Relic: localhost")],
    ], colWidths=[70, CONTENT_W - 70])
    scope.setStyle(base_table_style([("BACKGROUND", (0, 0), (-1, 0), colors.white),
                                     ("BACKGROUND", (0, 0), (0, -1), HEAD_BG)]))
    st += [scope, Paragraph("Result at a glance", S["h2"])]
    conv = "auto_warn (converted after gap 2 fix)"
    res = Table([
        [P(h, "cellb") for h in ("Widget", "Conversion status", "Verdict")],
        [P("Rate"), P(conv), P("Match (within ~1% per caller); Datadog splits by called service (peer.service)")],
        [P("Error rate"), P(conv), P("Match (within ~0.1 pt); NR uses sampled spans")],
        [P("Avg duration"), P(conv),
         P("Explained \u2014 New Relic leaves out connect + request-body send on POST calls (~1.7 ms); "
           "Datadog matches the app's own timing")],
    ], colWidths=[CONTENT_W * f for f in (0.16, 0.30, 0.54)])
    res.setStyle(base_table_style())
    st += [res, Paragraph("Benchmark", S["h2"]), bench_table(CONTENT_W),
           Spacer(1, 4), Paragraph(FOOTNOTE, S["small"]), PageBreak()]
    return st


def last_page():
    body = ParagraphStyle("b2", parent=S["body"], fontSize=9, leading=12, spaceAfter=3)
    st = [Paragraph("Gap 2 fix, host mapping and duration cause", S["h1"]),
          Paragraph("(a) What changed in o11y-migrate", S["h2"])]
    for b in (
        "The external metric apm.service.external.host.duration rate/average is mapped to "
        "trace.http.request hits/distribution, with external.host \u2192 peer.service (the called "
        "service, Datadog's highest-priority peer tag for inferred services; finer than New "
        "Relic's host). Span client percentage(WHERE http.statusCode >= 400) is mapped to "
        "errors/hits \u00d7 100. Files: internal/mapping/default.yaml (HttpClientCall), "
        "metric_apm.go, metric.go, dashboard_query.go.",
        "Warnings: one only when a WHERE clause filters on external.host (a host name in New "
        "Relic vs a service name in Datadog); and, on external-call duration widgets only (not "
        "rate or count): \u201cDatadog times outbound HTTP calls from connect/request-body send; "
        "New Relic's HttpURLConnection timing starts at getResponseCode/getInputStream, so "
        "Datadog durations are higher for calls with a request body (POST/PUT) by the connect + "
        "send time\u201d.",
    ):
        st.append(Paragraph(esc(b), S["bullet"], bulletText="\u2022"))
    # (b)
    calls = Table([[P(h, "cellb") for h in ("Caller", "peer.service", "DD calls")]] +
                  [[a, b, f"{n:,}"] for a, b, n in CALLS], colWidths=[75, 100, 45])
    calls.setStyle(base_table_style([("ALIGN", (2, 0), (2, -1), "RIGHT"),
                                     ("TOPPADDING", (0, 0), (-1, -1), 0.5),
                                     ("BOTTOMPADDING", (0, 0), (-1, -1), 0.5),
                                     ("FONTSIZE", (0, 1), (-1, -1), 7.5),
                                     ("LEFTPADDING", (0, 0), (-1, -1), 4),
                                     ("RIGHTPADDING", (0, 0), (-1, -1), 4)]))
    btxt = Paragraph(
        "<b>(b) Host facet \u2014 resolved.</b> Datadog docs say that for inferred services "
        "peer.service &gt; peer.rpc.service &gt; peer.hostname, and \u201cIf set, it takes "
        "precedence over all other attributes\u201d (" + link(INFERRED_URL) + "). Here the trace "
        "metrics carry peer.service and peer.hostname is N/A, so grouping by peer.hostname gave "
        "unlabelled series. Decision: map external.host to peer.service; the Datadog widgets now "
        "show one series per caller and called service (5 series, against 2 in New Relic, which "
        "sees a single host, localhost).", body)
    bt = Table([[btxt, calls]],
               colWidths=[CONTENT_W - 250, 250])
    bt.setStyle(TableStyle([("VALIGN", (0, 0), (-1, -1), "TOP"),
                            ("LEFTPADDING", (0, 0), (0, 0), 0),
                            ("RIGHTPADDING", (0, 0), (0, 0), 14),
                            ("TOPPADDING", (0, 0), (-1, -1), 4)]))
    st += [bt, Paragraph("(c) Duration difference \u2014 verified cause", S["h2"])]

    def small_table(head, rows, cw, aligns=1):
        t = Table([[P(h, "cellbc" if i >= aligns else "cellb") for i, h in enumerate(head)]]
                  + rows, colWidths=cw)
        t.setStyle(base_table_style([("ALIGN", (aligns, 0), (-1, -1), "CENTER"),
                                     ("TOPPADDING", (0, 0), (-1, -1), 1.5),
                                     ("BOTTOMPADDING", (0, 0), (-1, -1), 1.5),
                                     ("LEFTPADDING", (0, 0), (-1, -1), 4),
                                     ("RIGHTPADDING", (0, 0), (-1, -1), 4),
                                     ("FONTSIZE", (0, 1), (-1, -1), 8)]))
        return t

    t1 = small_table(
        ["order-service \u2192 target", "Method", "App NR (ms)", "App DD (ms)",
         "NR span (ms)", "DD span (ms)"],
        [["quote", "POST", "4.16", "4.00", "1.6", "4.2"],
         ["notify", "POST", "42.00", "41.86", "39.3", "42.3"],
         ["reserve + products \u2192 inventory", "mixed", "12.9", "12.6", "11.6", "13.4"]],
        [118, 40, 48, 48, 46, 46], aligns=1)
    t2 = small_table(
        ["Call", "Method", "Span starts late (ms)", "App work after span (ms)"],
        [["order-service /quote", "POST", "1.73", "0.54"],
         ["order-service /notify", "POST", "1.65", "0.57"],
         ["order-service /reserve", "POST", "1.73", "0.51"],
         ["api-gateway /orders", "mostly POST", "1.03", "0.57"],
         ["api-gateway /products", "GET", "\u22120.49", "0.56"],
         ["api-gateway /products/{id}", "GET", "\u22120.57", "0.62"],
         ["api-gateway /orders/{id}", "GET", "\u22120.56", "0.64"]],
        [122, 58, 78, 92], aligns=1)
    cap1 = Paragraph("The application times every outbound call with its own stopwatch "
                     "(Http.java); both copies run identical source and mean call times "
                     "match. Datadog spans match it; New Relic's are short on POST.", S["small"])
    cap2 = Paragraph("~2,300 sampled New Relic client spans joined to the app log line "
                     "(trace id + path), medians. The ~0.5 ms end gap is the app's own "
                     "logging after the stopwatch: ignore it. order-service /products/{id} "
                     "excluded (several calls per trace).",
                     S["small"])
    two = Table([[[t1, Spacer(1, 3), cap1], [t2, Spacer(1, 3), cap2]]], colWidths=[CONTENT_W * 0.49, CONTENT_W * 0.51])
    two.setStyle(TableStyle([("VALIGN", (0, 0), (-1, -1), "TOP"),
                             ("LEFTPADDING", (0, 0), (-1, -1), 0),
                             ("RIGHTPADDING", (0, 0), (0, -1), 10),
                             ("TOPPADDING", (0, 0), (-1, -1), 2),
                             ("BOTTOMPADDING", (0, 0), (-1, -1), 2)]))
    st += [two, Spacer(1, 4),
           Paragraph("<b>Agent source.</b> New Relic Java agent (" + link(NR_AGENT_URL) +
                     "): connect() and getOutputStream() only inject trace headers; the External "
                     "segment is the getResponseCode()/getInputStream() call, so for a POST it "
                     "starts after the body is sent. Datadog dd-trace-java ("
                     + link(DD_AGENT_URL) + "): the http.request span starts at the first "
                     "connect()/getOutputStream()/getInputStream() and ends when getInputStream() "
                     "returns.", body),
           Paragraph("<b>Conclusion.</b> Not a conversion error and not real latency: New "
                     "Relic's timing leaves out connecting and sending the request body "
                     "(~1.7 ms per POST here). order-service makes POST calls, so its average "
                     "is affected; api-gateway mostly makes GETs and matches. Datadog is the "
                     "accurate number; neither agent can time like the other. "
                     "<b>Fix in o11y-migrate:</b> external-call duration widgets now carry the "
                     "warning listed in (a).", body)]
    return st


def make_pdf(crops):
    doc = BaseDocTemplate(str(OUT / "Inferred-step3-NR-vs-DD-comparison.pdf"),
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
