#!/usr/bin/env python3
"""Summarize the audit table samples of one soak (scripts/soak-audit-sample.sh) as Markdown.

    python3 scripts/soak-audit-report.py soak-results/<run>/audit

Reads meta.txt, pg.csv (one row a minute), metrics.txt (gateway latency histogram every 10 s),
gateway.log and postgres.log. Stdlib only. Prints two tables, the table by hour and each prune,
and writes report.json beside the samples. Hours count from the gateway's start, which is when
the hourly prune ticker starts.

Latency percentiles come from the gateway's histogram (buckets 5, 10, 25, 50, 100 ms and up),
interpolated inside a bucket, so read them as estimates. The counts of calls over 25 ms and
100 ms are exact.
"""
import csv, json, re, statistics, sys
from datetime import datetime, timedelta
from pathlib import Path

run = Path(sys.argv[1])
MB = 1048576
LE = ["0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10", "+Inf"]


def ts(s):
    s = s.rstrip("Z")
    if "." in s:
        a, b = s.split(".", 1)
        s = a + "." + b[:6]
    return datetime.fromisoformat(s)


start = ts(re.search(r"gateway_started=(\S+)", (run / "meta.txt").read_text()).group(1))
hours = lambda t: (t - start).total_seconds() / 3600

prunes = []  # (time the log line was written, rows)
for line in (run / "gateway.log").open(errors="replace"):
    if '"pruned audit store"' in line:
        m = re.search(r'"rows":(\d+)', line)
        prunes.append((ts(line.split()[0]), int(m.group(1)) if m else 0))

vacuums, deletes = [], []
lines = (run / "postgres.log").read_text(errors="replace").splitlines()
for i, line in enumerate(lines):
    if 'automatic vacuum of table "gamewarden.public.audit_events"' in line:
        block = "\n".join(lines[i:i + 14])
        el = re.search(r"elapsed: ([\d.]+) s", block)
        rem = re.search(r"tuples: (\d+) removed", block)
        vacuums.append(dict(t=ts(line.split()[0]), s=float(el.group(1)) if el else 0.0, removed=int(rem.group(1)) if rem else 0))
    m = re.search(r"duration: ([\d.]+) ms\s+(?:statement|execute [^:]*):\s*DELETE FROM audit_events", line)
    if m:
        deletes.append((ts(line.split()[0]), float(m.group(1))))

pg = [r for r in csv.DictReader((run / "pg.csv").open()) if r.get("ts")]
for r in pg:
    r["t"] = ts(r["ts"])

snap = {}
for line in (run / "metrics.txt").open():
    t, rest = line.split(" ", 1)
    m = re.match(r'gateway_call_duration_seconds_bucket\{tool="[^"]+",le="([^"]+)"\} (\S+)', rest)
    if m:
        d = snap.setdefault(t, {})
        d[m.group(1)] = d.get(m.group(1), 0) + float(m.group(2))
stamps = sorted(snap)


def window(t0, t1):
    """Histogram delta between the samples nearest t0 and t1."""
    a = min(stamps, key=lambda s: abs(ts(s) - t0))
    b = min(stamps, key=lambda s: abs(ts(s) - t1))
    return {le: snap[b].get(le, 0) - snap[a].get(le, 0) for le in LE}


def pct(d, q):
    n = d["+Inf"]
    if n <= 0:
        return None
    target, pc, pb = q * n, 0.0, 0.0
    for le in LE:
        if d[le] >= target:
            if le == "+Inf":
                return float("inf")
            b = float(le)
            return (pb + (b - pb) * (target - pc) / max(d[le] - pc, 1e-9)) * 1000
        pc, pb = d[le], float(le)


over = lambda d, le: int(d["+Inf"] - d[le])

# Per-minute p99 for the whole run, to compare a prune minute with an ordinary one.
minutes = []
i = 0
while i + 6 < len(stamps):
    d = {le: snap[stamps[i + 6]].get(le, 0) - snap[stamps[i]].get(le, 0) for le in LE}
    if d["+Inf"] > 1000:
        minutes.append((ts(stamps[i]), pct(d, 0.99)))
    i += 6
busy = [t for t, _ in prunes] +[v["t"] for v in vacuums if v["removed"]]
quiet = [p for t, p in minutes if all(abs((t - b).total_seconds()) > 180 for b in busy)]

out = {"gateway_started": str(start), "pg_samples": len(pg), "by_hour": [], "prunes": []}
print(f"Gateway started {start:%Y-%m-%d %H:%M:%S} UTC; {len(pg)} Postgres samples, one a minute; "
      f"{len(stamps)} latency samples, one every 10 s.\n")
print("| Hour | Total | Heap | Indexes (pkey, player, tenant, time) | Live rows | Peak dead rows | Autovacuums |")
print("|---|---|---|---|---|---|---|")
last_h = int(hours(pg[-1]["t"])) if pg else 0
for h in range(1, last_h + 2):
    upto = [r for r in pg if hours(r["t"]) <= h]
    inside = [r for r in pg if h - 1 < hours(r["t"]) <= h]
    if not upto or not inside:
        continue
    r = upto[-1]
    mib = lambda k: round(int(r[k]) / MB, 1)
    row = dict(hour=round(hours(r["t"]), 2), total_mib=mib("total_bytes"), heap_mib=mib("heap_bytes"),
               idx_mib=[mib("pkey_bytes"), mib("player_idx_bytes"), mib("tenant_idx_bytes"), mib("time_idx_bytes")],
               live=int(r["n_live_tup"]), peak_dead=max(int(x["n_dead_tup"]) for x in inside), autovacuums=int(r["autovacuum_count"]))
    out["by_hour"].append(row)
    print(f"| {row['hour']:.2f} | {row['total_mib']} MiB | {row['heap_mib']} MiB | {', '.join(map(str, row['idx_mib']))} MiB "
          f"| {row['live']:,} | {row['peak_dead']:,} | {row['autovacuums']} |")

q99 = statistics.median(quiet) if quiet else None
print(f"\nMedian per-minute p99 away from prunes and their vacuums (more than 3 minutes off): "
      f"{q99:.1f} ms over {len(quiet)} minutes.\n" if q99 is not None else "")
if not prunes:
    print("No prune ran: the gateway prunes once an hour, so run longer than an hour (two to see a delete).")
if prunes:
    print("| Prune at hour | Rows deleted | DELETE | Vacuum after it | Calls in the 60 s from the DELETE start | Over 25 ms | Over 100 ms | p99 | Insert mean, max in that minute |")
    print("|---|---|---|---|---|---|---|---|---|")
for t, rows in prunes:
    dl = min(deletes, key=lambda d: abs((d[0] - t).total_seconds()), default=None)
    ms = dl[1] if dl and abs((dl[0] - t).total_seconds()) < 60 else None
    begin = t - timedelta(milliseconds=ms or 0)
    vac = next((v for v in vacuums if v["removed"] and timedelta(0) <= v["t"] - t <= timedelta(minutes=10)), None)
    d = window(begin, begin + timedelta(seconds=60))
    ins = next((r for r in pg if r["t"] > t), None)
    p = dict(hour=round(hours(t), 2), rows=rows, delete_ms=ms, vacuum_s=vac["s"] if vac else None,
             vacuum_after_s=round((vac["t"] - t).total_seconds()) if vac else None, calls=int(d["+Inf"]),
             over_25ms=over(d, "0.025"), over_100ms=over(d, "0.1"), p99_ms=round(pct(d, 0.99) or 0, 1),
             insert_mean_ms=float(ins["ins_mean_ms"]) if ins else None, insert_max_ms=float(ins["ins_max_ms"]) if ins else None)
    out["prunes"].append(p)
    vtxt = f"{p['vacuum_s']} s, {p['vacuum_after_s']} s later" if vac else "none within 10 min"
    print(f"| {p['hour']:.2f} | {rows:,} | {ms if ms is not None else 'under 50'} ms | {vtxt} | {p['calls']:,} | {p['over_25ms']} "
          f"| {p['over_100ms']} | {p['p99_ms']} ms | {p['insert_mean_ms']} ms, {p['insert_max_ms']} ms |")
out["quiet_minute_p99_median_ms"] = q99
(run / "report.json").write_text(json.dumps(out, indent=1, default=str) + "\n")
