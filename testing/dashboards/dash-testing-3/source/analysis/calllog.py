"""App-measured outbound call duration (Http.java stopwatch) per caller -> path, 12:47-13:02 UTC.

DD copy: per-service JSON logs (current + rotated .gz). NR copy: shared JSON log java-apm-test.log.
"""
import gzip, json, glob, os, statistics, sys
from collections import defaultdict

LO, HI = "2026-12-15T18:17:00", "2026-12-15T18:32:00"   # IST, same as 12:47-13:02 UTC
ROOT = r"C:\Users\dandy\OneDrive\Desktop\DxHero\Code"

def scan(paths, service_of):
    acc = defaultdict(list)
    for p in paths:
        op = gzip.open if p.endswith(".gz") else open
        with op(p, "rt", encoding="utf-8", errors="replace") as fh:
            for line in fh:
                if '"downstream.call"' not in line:
                    continue
                ts = line[15:34]
                if not (LO <= ts < HI):
                    continue
                try:
                    r = json.loads(line)
                except ValueError:
                    continue
                svc = service_of(r)
                if svc not in ("order-service", "api-gateway"):
                    continue
                path = r.get("http.url_details.path", "")
                segs = path.split("/")
                path = "/".join("{id}" if s.isdigit() else s for s in segs)
                acc[(svc, path)].append(r["duration_ms"])
    return acc

dd_paths = sorted(glob.glob(os.path.join(ROOT, r"apm-test-apps\java-app\logs\order-service*")) +
                  glob.glob(os.path.join(ROOT, r"apm-test-apps\java-app\logs\api-gateway*")))
dd = scan(dd_paths, lambda r: r.get("dd.service") or r.get("service"))

def nr_service(r):
    msg = r.get("message", "")
    i = msg.find("NR-LINKING|")
    if i < 0:
        return None
    parts = msg[i:].split("|")
    return parts[5] if len(parts) > 5 else None

nr = scan([os.path.join(ROOT, r"apm-test-apps-nr\java-app\logs\java-apm-test.log")], nr_service)

print(f"{'caller':14} {'path':16} {'NR n':>7} {'NR avg':>8} {'NR p50':>7} {'DD n':>7} {'DD avg':>8} {'DD p50':>7}")
for k in sorted(set(dd) | set(nr)):
    a, b = nr.get(k, []), dd.get(k, [])
    f = lambda v, fn: f"{fn(v):.2f}" if v else "-"
    print(f"{k[0]:14} {k[1]:16} {len(a):7} {f(a, statistics.mean):>8} {f(a, statistics.median):>7} {len(b):7} {f(b, statistics.mean):>8} {f(b, statistics.median):>7}")
