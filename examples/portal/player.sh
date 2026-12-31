#!/usr/bin/env bash
# Plays two players of the city game, so the portal has something to show: alice and bob link an
# agent, the agents call tools, and alice's game client stays connected through the relay. Runs in
# the demo's player container (compose.yml).
set -euo pipefail
GW=http://gateway-city:8080
export CGO_ENABLED=0
go build -o /tmp/bin/ ./examples/studiocall ./examples/oauthclient ./examples/relayclient
value() { sed "s/.*\"$1\":\"\([^\"]*\)\".*/\1/"; }
studio() { /tmp/bin/studiocall --url "$GW" --player "$1" --expect 201 POST "$2" 2>/dev/null; }
agent() { bash examples/portal/agent.sh "$@"; }

for _ in $(seq 60); do curl -s -o /dev/null "$GW/.well-known/oauth-protected-resource/mcp" && break; sleep 1; done
SCOPE=coach agent bob get_city_state
agent alice get_city_state
agent alice get_city_state
agent alice sell_resource '{"resource":"food","quantity":10}'
agent alice sell_resource '{"resource":"food","quantity":5000}' # over the limit, so it is refused
echo "played"
exec /tmp/bin/relayclient --url ws://gateway-city:8080/v1/relay/connect --ticket "$(studio alice /v1/studio/relay/tickets | value ticket)"
