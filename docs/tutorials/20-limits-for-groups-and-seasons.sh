#!/usr/bin/env bash
# Verifies tutorial 20 (docs/tutorials/20-limits-for-groups-and-seasons.md). Run from the repository root:
#   bash docs/tutorials/20-limits-for-groups-and-seasons.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18120
DOC=docs/tutorials/20-limits-for-groups-and-seasons.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'Changes' 'Upload a file' 'Publish' 'Players' 'Edit as text' 'Save to draft' 'Tools'

step "The studio of tutorial 13"
start_studio
G=/api/games/city
caller() { dc exec -T "$@"; }
studio() { caller player /tmp/bin/studiocall --url http://gateway-city:8080 --player billing "$@"; }
admin() {
  caller -e GAMEWARDEN_ADMIN_SECRET=demo-admin-key-city player /tmp/bin/studiocall --url http://gateway-city:8080 \
    --key-id admin-1 --secret-env GAMEWARDEN_ADMIN_SECRET --player you "$@"
}
# publish TITLE BASE VERSION FILE: a draft from a YAML file, made live as VERSION.
publish() {
  local text made
  text=$(awk '{gsub(/\\/,"\\\\"); gsub(/"/,"\\\""); gsub(/\t/,"\\t"); printf "%s\\n", $0}' "$4")
  made=$(api you POST $G/changes "{\"title\":\"$1\",\"base\":$2,\"format\":\"yaml\",\"document\":\"$text\"}")
  expect "$made" '"state":"draft"'
  expect "$(api you POST "$G/changes/$(draft_id "$made")/publish" '{"rev":1}')" "\"version\":$3"
}
# left PLAYER N: asks for far too much, so the refusal says what is left. Groups are remembered for 15 seconds.
left() {
  local got=''
  for _ in $(seq 10); do
    got=$(as_agent "$1" sell_resource '{"resource":"food","quantity":1000}')
    case $got in *" $2 left today"*) break ;; esac
    sleep 3
  done
  expect "$got" " $2 left today"
}
# into GROUP PLAYER: what the studio's backend sends.
into() { expect "$(studio --body "{\"players\":[\"$2\"],\"group\":\"$1\"}" PUT /v1/studio/player-groups 2>&1)" 'HTTP 2'; }
# day +7 or day -7: a date that many days from now, with GNU or BSD date.
day() { date -u -d "$1 days" +%Y-%m-%d 2>/dev/null || date -u -v"$1"d +%Y-%m-%d; }

step "1. Publish limits for groups"
publish 'Groups' 1 2 examples/tutorials/city-groups.yaml

step "2. See a limit without using it"
left carol 50

step "3. Say who is in a group"
into established dave
into subscriber erin
left dave 300
left erin 600
studio --expect 422 --body '{"players":["erin"],"group":"subscribers"}' PUT /v1/studio/player-groups

step "4. Look it up"
expect "$(admin --expect 200 GET '/v1/studio/admin/player-groups?player=erin')" '"subscriber"'

step "5. Start a festival"
# season NAME LINE...: the tools with one more season, which began today and lasts a week.
season() {
  local name=$1 line
  shift
  sed '/caps: {per_day_amount: 400}/q' examples/tutorials/city-groups.yaml
  printf '      - name: %s\n        from: %sT00:00:00Z\n        to: %sT00:00:00Z\n' "$name" "$(day +0)" "$(day +7)"
  for line in "$@"; do printf '        %s\n' "$line"; done
  sed '1,/caps: {per_day_amount: 400}/d' examples/tutorials/city-groups.yaml
}
season harvest-festival 'caps: {per_day_amount: 100, game_per_day_amount: 5000000}' \
  'caps_by_group: {subscriber: {per_day_amount: 900}}' >"$TMP/festival.yaml"
publish 'Festival' 2 3 "$TMP/festival.yaml"
left carol 100
left dave 300
left erin 900

step "6. Turn it into a shortage"
season shortage 'caps: {per_day_amount: 20}' >"$TMP/shortage.yaml"
publish 'Shortage' 3 4 "$TMP/shortage.yaml"
left carol 20
left dave 20
left erin 20

step "7. End it early, and take a player out of the group"
expect "$(api you POST $G/versions/2/activate)" '204 '
left dave 300
left erin 600
into '' erin
left erin 50

printf '\nPASSED: 20-limits-for-groups-and-seasons\n'
