#!/usr/bin/env bash
# Records the portal's screenshots and videos for the docs into docs/images/portal, with a browser in a
# container and the demo stack. Run it by hand when the pages change, look at the result, and commit it:
#   examples/portal/media.sh
# Needs Docker with Compose v2. It starts its own stack and removes it on exit.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

dc() { docker compose --progress quiet -p gamewarden-media -f examples/portal/compose.yml --profile demo --profile local --profile check "$@"; }
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true' EXIT

dc down -v --remove-orphans >/dev/null 2>&1 || true
mkdir -p docs/images/portal
dc up -d --build portal portal-local gateway-city player
for _ in $(seq 90); do
  case "$(dc logs player 2>&1)" in *played*) break ;; esac
  sleep 1
done
dc run --rm media
ls -l docs/images/portal
