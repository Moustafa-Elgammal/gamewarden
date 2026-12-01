#!/usr/bin/env bash
# Checks the gateway's OIDC sign-in and back-channel logout against Keycloak (a second provider
# after Dex in tutorial 8).
# Run from the repository root: bash scripts/oidc-keycloak-check.sh
# Needs Docker (Compose v2), curl and openssl. It starts its own stack and removes it on exit.
# KC_PROJECT, KC_PORT, KC_GW_PORT and KC_OPS_PORT choose the compose project and the ports, so two
# runs can share a machine.
set -euo pipefail

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: ${1:0:400}" ;; esac; }
header() { tr -d '\r' | awk -F': ' -v n="$1" 'tolower($1)==tolower(n){sub(/^[^:]*: /,""); print; exit}'; }
json() { sed -n 's/.*"'"$1"'":"\([^"]*\)".*/\1/p'; }

export KC_PORT=${KC_PORT:-15557} KC_GW_PORT=${KC_GW_PORT:-18109} KC_OPS_PORT=${KC_OPS_PORT:-19109}
PROJECT=${KC_PROJECT:-gamewarden-kc}
if [ -n "${PUBLIC_CLIENT:-}" ]; then
  export KC_CLIENT_ID=gamewarden-public KC_PUBLIC=true KC_SECRET=   # no client secret at all
  MODE="public client"
else
  MODE="confidential client"
fi
GW=http://127.0.0.1:$KC_GW_PORT
KCBASE=http://127.0.0.1:$KC_PORT
KC=$KCBASE/realms/gamewarden
dc() { docker compose --progress quiet -p "$PROJECT" -f docker-compose.yml -f examples/oidc-keycloak/compose.yml "$@"; }
JAR=$(mktemp)
# The realm's redirect URIs name the gateway's port.
REALM_DIR=$(mktemp -d)
sed "s#127.0.0.1:18109/#127.0.0.1:$KC_GW_PORT/#g" examples/oidc-keycloak/realm.json >"$REALM_DIR/realm.json"
chmod 644 "$REALM_DIR/realm.json"
export KC_REALM=$REALM_DIR/realm.json
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$JAR" "$REALM_DIR"' EXIT

step "1. Start Keycloak (imports the realm) and the gateway"
dc down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build keycloak gateway
for _ in $(seq 1 180); do curl -sf http://127.0.0.1:$KC_OPS_PORT/readyz >/dev/null && break; sleep 2; done
curl -s http://127.0.0.1:$KC_OPS_PORT/readyz | grep -q ready || { dc logs --tail 40 gateway keycloak; fail "gateway is not ready"; }
LOG=$(dc logs gateway 2>&1 | grep 'oidc sign-in enabled' | tail -n 1)
expect "$LOG" "\"issuer\":\"$KC\""
if [ -n "${PUBLIC_CLIENT:-}" ]; then expect "$LOG" '"public_client":true'; fi
LOG=$(dc logs gateway 2>&1 | grep 'oidc back-channel logout enabled' | tail -n 1)
expect "$LOG" "\"uri\":\"$GW/authorize/oidc/backchannel-logout\""
expect "$LOG" '"replay_cache":"shared"'

step "2. An agent registers and starts an authorization request (PKCE)"
RESOURCE=$(curl -s $GW/.well-known/oauth-protected-resource/mcp | json resource)
CLIENT_ID=$(curl -s -X POST $GW/register -H 'Content-Type: application/json' \
  -d '{"client_name":"keycloak check","redirect_uris":["http://127.0.0.1/callback"]}' | json client_id)
[ -n "$CLIENT_ID" ] || fail "no client id"
VERIFIER=$(openssl rand -base64 48 | tr '+/' '-_' | tr -d '=\n' | cut -c1-64)
CHALLENGE=$(printf %s "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
RES_ENC=$(printf %s "$RESOURCE" | sed 's#:#%3A#g; s#/#%2F#g')
QS="client_id=$CLIENT_ID&redirect_uri=http%3A%2F%2F127.0.0.1%2Fcallback&response_type=code&code_challenge=$CHALLENGE&code_challenge_method=S256&state=kc&resource=$RES_ENC"

step "3. The gateway sends the player to Keycloak"
START=$(curl -s -i -c "$JAR" -b "$JAR" -X POST $GW/authorize/oidc -d "$QS&scope_choice=coach")
LOC=$(echo "$START" | header location)
expect "$LOC" "$KC/protocol/openid-connect/auth?"
expect "$LOC" 'code_challenge_method=S256'

step "4. Keycloak shows its login form"
R=$(curl -s -i -c "$JAR" -b "$JAR" "$LOC")
expect "$R" 'name="username"'
FORM=$(echo "$R" | tr -d '\r' | grep -o 'action="[^"]*"' | head -n 1 | sed 's/action="//; s/"$//; s/&amp;/\&/g')
[ -n "$FORM" ] || fail "no login form action"

step "5. A wrong password is refused"
BAD=$(curl -s -i -c "$JAR" -b "$JAR" -X POST "$FORM" -d 'username=player&password=wrong')
echo "$BAD" | head -n 1
[ -z "$(echo "$BAD" | header location)" ] || fail "a wrong password must not redirect"
# The failed attempt returns a fresh form with a new action URL.
FORM=$(echo "$BAD" | tr -d '\r' | grep -o 'action="[^"]*"' | head -n 1 | sed 's/action="//; s/"$//; s/&amp;/\&/g')

step "6. The right password sends the browser back to the gateway with a code"
GOOD=$(curl -s -i -c "$JAR" -b "$JAR" -X POST "$FORM" -d 'username=player&password=password')
CALLBACK=$(echo "$GOOD" | header location)
expect "$CALLBACK" "$GW/authorize/oidc/callback?"

step "7. The gateway checks the ID token and sends the agent back with its own code"
DONE=$(curl -s -i -c "$JAR" -b "$JAR" "$CALLBACK")
BACK=$(echo "$DONE" | header location)
expect "$BACK" "http://127.0.0.1/callback?"
expect "$BACK" 'state=kc'
CODE=$(echo "$BACK" | sed 's/.*[?&]code=\([^&]*\).*/\1/')

step "8. The agent trades its code for a token, and the grant belongs to the Keycloak user"
TOKENS=$(curl -s -X POST $GW/token -d "grant_type=authorization_code&code=$CODE&client_id=$CLIENT_ID&redirect_uri=http%3A%2F%2F127.0.0.1%2Fcallback&code_verifier=$VERIFIER&resource=$RES_ENC")
expect "$TOKENS" '"scope":"coach"'
ACCESS=$(echo "$TOKENS" | json access_token)
dc build --quiet dev
dc run --rm -T dev go build -o bin/ ./examples/studiocall ./examples/oauthclient
GRANTS=$(dc run --rm -T dev bin/studiocall --url http://keycloak:8080 --player player --expect 200 GET /v1/studio/grants)
expect "$GRANTS" '"client_name":"keycloak check"'

# MCP initialize with a bearer token; prints the HTTP status.
mcp_status() {
  curl -s -o /dev/null -w '%{http_code}' -X POST "$GW/mcp" -H "Authorization: Bearer $1" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"kc-check","version":"1"}}}'
}

step "9. The same player also links a second agent with a link code (no OIDC)"
TICKET=$(dc run --rm -T dev bin/studiocall --url http://keycloak:8080 --player player --expect 201 POST /v1/studio/link-tickets 2>/dev/null | json ticket)
[ -n "$TICKET" ] || fail "no link ticket"
LINKED=$(dc run --rm -T dev bin/oauthclient --url http://keycloak:8080 --ticket "$TICKET" --scope coach)
LINK_ACCESS=$(echo "$LINKED" | json access_token)
[ -n "$LINK_ACCESS" ] || fail "no access token for the link code agent: $LINKED"
S1=$(mcp_status "$ACCESS"); S2=$(mcp_status "$LINK_ACCESS")
echo "MCP with the OIDC agent's token: $S1; with the link code agent's token: $S2"
[ "$S1" = 200 ] && [ "$S2" = 200 ] || fail "both tokens must work before the logout"

step "10. Keycloak's client has the gateway's back-channel logout URL"
ADMIN=$(curl -s -X POST $KCBASE/realms/master/protocol/openid-connect/token \
  -d grant_type=password -d client_id=admin-cli -d username=admin -d password=admin | json access_token)
[ -n "$ADMIN" ] || fail "no Keycloak admin token"
CLIENT=$(curl -s -H "Authorization: Bearer $ADMIN" "$KCBASE/admin/realms/gamewarden/clients?clientId=${KC_CLIENT_ID:-gamewarden}")
expect "$CLIENT" '"backchannel.logout.url":"http://127.0.0.1:8080/authorize/oidc/backchannel-logout"'
USER_ID=$(curl -s -H "Authorization: Bearer $ADMIN" "$KCBASE/admin/realms/gamewarden/users?username=player&exact=true" | json id)
SESSIONS=$(curl -s -H "Authorization: Bearer $ADMIN" "$KCBASE/admin/realms/gamewarden/users/$USER_ID/sessions")
expect "$SESSIONS" "\"${KC_CLIENT_ID:-gamewarden}\""
echo "Keycloak user $USER_ID has a session with the gateway's client"

step "11. An admin ends the player's sessions in Keycloak"
OUT=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $ADMIN" "$KCBASE/admin/realms/gamewarden/users/$USER_ID/logout")
echo "POST /admin/realms/gamewarden/users/$USER_ID/logout: $OUT"
[ "$OUT" = 204 ] || fail "Keycloak did not log the user out"

step "12. Keycloak posted a logout token and the gateway revoked the OIDC grant"
LOGOUT=""
for _ in $(seq 1 20); do
  LOGOUT=$(dc logs gateway 2>&1 | grep '"msg":"oidc back-channel logout"' | tail -n 1 || true)
  [ -n "$LOGOUT" ] && break
  sleep 1
done
echo "$LOGOUT"
expect "$LOGOUT" "\"sub\":\"$USER_ID\""
expect "$LOGOUT" '"grants_revoked":1'
S1=$(mcp_status "$ACCESS"); S2=$(mcp_status "$LINK_ACCESS")
echo "MCP with the OIDC agent's token: $S1; with the link code agent's token: $S2"
[ "$S1" = 401 ] || fail "the OIDC agent's token must get 401 after the logout"
[ "$S2" = 200 ] || fail "the link code agent's token must still work"
GRANTS=$(dc run --rm -T dev bin/studiocall --url http://keycloak:8080 --player player --expect 200 GET /v1/studio/grants)
echo "$GRANTS"
case "$GRANTS" in *'"client_name":"keycloak check"'*) fail "the OIDC grant is still listed" ;; esac

step "13. A forged logout token is refused"
FORGED=$(curl -s -i -X POST $GW/authorize/oidc/backchannel-logout \
  --data-urlencode "logout_token=eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4In0.")
echo "$FORGED" | head -n 1
expect "$FORGED" '"error":"invalid_request"'
expect "$(echo "$FORGED" | header cache-control)" 'no-store'

printf '\nPASS: keycloak (%s)\n' "$MODE"
