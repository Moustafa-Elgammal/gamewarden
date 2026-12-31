#!/usr/bin/env bash
# Verifies tutorial 16 (docs/tutorials/16-give-staff-the-right-access.md). Run from the repository root:
#   bash docs/tutorials/16-give-staff-the-right-access.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18116
DOC=docs/tutorials/16-give-staff-the-right-access.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'New role' 'Stop and start tools' 'Create role' 'Invite' 'Create link' 'Edit' 'Save' 'Block this person' \
  'Reset password and app' 'Open links' 'Remove' 'Does not work' 'Log'

step "The studio of tutorial 13"
start_studio
G=/api/games/city

step "2. Make a role of your own"
ROLE=$(api you POST /api/roles '{"name":"Night shift","permissions":["tool.stop"]}')
expect "$ROLE" '201 '
ROLE=$(field "$(api you GET /api/roles | sed 's/.*\(custom-[^"]*\)".*/{"id":"\1"}/')" id)
case $ROLE in custom-*) ;; *) fail "no role id: $ROLE" ;; esac

step "3. Invite somebody"
CODE=$(invite "{\"city\":\"$ROLE\"}")
enroll sam join "$CODE" 'a quiet blue lamp'
expect "$(api eve POST /api/local/setup "{\"code\":\"$CODE\"}")" 'link_invalid'
expect "$(api sam PUT $G/switches '{"tool":"sell_resource","reason":"test","stop":true}')" '204 '
expect "$(api sam PUT $G/switches '{"tool":"sell_resource","stop":false}')" '204 '
expect "$(api sam POST $G/changes '{"title":"No","base":1,"document":"{}"}')" '403 '
expect "$(api sam GET /api/staff)" '403 '

UNUSED=$(invite '{"city":"viewer"}')
OPEN=$(api you GET /api/invites)
expect "$OPEN" '"by":"you@example.com"'
case $OPEN in *"$UNUSED"*) fail "the list shows the link again" ;; esac
expect "$(api you DELETE "/api/invites/$(printf '%s' "$OPEN" | sed 's/.*"invites":\[{"id":"\([^"]*\)".*/\1/')")" '204 '
expect "$(api eve POST /api/local/setup "{\"code\":\"$UNUSED\"}")" 'link_invalid'

step "4. Change what somebody may do"
SAM=$(field "$(api sam GET /api/session)" id)
expect "$(api you PUT "/api/staff/$SAM" '{"access":{"city":"viewer"},"disabled":false}')" '204 '
expect "$(api sam PUT $G/switches '{"tool":"sell_resource","stop":true}')" '403 '

step "5. Somebody lost their phone"
LINK=$(field "$(api you POST "/api/staff/$SAM/reset")" link)
expect "$LINK" "$P/#/reset/"

expect "$(api you GET /api/invites)" '"login":"sam@example.com"'
expect "$(api you DELETE "/api/staff/$SAM/reset")" '204 '
expect "$(api eve POST /api/local/setup "{\"code\":\"${LINK##*/}\"}")" 'link_invalid'
LINK=$(field "$(api you POST "/api/staff/$SAM/reset")" link)

step "6. Somebody leaves"
expect "$(api you PUT "/api/staff/$SAM" '{"access":{"city":"viewer"},"disabled":true}')" '204 '
expect "$(api sam GET /api/session)" '401 '
expect "$(api eve POST /api/local/setup "{\"code\":\"${LINK##*/}\"}")" 'link_invalid'

step "7. See who did what"
LOG=$(api you GET /api/log)
expect "$LOG" '"action":"role.create"'
expect "$LOG" '"action":"staff.update"'
expect "$LOG" '"action":"staff.invite_cancel"'
expect "$(api lee GET /api/log)" '403 '

printf '\nPASSED: 16-give-staff-the-right-access\n'
