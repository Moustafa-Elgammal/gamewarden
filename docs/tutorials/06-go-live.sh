#!/usr/bin/env bash
# Verifies tutorial 06 (docs/tutorials/06-go-live.md). Run from the repository root:
#   bash docs/tutorials/06-go-live.sh
# Needs only Docker (Compose v2) and curl. It starts its own stack and removes it on exit.
set -euo pipefail

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { # expect "text" "needle" : the text must contain the needle
  case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac
}
refuse() { # refuse "text" "needle" : the text must NOT contain the needle
  case "$1" in *"$2"*) fail "did not expect to find: $2"$'\n'"got: $1" ;; *) printf 'ok: no %s\n' "$2" ;; esac
}

# --- the commands below are the ones the tutorial shows ---------------------------------

export TUTORIAL_KEYS_DIR="$PWD/.tutorial-keys"
export TUTORIAL_PORT=18106 TUTORIAL_OPS_PORT=19106  # keeps the script off the ports of a demo you already run
PORT=$TUTORIAL_PORT OPS=$TUTORIAL_OPS_PORT
dc() {
  docker compose --progress quiet -p gamewarden-t06 -f docker-compose.yml -f examples/tutorials/compose.ports.yml \
    -f examples/tutorials/compose.oauth.yml -f examples/tutorials/compose.golive.yml "$@"
}
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$TUTORIAL_KEYS_DIR"' EXIT

step "1. A key file for the studio key, then start the gateway with Postgres, Redis and the admin key"
dc down -v --remove-orphans >/dev/null 2>&1 || true
mkdir -p "$TUTORIAL_KEYS_DIR"
printf '{"studio-a":"golive-demo-studio-a-secret-0001"}\n' > "$TUTORIAL_KEYS_DIR/studio-keys.json"
chmod 600 "$TUTORIAL_KEYS_DIR/studio-keys.json"
printf '{"id":"backend-a","secret":"golive-demo-backend-a-secret-0001"}\n' > "$TUTORIAL_KEYS_DIR/backend-key.json"
printf '{"backend-a":"golive-demo-backend-a-secret-0001"}\n' > "$TUTORIAL_KEYS_DIR/backend-keys.json"
chmod 600 "$TUTORIAL_KEYS_DIR"/*.json
export KEYS_UID=$(id -u) KEYS_GID=$(id -g)   # the gateway runs as you, so it can read them
dc up -d --build gateway
for _ in $(seq 1 60); do curl -sf http://127.0.0.1:$OPS/readyz >/dev/null && break; sleep 1; done
curl -sf http://127.0.0.1:$OPS/readyz >/dev/null || { dc logs --tail 20 gateway; fail "the gateway did not become ready"; }
dc build --quiet dev
dc run --rm -T dev go build -o bin/ ./examples/studiocall ./examples/oauthclient
studio_a() { dc run --rm -T dev bin/studiocall --key-id studio-a --secret-env STUDIO_A_SECRET "$@"; }
studio_b() { dc run --rm -T dev bin/studiocall --key-id studio-b --secret-env STUDIO_B_SECRET "$@"; }
admin() { dc run --rm -T dev bin/studiocall --key-id admin-1 --secret-env GAMEWARDEN_ADMIN_SECRET "$@"; }
oauth() { dc run --rm -T dev bin/oauthclient "$@"; }
mcp() {
  curl -s -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' \
    -d "$1" http://127.0.0.1:$PORT/mcp
  echo
}
tool_names() { grep -o '"name":"[a-z_]*"' | tr '\n' ' '; echo; }
LIST='{"jsonrpc":"2.0","id":1,"method":"tools/list"}'

step "2. Health, readiness and metrics on the ops port"
curl -s http://127.0.0.1:$OPS/healthz; echo
curl -s http://127.0.0.1:$OPS/readyz; echo
curl -s http://127.0.0.1:$OPS/metrics | grep -E '^gamewarden_build_info' | head -n 1

step "3. The studio signs with studio-a, the key from the file"
OUT=$(studio_a --player alice --expect 201 POST /v1/studio/link-tickets); echo "$OUT"
TICKET=$(echo "$OUT" | sed 's/.*"ticket":"\([^"]*\)".*/\1/')
ACCESS=$(oauth --ticket "$TICKET" --scope operator | sed 's/.*"access_token":"\([^"]*\)".*/\1/')
[ -n "$ACCESS" ] || fail "no access token"
TOOLS=$(mcp "$LIST" | tool_names); echo "$TOOLS"
expect "$TOOLS" sell_resource

step "4. Upload a smaller manifest as YAML with the admin key. It is live at once"
admin --player ci --expect 201 --content-type application/yaml --body-file examples/tutorials/city-lite.yaml PUT /v1/studio/manifest
TOOLS=$(mcp "$LIST" | tool_names); echo "$TOOLS"
refuse "$TOOLS" sell_resource
expect "$TOOLS" get_city_state
expect "$TOOLS" collect_taxes

step "4b. JSON uploads work too"
printf '{"version":1,"tools":[{"name":"get_city_state","description":"Overview of the city.","tier":"read","http":{"method":"GET","url":"/api/v1/city"}}]}' > "$TUTORIAL_KEYS_DIR/one.json"
admin --player ci --expect 201 --body-file .tutorial-keys/one.json PUT /v1/studio/manifest
TOOLS=$(mcp "$LIST" | tool_names); echo "$TOOLS"
refuse "$TOOLS" collect_taxes
expect "$TOOLS" get_city_state

step "4c. A YAML upload with a typo is refused with the line"
printf 'version: 1\ntools:\n  - name: get_city_state\n    description: x\n    tir: read\n' > "$TUTORIAL_KEYS_DIR/typo.yaml"
OUT=$(admin --player ci --expect 422 --content-type application/yaml --body-file .tutorial-keys/typo.yaml PUT /v1/studio/manifest); echo "$OUT"
expect "$OUT" 'unknown field'

step "5. List the versions and roll back to the first one"
VERSIONS=$(admin --player ci --expect 200 GET /v1/studio/manifest/versions); echo "$VERSIONS"
expect "$VERSIONS" '"actor":"bootstrap"'
expect "$VERSIONS" '"actor":"ci"'
FIRST=$(echo "$VERSIONS" | grep -o '"id":[0-9]*,"sha256":"[0-9a-f]*","actor":"bootstrap"' | sed 's/"id":\([0-9]*\),.*/\1/')
[ -n "$FIRST" ] || fail "no bootstrap version"
admin --player ci --expect 200 POST "/v1/studio/manifest/versions/$FIRST/activate"
TOOLS=$(mcp "$LIST" | tool_names); echo "$TOOLS"
expect "$TOOLS" sell_resource

step "6. A bad manifest is refused and changes nothing"
printf '{"version":1,"tools":[]}' > "$TUTORIAL_KEYS_DIR/bad.json"
admin --player ci --expect 422 --body-file .tutorial-keys/bad.json PUT /v1/studio/manifest
expect "$(mcp "$LIST" | tool_names)" sell_resource

step "7. Rotate the studio key without a restart"
printf '{"studio-a":"golive-demo-studio-a-secret-0001","studio-b":"golive-demo-studio-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/studio-keys.json"
dc kill -s HUP gateway
sleep 1
dc logs gateway 2>&1 | grep 'studio keys loaded' | grep studio-keys.json | tail -n 1
studio_b --player alice --expect 200 GET /v1/studio/grants >/dev/null
echo "studio-b is accepted, and studio-a still is during the overlap"
studio_a --player alice --expect 200 GET /v1/studio/grants >/dev/null
printf '{"studio-b":"golive-demo-studio-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/studio-keys.json"
dc kill -s HUP gateway
sleep 1
echo "studio-a is retired:"
studio_a --player alice --expect 401 GET /v1/studio/grants
studio_b --player alice --expect 200 GET /v1/studio/grants >/dev/null
echo "a file that fails to parse is ignored and the current keys stay:"
printf 'not json' > "$TUTORIAL_KEYS_DIR/studio-keys.json"
dc kill -s HUP gateway
sleep 1
dc logs gateway 2>&1 | grep 'key reload failed' | tail -n 1 | cut -c1-200
studio_b --player alice --expect 200 GET /v1/studio/grants >/dev/null
echo "put the file back:"
printf '{"studio-b":"golive-demo-studio-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/studio-keys.json"
dc kill -s HUP gateway
sleep 1

step "7b. The key from the environment is retired too (--studio-keys-only)"
dc run --rm -T dev bin/studiocall --key-id dev-1 --secret-env GAMEWARDEN_SIGNING_SECRET --player alice --expect 401 GET /v1/studio/grants
dc logs gateway 2>&1 | grep 'studio keys loaded' | tail -n 1 | cut -c1-260
expect "$(dc logs gateway 2>&1)" '"removed":["studio-a"]'
expect "$(curl -s http://127.0.0.1:$OPS/metrics)" 'gamewarden_key_reloads_total{kind="studio",result="error"}'

step "7c. Rotate the key that signs calls to your backend, with no restart"
CALL='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}'
expect "$(mcp "$CALL")" '\"ok\":true'
echo "the gateway signs with backend-a now:"
dc logs gateway 2>&1 | grep 'backend signing key loaded' | tail -n 1 | cut -c1-200
echo "1. teach the backend both keys:"
printf '{"backend-a":"golive-demo-backend-a-secret-0001","backend-b":"golive-demo-backend-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/backend-keys.json"
sleep 1
echo "2. switch the gateway to backend-b:"
printf '{"id":"backend-b","secret":"golive-demo-backend-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/backend-key.json"
dc kill -s HUP gateway
sleep 1
dc logs gateway 2>&1 | grep 'backend signing key loaded' | tail -n 1 | cut -c1-200
expect "$(dc logs gateway 2>&1)" '"previous_key_id":"backend-a"'
expect "$(mcp "$CALL")" '\"ok\":true'
echo "3. drop backend-a from the backend:"
printf '{"backend-b":"golive-demo-backend-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/backend-keys.json"
sleep 1
expect "$(mcp "$CALL")" '\"ok\":true'
echo "proof the gateway really signs with backend-b: a backend that only knows backend-a refuses it"
printf '{"backend-a":"golive-demo-backend-a-secret-0001"}\n' > "$TUTORIAL_KEYS_DIR/backend-keys.json"
sleep 1
RES=$(mcp "$CALL"); echo "$RES"
refuse "$RES" '\"ok\":true'
printf '{"backend-b":"golive-demo-backend-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/backend-keys.json"
sleep 1
expect "$(mcp "$CALL")" '\"ok\":true'
echo "a bad backend key file keeps the key in use:"
printf '{"id":"","secret":"x"}\n' > "$TUTORIAL_KEYS_DIR/backend-key.json"
dc kill -s HUP gateway
sleep 1
dc logs gateway 2>&1 | grep 'backend key reload failed' | tail -n 1 | cut -c1-200
expect "$(mcp "$CALL")" '\"ok\":true'
printf '{"id":"backend-b","secret":"golive-demo-backend-b-secret-0002"}\n' > "$TUTORIAL_KEYS_DIR/backend-key.json"
dc kill -s HUP gateway
sleep 1
expect "$(curl -s http://127.0.0.1:$OPS/metrics)" 'gamewarden_key_reloads_total{kind="backend",result="ok"}'

step "8. The activity feed: what alice's agents did"
mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}' >/dev/null
mcp '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"sell_resource","arguments":{"resource":"food","quantity":5000}}}' >/dev/null
FEED=$(studio_b --player alice --expect 200 GET '/v1/studio/activity?limit=5'); echo "$FEED"
expect "$FEED" '"tool":"get_city_state"'
expect "$FEED" '"code":"invalid_arguments"'
ADMIN_FEED=$(admin --player ci --expect 200 GET '/v1/studio/admin/activity?limit=3'); echo "$ADMIN_FEED"
expect "$ADMIN_FEED" '"events"'

step "8b. Incident: switch a tool off with the admin key, then switch it back on"
admin --player ops-alice --expect 200 --body '{"tool":"get_city_state","reason":"demo: pretend this tool misbehaves"}' PUT /v1/studio/switches
admin --player ops-alice --expect 200 GET /v1/studio/switches
RES=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}'); echo "$RES"
expect "$RES" 'switched_off'
admin --player ops-alice --expect 200 --body '{"tool":"get_city_state"}' DELETE /v1/studio/switches
RES=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}'); echo "$RES"
expect "$RES" '\"ok\":true'
CHANGES=$(admin --player ci --expect 200 GET '/v1/studio/admin/activity?limit=10&tool=admin.switch.on'); echo "$CHANGES"
expect "$CHANGES" '"player":"ops-alice"'
expect "$CHANGES" '"tool":"admin.switch.on"'

step "8c. What staff can see: players, agents, usage and old versions"
PLAYERS=$(admin --player ops-alice --expect 200 GET '/v1/studio/admin/players?minutes=15'); echo "$PLAYERS"
expect "$PLAYERS" '"player":"alice"'
USAGE=$(admin --player ops-alice --expect 200 GET '/v1/studio/admin/usage?hours=1'); echo "$USAGE"
expect "$USAGE" '"tool":"get_city_state"'
AGENTS=$(admin --player ops-alice --expect 200 GET /v1/studio/admin/grants); echo "$AGENTS"
expect "$AGENTS" '"player":"alice"'
VERSION=$(admin --player ops-alice --expect 200 GET /v1/studio/manifest/versions/2); echo "$VERSION" | cut -c1-200
expect "$VERSION" '"active":false'
CHECKED=$(admin --player ops-alice --expect 200 --content-type application/yaml \
  --body-file examples/tutorials/city-lite.yaml POST /v1/studio/manifest/validate); echo "$CHECKED" | cut -c1-200
expect "$CHECKED" '"tools":2'
admin --player ops-alice --expect 404 GET /v1/studio/admin/relay/clients   # the relay is off here
studio_b --player ops-alice --expect 401 GET /v1/studio/admin/players       # the studio key is not enough

step "9. Behind a proxy the limiter must see the real client"
CODES=$(for _ in $(seq 1 10); do
  curl -s -o /dev/null -w '%{http_code} ' -H 'X-Forwarded-For: 203.0.113.7' -H 'Content-Type: application/json' \
    -d '{"client_name":"x","redirect_uris":["http://127.0.0.1/cb"]}' http://127.0.0.1:$PORT/register
done); echo "$CODES"
[ "$CODES" = "201 201 201 201 201 201 201 201 201 201 " ] || fail "ten registrations from one address must all pass"
CODE=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-For: 203.0.113.7' -H 'Content-Type: application/json' \
  -d '{"client_name":"x","redirect_uris":["http://127.0.0.1/cb"]}' http://127.0.0.1:$PORT/register)
echo "11th registration from 203.0.113.7: HTTP $CODE"
[ "$CODE" = 429 ] || fail "want 429, got $CODE"
CODE=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-For: 203.0.113.8' -H 'Content-Type: application/json' \
  -d '{"client_name":"x","redirect_uris":["http://127.0.0.1/cb"]}' http://127.0.0.1:$PORT/register)
echo "first registration from 203.0.113.8: HTTP $CODE"
[ "$CODE" = 201 ] || fail "want 201, got $CODE"

step "10. Redis goes away: the gateway fails closed and says it is not ready"
admin --player ops-alice --expect 200 --body '{"tool":"collect_taxes","reason":"demo: outlives Redis"}' PUT /v1/studio/switches
dc stop redis
RES=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}'); echo "$RES"
expect "$RES" 'policy_unavailable'
CODE=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:$OPS/readyz); echo "readyz: HTTP $CODE"
[ "$CODE" = 503 ] || fail "readyz answered $CODE, want 503"
curl -s http://127.0.0.1:$OPS/readyz; echo
dc start redis
for _ in $(seq 1 30); do curl -sf http://127.0.0.1:$OPS/readyz >/dev/null && break; sleep 1; done
RES=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_city_state","arguments":{}}}')
expect "$RES" '\"ok\":true'
RES=$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"collect_taxes","arguments":{}}}'); echo "$RES"
expect "$RES" 'switched_off'
admin --player ops-alice --expect 200 --body '{"tool":"collect_taxes"}' DELETE /v1/studio/switches

step "11. Metrics now show the calls"
METRICS=$(curl -s http://127.0.0.1:$OPS/metrics | grep -E '^gateway_calls_total' | head -n 5); echo "$METRICS"
expect "$METRICS" 'gateway_calls_total'

printf '\nPASS: tutorial 06\n'
