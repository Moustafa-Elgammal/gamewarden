#!/usr/bin/env bash
# One tool call by a player's agent, in the demo's player container:
#   docker compose -f examples/portal/compose.yml exec player bash examples/portal/agent.sh PLAYER TOOL ['{"json":"arguments"}']
# The first call links an agent called "Helper of PLAYER". Later calls use the same one. SCOPE=coach links
# an agent that may only look.
set -euo pipefail
GW=http://gateway-city:8080
TOKEN=/tmp/agent-$1
value() { sed "s/.*\"$1\":\"\([^\"]*\)\".*/\1/"; }
if [ ! -s "$TOKEN" ]; then
  ticket=$(/tmp/bin/studiocall --url "$GW" --player "$1" --expect 201 POST /v1/studio/link-tickets 2>/dev/null | value ticket)
  /tmp/bin/oauthclient --url "$GW" --ticket "$ticket" --scope "${SCOPE:-operator}" --name "Helper of $1" | value access_token >"$TOKEN"
fi
arguments=${3:-}
curl -sS -w '\nHTTP %{http_code}\n' "$GW/mcp" -H "Authorization: Bearer $(cat "$TOKEN")" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$2\",\"arguments\":${arguments:-"{}"}}}"
