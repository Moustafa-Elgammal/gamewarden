# Design note: audit table partitioning and retention

Status: not needed yet, confirmed on a full 30 day table (see "Result at 30 days"). The gateway
prunes in portions instead. Nothing else here is built. Repeat the measurement with the
`audit-volume` or `soak-audit` workflow before reopening this note.
Scope: how the `audit_events` table is kept small on a long-running pilot.

## The problem

Every call writes one row (`internal/audit/pgstore`). Retention is a loop that
deletes older rows once an hour (`auditPruneLoop`, default 30 days).

At the soak rate of 100 calls per second that is 8.6 million rows a day and about 260 million rows
in the 30 day window. A plain `DELETE` of one hour of rows (360,000) has these costs:

- Deleted rows stay as dead tuples until autovacuum visits them. The table and its three indexes
  stay at their peak size, and the heap rarely shrinks without `VACUUM FULL`.
- The delete and the vacuum that follows compete with the insert path for I/O.
- Index entries for deleted rows are removed only by vacuum, so the `(tenant, id DESC)` indexes bloat.

The first step of this note was to measure it. See "Baseline result".

## Baseline result

One run on 2026-12-01, on a laptop (Docker Desktop, 8 CPUs, 8 GB) with the compose stack: one
gateway writing one `INSERT` per call, Redis, Postgres 17 with default settings and the fake
backend. 100 calls per second from 2,000 players with `--audit-retention=1h`
(`AUDIT_RETENTION=1h AUDIT_SAMPLE=1 scripts/soak.sh`). Postgres was sampled every 60 seconds
(sizes, `pg_stat_user_tables`, per-minute `INSERT` and `DELETE` timings from `pg_stat_statements`),
the gateway's latency histogram every 10 seconds, and Postgres logged every autovacuum.

The run was planned for 6 hours and stopped at 3.5 hours, so it covers two prunes that deleted
rows (hours 2 and 3; the hour 1 prune had nothing older than an hour). Other compose stacks ran on
the same laptop, which shows as latency noise unrelated to the prune (below).

Sizes, hours counted from the gateway's start (the prune ticker starts with it):

| Hour | `audit_events` total | Heap | Indexes: pkey, player, tenant, time | Live rows | Peak dead rows |
|---|---|---|---|---|---|
| 1 | 102.4 MiB | 52.3 MiB | 7.6, 15.7, 19.1, 7.6 MiB | 354,515 | 0 |
| 2 | 220.2 MiB | 105.3 MiB | 15.3, 45.7, 38.5, 15.3 MiB | 714,001 | 0 |
| 3 | 223.8 MiB | 106.4 MiB | 15.5, 47.5, 38.9, 15.5 MiB | 713,010 | 359,445 |
| 3.5 | 223.8 MiB | 106.4 MiB | 15.5, 47.5, 38.9, 15.5 MiB | 538,905 | 358,416 |

No size was measured at hours 4 and 6 because the run stopped. From the first prune to 3.5 hours the total
stayed between 222.9 and 223.8 MiB and the heap did not grow at all: new rows went into the space
the vacuum freed.

Each prune:

| Prune | Rows deleted | `DELETE` time | Autovacuum after it | Calls over 100 ms in the next 60 s | p99 in those 60 s | `INSERT` mean, max that minute |
|---|---|---|---|---|---|---|
| Hour 2 | 359,445 | 0.80 s | took 5.6 s, done 36 s later, removed all 359,445 dead rows | 7 of 6,050 | 9.4 ms | 0.42 ms, 162 ms |
| Hour 3 | 358,415 | 3.01 s | took 6.5 s, done 35 s later, removed all 358,416 dead rows | 23 of 6,014 | 42.3 ms | 1.05 ms, 355 ms |

For comparison, away from the prunes (more than 3 minutes off) the median per-minute p99 was
9.8 ms and the `INSERT` mean 0.13 ms. p99 values are interpolated from the gateway's histogram
buckets (5, 10, 25, 50, 100 ms), so they are estimates; the counts over 100 ms are exact.

What the numbers say:

- **Size levels off.** With hourly pruning the table holds between one and two hours of rows, and
  it stopped growing as soon as the first prune ran. Each vacuum marked a third to a half of every
  index's pages reusable, and the four indexes together grew by 2.6 MiB between hours 2 and 3.5.
- **Vacuum keeps up.** The autovacuum that finished 35 to 36 seconds after each `DELETE` removed
  every dead row from it, in 5.6 and 6.5 seconds. Every other sample showed 0 dead rows, and one
  showed 1.
- **The prune is a small blip on the insert path.** At hour 2 the slowest `INSERT` that minute
  took 162 ms and 7 calls went over 100 ms. At hour 3 the `DELETE` took 3 seconds and 23 calls went
  over 100 ms. The worst stall of the run, 311 calls over 1 second, started 50 seconds *before* the
  hour 3 `DELETE`, when every Postgres statement slowed down (including the manifest poll), so it
  was the shared laptop, not the prune.

Decision: **not needed yet.** The plain table with an hourly `DELETE` stayed flat and vacuum kept
up. What the run does not cover: a 30 day window, where the table (about 78 GB at 100 calls per
second) no longer fits in memory and each hourly `DELETE` and vacuum read cold pages; hours 4 to 6;
and a quiet machine. The hourly `DELETE` itself is the same size at any retention (one hour of
rows), so the result carries over except for cache effects. Reopen this note if the `soak-audit`
workflow, or a pilot's own metrics, show the table or its indexes growing past the retention
window, dead rows that outlive the next vacuum, or `DELETE` times over a few seconds.

## Result at 30 days

Two runs on a GitHub hosted runner on 2026-12-31 with the `audit-volume` workflow: rows bulk loaded
at 100 per second from 2,000 players, then 100 inserts per second while the gateway's own code pruned
and Postgres vacuumed. Insert times are the slowest seen. The gateway gives up an insert, and loses
its event, after 2 seconds.

**A full window**, 260 million rows, 38 GiB of heap and 31 GiB of indexes, with one `DELETE` for each
prune as it was then:

| Prune | Rows | `DELETE` | Slowest insert | Vacuum | Slowest insert |
|---|---|---|---|---|---|
| Hourly (3 runs) | 360,000 | 0.26 s | 7 ms | 0.2 to 0.6 s | 5 ms |
| Backlog of 6 days | 51.8 million | 68 s | 2.0 s | 686 s | 2.0 s |

The hourly prune costs nothing noticeable at full size, and the activity feed answered in 65 ms or
less. The run lost 253 of 81,621 events. Not all of that is the backlog: inserts also reached 2
seconds in the minute before the first prune, right after the bulk load.

**Pruning in portions.** Because of that run the gateway now deletes 10,000 rows at a time and rests
after each portion for as long as it took. The second run compares both ways on one machine, with 27
million rows (7 GiB) and Postgres limited to 2 GiB of memory:

| Backlog of 10 million rows | `DELETE` | Slowest insert | Vacuum | Slowest insert |
|---|---|---|---|---|
| In portions | 96 s | 0.38 s | 147 s | 0.74 s |
| One `DELETE` | 23 s | 1.4 s | 167 s | 1.0 s |

An hourly prune in portions took about 3 seconds, with no insert over 103 ms. No event was lost in
this run, either way. So it shows that portions keep the longest wait well under the limit where one
`DELETE` came close to it. It does not show that an event can never be lost: the vacuum after a large
backlog is not changed by this, and a slower disk or a larger backlog can still reach 2 seconds.

Decision: **partitioning is still not needed.** The normal hourly prune is cheap at 30 days. A large
backlog appears only after days without a prune or when the retention is made much shorter; do the
latter at a quiet hour. Reopen this note when a pilot's own metrics show inserts lost during a prune.

## Proposal

Partition `audit_events` by `RANGE (time)`, one partition per day. Retention becomes
`DROP TABLE` on whole partitions: instant, no dead tuples, no vacuum, space returned to the
operating system.

```sql
CREATE TABLE audit_events (
  id bigint GENERATED ALWAYS AS IDENTITY,
  tenant text NOT NULL, player text NOT NULL, tool text NOT NULL, tier text NOT NULL,
  outcome text NOT NULL, code text NOT NULL, args_sha text NOT NULL,
  time timestamptz NOT NULL,
  PRIMARY KEY (time, id)
) PARTITION BY RANGE (time);
CREATE INDEX ON audit_events (tenant, player, id DESC);
CREATE INDEX ON audit_events (tenant, id DESC);
```

Things that change, and the decisions:

1. **Primary key.** A unique index on a partitioned table must include the partition key, so the key
   becomes `(time, id)`. `id` stays unique in practice because it comes from one sequence, and
   nothing relies on a database constraint for that.
2. **The activity feed keeps its `before` cursor on `id`.** Feed queries filter by tenant and order by
   `id DESC LIMIT n`. Postgres plans that as a merge of per-partition index scans, so a query touches
   only as many partitions as it needs to fill the page. The `since` filter adds a `time` bound, which
   prunes partitions outright. No API change.
3. **Creating partitions.** The gateway creates today's and the next three days' partitions in the
   same hourly loop that prunes. It takes `pg_try_advisory_lock` so that only one replica does it. A
   `DEFAULT` partition catches rows if the loop has been down for longer than the look-ahead, so an
   insert never fails because a partition is missing. A non-empty default partition raises an
   alert.
4. **Retention.** The loop drops partitions whose upper bound is older than `--audit-retention`.
   Retention granularity becomes one day: events live up to a day longer than configured, never
   shorter.
5. **Migration.** Opt-in with `--audit-partition` (off by default). On first start with the flag the
   gateway checks `pg_class.relkind` of `audit_events`:
   - missing: create the partitioned table;
   - `r` (the current plain table): rename it to `audit_events_legacy`, create the partitioned table,
     and read from both (a `UNION ALL` in `Query`) until the legacy table is older than the
     retention, then drop it. The `Query` change is small because both have the same columns;
   - `p`: nothing to do.

   There is no in-place conversion and no long lock: the rename is instant, and old rows are never
   copied. The cost is a two-table read for up to one retention period.
6. **Batching writer.** Unchanged. `COPY` or multi-row `INSERT` into a partitioned table routes each
   row, which costs a little CPU per row. To be measured in the same soak.

## What this does not do

- It does not change what is stored. Arguments are still never stored, only their hash.
- It does not give per-tenant retention. All tenants share the one window. That would need
  partitioning by tenant as well and is not worth the complexity before a second tenant exists.
- It does not export events elsewhere. For an immutable archive, ship the slog lines to a log store.

## Plan

1. **Measure the baseline.** A 6 hour soak at 100 per second with `--audit-retention=1h`, so
   deletes start early: table and index size, vacuum time, p99 during the prune, and insert latency.
   Decide from the numbers whether the work is worth doing. If the plain table stays flat, close this
   note as "not needed yet". Done (3.5 hours, see "Baseline result"): not needed yet. The
   `soak-audit` workflow (`.github/workflows/soak-audit.yml`, started by hand) repeats it for up to
   5 hours on a hosted runner.
2. Build `--audit-partition` behind the flag with a test for each state of the migration
   (missing, plain, partitioned) and for the missing-partition fallback.
3. Repeat the soak with the flag and compare. Add the result to the runbook.

## Open questions

- Daily or hourly partitions? Daily is easy to reason about. Hourly keeps `DROP` granularity close
  to the setting, but makes 720 partitions on a 30 day window, which slows planning. Start with daily.
- Should `--audit-retention` accept values under one day once partitioned? Probably not: it would
  silently round up.
