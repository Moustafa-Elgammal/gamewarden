#!/usr/bin/env bash
# Verifies tutorial 19 (docs/tutorials/19-see-and-limit-the-economy.md). Run from the repository root:
#   bash docs/tutorials/19-see-and-limit-the-economy.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18119
DOC=docs/tutorials/19-see-and-limit-the-economy.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'Economy' 'Activity' 'Changes' 'New draft' 'Make draft' 'Edit as text' 'Save to draft' 'Publish' 'Roll back'

step "The studio of tutorial 13"
start_studio
G=/api/games/city
sell() { as_agent "$1" sell_resource "{\"resource\":\"$2\",\"quantity\":$3}"; }
# economy TEXT: waits until the economy of the last 30 days has the text. Totals are written every few seconds.
economy() {
  local got=''
  for _ in $(seq 20); do got=$(api you GET "$G/read/economy?days=30"); case $got in *"$1"*) break ;; esac; sleep 1; done
  expect "$got" "$1"
}

step "2. Open the Economy page"
economy '"total":20'
economy '"amount":10'
economy '"amount_cap":2000000'

step "3. Set a small limit"
tiny() { tools 1 "s/\"per_day_amount\": 300/\"per_day_amount\": 2/; s/\"game_per_day_amount\": 2000000/\"game_per_day_amount\": $1/"; }
expect "$(draft you 'Too small' 1 "$(tiny 10)")" 'game_per_day_amount'
DRAFT=$(draft you 'A tiny economy' 1 "$(tiny 20)")
expect "$DRAFT" '"state":"draft"'
expect "$(api you POST "$G/changes/$(draft_id "$DRAFT")/publish" '{"rev":1}')" '"version":2'

step "4. Run into it"
# The quotes keep the player's own limit and the game's limit apart.
expect "$(sell alice water 1)" '\"daily_amount_cap\"'
for player in carol dave erin frank grace; do expect "$(sell $player water 2)" '\"ok\":true'; done
OUT=$(sell henry water 2); echo "$OUT"
expect "$OUT" '\"game_daily_amount_cap\"'

step "5. Read the day"
economy '"total":30'
economy '"calls":6'
economy '"amount":20'
economy '"amount_cap":20'

step "6. Get told before it happens"
METRIC=$(docker run --rm --network "container:$(dc ps -q gateway-city)" \
  postgres:17-alpine wget -qO- http://127.0.0.1:9090/metrics | grep '^gamewarden_game_cap_used_ratio'); echo "$METRIC"
expect "$METRIC" 'tool="sell_resource"'
expect "$METRIC" '} 1'
grep -q gamewarden_game_cap_used_ratio deploy/prometheus/alerts.yaml || fail "no alert uses the metric"

step "7. Open the market again"
expect "$(api you POST $G/versions/1/activate)" '204 '
expect "$(sell henry water 2)" '\"ok\":true'
economy '"amount":22'

printf '\nPASSED: 19-see-and-limit-the-economy\n'
