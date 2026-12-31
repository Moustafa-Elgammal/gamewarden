#!/usr/bin/env bash
# Verifies tutorial 14 (docs/tutorials/14-handle-an-incident-in-the-portal.md). Run from the repository root:
#   bash docs/tutorials/14-handle-an-incident-in-the-portal.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
set -euo pipefail

export PORTAL_LOCAL_PORT=18114
DOC=docs/tutorials/14-handle-an-incident-in-the-portal.md
. docs/tutorials/portal-lib.sh

step "The tutorial names the buttons as the pages do"
labels "$DOC" 'Stop' 'Stop now' 'Reason' 'Only for one player' 'Start again' 'Stop every tool' 'Cut off' 'Export CSV' 'Show' 'Log'

step "The studio of tutorial 13"
start_studio
G=/api/games/city
SELL='{"resource":"food","quantity":10}'

step "1. Find out what happens"
expect "$(api lee GET "$G/read/activity?tool=sell_resource")" '"player":"alice"'

step "2. Stop the tool"
expect "$(as_agent alice sell_resource "$SELL")" '\"ok\":true'
expect "$(api lee PUT $G/switches '{"tool":"sell_resource","reason":"Wrong price since 14:00","stop":true}')" '204 '
expect "$(as_agent alice sell_resource "$SELL")" switched_off
expect "$(as_agent alice get_city_state)" '\"ok\":true'
expect "$(api lee GET "$G/read/activity?tool=sell_resource")" '"code":"switched_off"'

step "3. Stop one player"
expect "$(api lee PUT $G/switches '{"player":"bob","reason":"Reported","stop":true}')" '204 '
expect "$(as_agent bob get_city_state)" switched_off
expect "$(as_agent alice get_city_state)" '\"ok\":true'

step "4. Cut off an agent"
AGENT=$(field "$(api you GET "$G/read/agents?player=bob" | sed 's/,"client_name.*//')" id)
expect "$(api lee DELETE "$G/agents/$AGENT?player=bob")" '403 '
expect "$(api you DELETE "$G/agents/$AGENT?player=bob")" '204 '
expect "$(as_agent bob get_city_state)" 'HTTP 401'

step "5. Stop everything"
expect "$(api lee PUT $G/switches '{"stop":true}')" '204 '
expect "$(as_agent alice get_city_state)" switched_off

step "6. Start again"
expect "$(api lee PUT $G/switches '{"stop":false}')" '204 '
expect "$(as_agent alice sell_resource "$SELL")" switched_off
expect "$(api lee PUT $G/switches '{"tool":"sell_resource","stop":false}')" '204 '
expect "$(api lee PUT $G/switches '{"player":"bob","stop":false}')" '204 '
expect "$(as_agent alice sell_resource "$SELL")" '\"ok\":true'

step "7. Write it down"
expect "$(api lee GET "$G/activity.csv?tool=sell_resource")" ',alice,sell_resource,'
LOG=$(api you GET /api/log)
expect "$LOG" 'tool sell_resource: Wrong price since 14:00'
expect "$LOG" '"action":"agent.revoke"'

printf '\nPASSED: 14-handle-an-incident-in-the-portal\n'
