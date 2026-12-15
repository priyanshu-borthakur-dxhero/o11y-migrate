"""Where does New Relic's client span sit inside the app's own stopwatch for the same call?

Join NR client spans (trace.id + path) with the NR copy's Http.java log line for that call
(NR-LINKING trace id + path). App start = log time - duration_ms. Report the gap at the start
(span start - app start) and at the end (app end - span end), by caller and path.
"""
import json, os, re, statistics, urllib.request
from collections import defaultdict
from datetime import datetime

FROM, TO = 1797338820000, 1797339720000
ROOT = r"C:\Users\dandy\OneDrive\Desktop\DxHero\Code"
key = next(l.split("=", 1)[1].strip() for l in open(os.path.join(ROOT, ".o11y-migrate-keys.env"), encoding="utf-8")
           if l.startswith("NEW_RELIC_USER_KEY="))

def nrql(q):
    body = json.dumps({"query": '{ actor { account(id: 8835323) { nrql(query: "%s", timeout: 60) { results } } } }' % q}).encode()
    req = urllib.request.Request("https://api.newrelic.com/graphql", body, {"API-Key": key, "Content-Type": "application/json"})
    return json.load(urllib.request.urlopen(req, timeout=90))["data"]["actor"]["account"]["nrql"]["results"]

def norm(path):
    return "/".join("{id}" if s.isdigit() else s for s in path.split("/"))

spans = {}
for r in json.load(open(os.path.join(os.path.dirname(__file__), "nr_spans.json"), encoding="utf-8-sig")):
    path = norm(re.sub(r"^https?://[^/]+", "", r["url"]).split("?")[0])
    spans[(r["trace"], r["caller"], path)] = (r["ts"], r["dur"])

LO, HI = "2026-12-15T18:17:00", "2026-12-15T18:32:00"
gaps = defaultdict(lambda: ([], [], [], []))
with open(os.path.join(ROOT, r"apm-test-apps-nr\java-app\logs\java-apm-test.log"), encoding="utf-8", errors="replace") as fh:
    for line in fh:
        if '"downstream.call"' not in line or not (LO <= line[15:34] < HI):
            continue
        r = json.loads(line)
        p = r["message"][r["message"].find("NR-LINKING|"):].split("|")
        caller, trace = p[5], p[3]
        k = (trace, caller, norm(r["http.url_details.path"]))
        if k not in spans:
            continue
        end_ms = datetime.fromisoformat(r["@timestamp"]).timestamp() * 1000
        app_start = end_ms - r["duration_ms"]
        s_start, s_dur = spans[k]
        g = gaps[(caller, k[2])]
        g[0].append(s_start - app_start)                 # app work before the span starts
        g[1].append((app_start + r["duration_ms"]) - (s_start + s_dur))  # app work after the span ends (incl. logging)
        g[2].append(r["duration_ms"])
        g[3].append(s_dur)

print(f"{'caller':14} {'path':16} {'n':>5} {'app ms':>7} {'span ms':>8} {'gap@start':>10} {'gap@end':>8}")
for (c, path), (a, b, d, s) in sorted(gaps.items()):
    if len(a) < 20:
        continue
    m = statistics.median
    print(f"{c:14} {path:16} {len(a):5} {m(d):7.2f} {m(s):8.2f} {m(a):10.2f} {m(b):8.2f}")
