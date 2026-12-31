#!/usr/bin/env bash
# Load test for the studio portal, about two minutes: 50 people read the pages at 100 requests a
# second, then again while 20 clients flood the password sign-in. It starts its own stack and removes
# it on exit. Arguments go to test/portalload, for example: scripts/portal-load.sh --rate 300
set -euo pipefail
cd "$(dirname "$0")/.."
export PORTAL_LOCAL_PORT=18191
dc() { docker compose --progress quiet -p gamewarden-portal-load -f examples/portal/compose.yml "$@"; }
trap 'dc --profile demo --profile local --profile check down -v --remove-orphans >/dev/null 2>&1' EXIT
dc --profile demo --profile local up -d --build portal-local gateway-city player
for _ in $(seq 60); do curl -sf "http://127.0.0.1:$PORTAL_LOCAL_PORT/readyz" >/dev/null && break; sleep 1; done
curl -sf "http://127.0.0.1:$PORTAL_LOCAL_PORT/readyz" >/dev/null
dc build load
(sleep 40 && docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' | grep portal-load) &
dc run --rm load "$@"
docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' | grep 'load-portal-local'
