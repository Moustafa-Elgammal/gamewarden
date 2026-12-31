#!/usr/bin/env bash
# Verifies tutorial 13 (docs/tutorials/13-run-the-studio-portal.md). Run from the repository root:
#   bash docs/tutorials/13-run-the-studio-portal.sh
# Needs Docker (Compose v2), curl and openssl. It does by API what the tutorial does by clicking, and
# plays the authenticator app. examples/portal/check.sh browser does the clicking. It starts its own
# stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18113
DOC=docs/tutorials/13-run-the-studio-portal.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'Create account' 'I saved them' 'Add game' 'Invite' 'Create link' 'New role' 'Stop now' 'Start again' 'New draft' \
  'Make draft' 'Amount a day' 'Save to draft' 'Publish' 'Roll back' 'Reset password and app' 'Connected'

step "1. Start the portal and a game"
start_portal

step "2. Become the first admin"
grep -qF '/#/join/demo-setup-code-0123456789' "$DOC" || fail "the tutorial has another setup link"
enroll you join demo-setup-code-0123456789 'correct horse battery'
expect "$(api nobody POST /api/local/join '{"code":"demo-setup-code-0123456789","email":"eve@example.com","password":"correct horse battery"}')" '403 '

step "3. Add the game"
expect "$(api you POST /api/games '{"id":"city","name":"Tiny City","url":"http://gateway-city:8080","key_id":"admin-1","admin_key":"demo-admin-key-city"}')" '201 '
expect "$(api you GET /api/games/city/status)" '"state":"ok"'
expect "$(api you PUT /api/games/city '{"name":"Tiny City","url":"http://elsewhere:8080","key_id":"admin-1"}')" 'enter it again'

step "4. Invite a team lead"
LINK=$(field "$(api you POST /api/invites '{"access":{"city":"team_lead"}}')" link)
expect "$LINK" "$P/#/join/"
enroll lee join "${LINK##*/}" 'a small green lamp'
expect "$(api lee GET /api/games)" '"name":"Tiny City"'
expect "$(api lee GET /api/staff)" '403 '

step "5. See what agents did"
expect "$(api lee GET /api/games/city/read/tools)" '"name":"sell_resource"'
expect "$(api lee GET '/api/games/city/read/activity?tool=sell_resource')" '"code":"invalid_arguments"'
expect "$(api lee GET /api/games/city/read/agents)" '"client_name":"Helper of bob"'

step "6. Stop a tool"
expect "$(api lee PUT /api/games/city/switches '{"tool":"sell_resource","reason":"price bug","stop":true}')" '204 '
expect "$(api lee GET /api/games/city/read/switches)" '"tool":"sell_resource"'
expect "$(api lee PUT /api/games/city/switches '{"tool":"sell_resource","stop":false}')" '204 '

step "7. Change a limit, publish it, and roll it back"
DRAFT=$(draft lee 'Lower limit' 1 "$(tools 1 's/"per_day_amount": 300/"per_day_amount": 200/')")
expect "$DRAFT" '"publish":"forbidden"'
ID=$(draft_id "$DRAFT")
expect "$(api you POST "/api/games/city/changes/$ID/publish" '{"rev":1}')" '"version":2'
expect "$(api lee GET /api/games/city/read/tools)" '"per_day_amount":200'
expect "$(api you POST /api/games/city/versions/1/activate)" '204 '
expect "$(api lee GET /api/games/city/read/tools)" '"per_day_amount":300'

step "8. Help somebody who lost their phone"
LEE=$(field "$(api lee GET /api/session)" id)
LINK=$(field "$(api you POST "/api/staff/$LEE/reset")" link)
cp "$TMP/lee" "$TMP/lee-old"
rm "$TMP/lee"
enroll lee reset "${LINK##*/}" 'a brand new lamp'
expect "$(api lee-old GET /api/session)" '401 '
expect "$(api lee POST /api/local/login "{\"email\":\"lee@example.com\",\"password\":\"a brand new lamp\",\"totp\":\"$(totp "$(cat "$TMP/lee.key")" 1)\"}")" '204 '
expect "$(dc exec -T portal-local /portal --public-url="$P" --local-accounts --reset-link=you@example.com)" "$P/#/reset/"

printf '\nPASSED: 13-run-the-studio-portal\n'
