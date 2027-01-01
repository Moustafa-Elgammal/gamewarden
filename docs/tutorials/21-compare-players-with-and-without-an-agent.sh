#!/usr/bin/env bash
# Verifies tutorial 21 (docs/tutorials/21-compare-players-with-and-without-an-agent.md). Run from the repository root:
#   bash docs/tutorials/21-compare-players-with-and-without-an-agent.sh
# Needs only Docker (Compose v2). It starts its own stack and removes it on exit.
set -euo pipefail

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }
refuse() { case "$1" in *"$2"*) fail "must not contain: $2"$'\n'"got: $1" ;; *) printf 'ok: no %s\n' "$2" ;; esac; }
dc() { docker compose --progress quiet -p gamewarden-t21 -f examples/portal/compose.yml "$@"; }
WORK=$(mktemp -d)
WORK=$(cd "$WORK" && pwd -P)
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; docker rmi gamewarden-gwctl-t21 >/dev/null 2>&1 || true; rm -rf "$WORK"' EXIT
gwctl() { # gwctl NETWORK ARGUMENT...
  local net=$1
  shift
  docker run --rm --user "$(id -u):$(id -g)" -v "$WORK:/work" -w /work --network "$net" \
    -e GAMEWARDEN_ADMIN_SECRET gamewarden-gwctl-t21 "$@"
}

step "1. Start a game and give it some players"
dc down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build gateway-city
docker build --quiet --target gwctl -t gamewarden-gwctl-t21 .
ADDED=''
for _ in $(seq 60); do
  ADDED=$(dc exec -T postgres psql -U demo -d city -c "
    INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
    SELECT 'city', 'player-' || lpad(n::text, 3, '0'), 'get_city_state', 'read', 'ok', '', '',
      CASE WHEN n > 45 THEN timestamptz '2026-11-20 12:00Z' ELSE timestamptz '2026-12-21 12:00Z' + (n % 7) * interval '1 day' END
    FROM generate_series(1, 47) AS n" 2>/dev/null) && break
  sleep 1 # the gateway has not made its tables yet
done
expect "$ADDED" 'INSERT 0 47'

step "2. Write down who used an agent"
NET="container:$(dc ps -q gateway-city)"
ask() { GAMEWARDEN_ADMIN_SECRET=demo-admin-key-city gwctl "$NET" agent-players --gateway-url http://127.0.0.1:8080 --from 2026-12-01 --to 2026-12-28 --out agents.json; }
for try in $(seq 30); do
  ask && break
  [ "$try" != 30 ] || fail "the gateway did not answer"
  sleep 1 # it is still starting
done
expect "$(cat "$WORK/agents.json")" 'player-045'
MODE=$(ls -l "$WORK/agents.json"); expect "$MODE" '-rw-------'
if ask; then fail "a file that exists must not be written over"; fi

step "3. Export your own numbers"
cp examples/tutorials/compare/players.csv "$WORK/"

step "4. Compare"
OUT=$(gwctl none compare --players players.csv --agents agents.json); echo "$OUT"
expect "$OUT" ' 45  '
expect "$OUT" ' 73'
expect "$OUT" 'used an agent before: 2'
expect "$OUT" '95 percent range'
expect "$OUT" 'not a proof'
expect "$OUT" 'oldest event is of 2026-11-20 12:00 UTC'
refuse "$OUT" 'player-0'
JSON=$(gwctl none compare --players players.csv --agents agents.json --json)
expect "$JSON" '{'
refuse "$JSON" 'player-0'

printf '\nPASSED: 21-compare-players-with-and-without-an-agent\n'
