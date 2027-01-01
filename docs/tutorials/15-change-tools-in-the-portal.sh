#!/usr/bin/env bash
# Verifies tutorial 15 (docs/tutorials/15-change-tools-in-the-portal.md). Run from the repository root:
#   bash docs/tutorials/15-change-tools-in-the-portal.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18115
DOC=docs/tutorials/15-change-tools-in-the-portal.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'New draft' 'What changes?' 'Make draft' 'Amount a day' 'Save to draft' 'Seconds between calls' \
  'What these limits would have refused' 'Last 7 days' 'Check past calls' 'Publish' 'Roll back' \
  'Roll back to this version' 'Download' 'Edit as text' 'Format' 'Upload a file' 'A second person must publish changes' 'Discard'

step "The studio of tutorial 13"
start_studio
G=/api/games/city

step "1. Make a draft"
expect "$(api lee POST $G/changes "{\"title\":\"Broken\",\"base\":1,\"document\":\"$(tools 1 's/"amount_param": "quantity"/"amount_param": "nothing"/')\"}")" 'amount_param'
DRAFT=$(draft lee 'Lower the daily sell limit' 1 "$(tools 1 's/"per_day_amount": 300/"per_day_amount": 200/')")
expect "$DRAFT" '"state":"draft"'
expect "$(api lee GET $G/read/tools)" '"per_day_amount":300'

step "2. See what a limit would have refused"
LOOK=$(draft lee 'Look less often' 1 "$(tools 1 's/"name": "get_city_state",/&"caps": {"cooldown_seconds": 3600},/')")
expect "$LOOK" '"state":"draft"'
LOOK=$(draft_id "$LOOK")
PAST=$(api lee GET "$G/changes/$LOOK/preview?days=7")
expect "$PAST" '"complete":true'
expect "$PAST" '{"name":"get_city_state","calls":3,"players":2,"refused_cooldown":1,"refused_day":0,"players_refused":1,"refused_before":0}'
# The amount a day is not covered, and the portal says so.
expect "$(api lee GET "$G/changes/$(draft_id "$DRAFT")/preview?days=7")" '"tools":[],"not_covered":[{"tool":"sell_resource","why":"amount"}]'
expect "$(api lee DELETE "$G/changes/$LOOK")" '204 '

step "3. Publish it"
ID=$(draft_id "$DRAFT")
expect "$(api lee POST "$G/changes/$ID/publish" '{"rev":1}')" '403 '
expect "$(api you POST "$G/changes/$ID/publish" '{"rev":1}')" '"version":2'
expect "$(api lee GET $G/read/tools)" '"per_day_amount":200'

step "4. Roll back"
expect "$(api you POST $G/versions/1/activate)" '204 '
expect "$(api lee GET $G/read/tools)" '"per_day_amount":300'

step "5. Two drafts at the same time"
A=$(draft_id "$(draft lee 'First' 1 "$(tools 1 's/"per_day_amount": 300/"per_day_amount": 250/')")")
B=$(draft_id "$(draft lee 'Second' 1 "$(tools 1 's/"per_day_amount": 300/"per_day_amount": 260/')")")
expect "$(api you POST "$G/changes/$A/publish" '{"rev":1}')" '"version":3'
expect "$(api you POST "$G/changes/$B/publish" '{"rev":1}')" '409 '

step "6. Edit as text, or upload a file"
TEXT=$(draft lee 'As text' 3 "$(tools 1)")
AT=$G/changes/$(draft_id "$TEXT")
expect "$(api lee PUT "$AT" "{\"title\":\"As text\",\"base\":3,\"rev\":1,\"format\":\"yaml\",\"document\":\"version: 1\\ntools: [\"}")" '422 '
expect "$(api lee PUT "$AT" "{\"title\":\"As text\",\"base\":3,\"rev\":1,\"document\":\"$(tools 1 's/"per_day_amount": 300/"per_day_amount": 260/')\"}")" '"rev":2'
cp examples/city/manifest.yaml "$TMP/tools.yaml"
YAML=$(awk '{gsub(/\\/,"\\\\"); gsub(/"/,"\\\""); gsub(/\t/,"\\t"); printf "%s\\n", $0}' "$TMP/tools.yaml")
expect "$(api lee POST $G/changes "{\"title\":\"From a file\",\"base\":3,\"format\":\"yaml\",\"document\":\"$YAML\"}")" '"state":"draft"'

step "7. Ask for a second person"
expect "$(api you PUT /api/games/city '{"name":"Tiny City","url":"http://gateway-city:8080","key_id":"admin-1","approval":true}')" '20'
MINE=$(draft you 'Allow bigger sales' 3 "$(tools 1 's/"per_day_amount": 300/"per_day_amount": 500/')")
expect "$MINE" '"publish":"second_person"'
expect "$(api you POST "$G/changes/$(draft_id "$MINE")/publish" '{"rev":1}')" '403 '
expect "$(api you POST $G/versions/1/activate)" '204 '

printf '\nPASSED: 15-change-tools-in-the-portal\n'
