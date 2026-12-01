#!/usr/bin/env bash
# Samples the audit table during a soak. scripts/soak.sh starts it with AUDIT_SAMPLE=1:
#
#   scripts/soak-audit-sample.sh PROJECT OPS_ADDR OUTDIR
#
# Every 60 s, through psql in the soak's Postgres container: size of audit_events and each index,
# live and dead rows, autovacuum counts, vacuum progress, and the INSERT and DELETE statistics
# of the last minute (pg_stat_statements, reset after each read). Every 10 s: the gateway's call
# latency histogram. It also follows the gateway and Postgres logs, for the prune and autovacuum
# lines. It stops when the containers are gone. Read the result with scripts/soak-audit-report.py.
set -u
P=$1; OPS=$2; OUT=$3
mkdir -p "$OUT"
cid() { docker ps -q --filter "label=com.docker.compose.project=$P" --filter "label=com.docker.compose.service=$1"; }
PGC=$(cid postgres); GWC=$(cid gateway)
[ -n "$PGC" ] && [ -n "$GWC" ] || { echo "soak-audit-sample: no postgres or gateway container in project $P" >&2; exit 1; }
psqlc() { docker exec -i "$PGC" psql -U gamewarden -d gamewarden -tAX -F, "$@"; }
echo "gateway_started=$(docker inspect -f '{{.State.StartedAt}}' "$GWC")" > "$OUT/meta.txt"
docker logs -f -t "$GWC" > "$OUT/gateway.log" 2>&1 &
docker logs -f -t "$PGC" > "$OUT/postgres.log" 2>&1 &
psqlc -c "create extension if not exists pg_stat_statements" >/dev/null
psqlc -c "select pg_stat_statements_reset()" >/dev/null
echo "ts,total_bytes,heap_bytes,pkey_bytes,player_idx_bytes,tenant_idx_bytes,time_idx_bytes,n_live_tup,n_dead_tup,n_tup_ins,n_tup_del,last_autovacuum,autovacuum_count,last_autoanalyze,autoanalyze_count,vacuum_phase,ins_calls,ins_mean_ms,ins_max_ms,del_calls,del_total_ms,del_max_ms,db_bytes" > "$OUT/pg.csv"
(
while docker inspect "$PGC" >/dev/null 2>&1; do
  psqlc > "$OUT/.last" 2>>"$OUT/sampler-errors.txt" <<'SQL'
select to_char(clock_timestamp() at time zone 'utc','YYYY-MM-DD"T"HH24:MI:SS"Z"'),
 pg_total_relation_size('audit_events'), pg_relation_size('audit_events'),
 pg_relation_size('audit_events_pkey'), pg_relation_size('audit_events_player'),
 pg_relation_size('audit_events_tenant'), pg_relation_size('audit_events_time'),
 s.n_live_tup, s.n_dead_tup, s.n_tup_ins, s.n_tup_del,
 coalesce(to_char(s.last_autovacuum at time zone 'utc','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''), s.autovacuum_count,
 coalesce(to_char(s.last_autoanalyze at time zone 'utc','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''), s.autoanalyze_count,
 coalesce((select phase from pg_stat_progress_vacuum v where v.relid = 'audit_events'::regclass limit 1),''),
 coalesce((select sum(calls) from pg_stat_statements where query like 'INSERT INTO audit_events%'),0),
 coalesce((select round((sum(total_exec_time)/nullif(sum(calls),0))::numeric,3) from pg_stat_statements where query like 'INSERT INTO audit_events%'),0),
 coalesce((select round(max(max_exec_time)::numeric,3) from pg_stat_statements where query like 'INSERT INTO audit_events%'),0),
 coalesce((select sum(calls) from pg_stat_statements where query like 'DELETE FROM audit_events%'),0),
 coalesce((select round(sum(total_exec_time)::numeric,1) from pg_stat_statements where query like 'DELETE FROM audit_events%'),0),
 coalesce((select round(max(max_exec_time)::numeric,1) from pg_stat_statements where query like 'DELETE FROM audit_events%'),0),
 pg_database_size(current_database())
from pg_stat_user_tables s where s.relname = 'audit_events';
select pg_stat_statements_reset();
SQL
  head -1 "$OUT/.last" | grep . >> "$OUT/pg.csv"
  sleep 60
done ) &
(
while docker inspect "$GWC" >/dev/null 2>&1; do
  t=$(date -u +%FT%TZ)
  curl -s "http://$OPS/metrics" 2>/dev/null | grep -E '^gateway_call_duration_seconds_(bucket|count|sum)' | sed "s/^/$t /" >> "$OUT/metrics.txt"
  sleep 10
done ) &
wait
