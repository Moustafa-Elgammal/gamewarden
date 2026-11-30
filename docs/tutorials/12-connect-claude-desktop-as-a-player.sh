#!/usr/bin/env bash
# Verifies tutorial 12 (docs/tutorials/12-connect-claude-desktop-as-a-player.md). Run from the
# repository root:
#   bash docs/tutorials/12-connect-claude-desktop-as-a-player.sh
# Claude Desktop cannot run in CI, so this script plays its part with curl, the way a remote
# connector does: discover the gateway, register with claude.ai's callback address, open the
# linking page, enter a code from the game and exchange it for a token. It checks every page
# text and message the tutorial quotes. Needs only Docker (Compose v2) and curl.
set -euo pipefail

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { # expect "text" "needle" : the text must contain the needle
  case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac
}

export TUTORIAL_PORT=18112 TUTORIAL_OPS_PORT=19112
PORT=$TUTORIAL_PORT OPS=$TUTORIAL_OPS_PORT GW=http://127.0.0.1:$TUTORIAL_PORT
DOC=docs/tutorials/12-connect-claude-desktop-as-a-player.md
dc() { docker compose --progress quiet -p gamewarden-t12 -f docker-compose.yml -f examples/tutorials/compose.ports.yml -f examples/tutorials/compose.oauth.yml "$@"; }
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true' EXIT

# The gateway's public URL in compose.oauth.yml. In the tutorial it is https://gateway.example.com.
RESOURCE=http://gateway:8080/mcp
CALLBACK=https://claude.ai/api/mcp/auth_callback
VERIFIER=tutorial12-code-verifier-0123456789abcdefghijklmnopqrstuvwxyz
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')

step "Start a gateway in OAuth mode and build the studio helper"
dc down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build gateway
for _ in $(seq 1 60); do curl -sf http://127.0.0.1:$OPS/readyz >/dev/null && break; sleep 1; done
curl -sf http://127.0.0.1:$OPS/readyz >/dev/null || fail "gateway is not ready"
dc build --quiet dev
dc run --rm -T dev go build -o bin/ ./examples/studiocall
studio() { dc run --rm -T dev bin/studiocall "$@"; }
ticket() { studio --player alice --expect 201 POST /v1/studio/link-tickets 2>/dev/null | sed 's/.*"ticket":"\([^"]*\)".*/\1/'; }

step "1. Claude finds out how to sign in"
OUT=$(curl -s -i -X POST $GW/mcp -d '{}')
expect "$OUT" "401"
expect "$OUT" "resource_metadata="
expect "$(curl -s $GW/.well-known/oauth-protected-resource/mcp)" '"scopes_supported":["coach","operator"]'

step "1. Claude registers itself (no client id or secret from the player)"
REG=$(curl -s -X POST $GW/register -H 'Content-Type: application/json' \
  -d "{\"client_name\":\"Claude\",\"redirect_uris\":[\"$CALLBACK\"]}")
CLIENT=$(echo "$REG" | sed -n 's/.*"client_id":"\([^"]*\)".*/\1/p')
[ -n "$CLIENT" ] || fail "registration with claude.ai's callback failed: $REG"
echo "ok: registered $CLIENT"

step "2. The linking page"
PAGE=$(curl -s -G "$GW/authorize" --data-urlencode "client_id=$CLIENT" --data-urlencode "redirect_uri=$CALLBACK" \
  -d response_type=code -d "code_challenge=$CHALLENGE" -d code_challenge_method=S256 -d state=s12 \
  --data-urlencode "resource=$RESOURCE")
for want in 'Link an AI agent' '<strong>Claude</strong> wants to act in the game for you' '<code>claude.ai</code>' \
            'What may it do?' "<strong>Coach</strong>: read only: look at your game and give advice" \
            "<strong>Operator</strong>: also take actions for you, within the game&#39;s limits" \
            'Link code from the game' '>Allow<' '>Deny<'; do
  expect "$PAGE" "$want"
done
for want in 'Link an AI agent' 'It will be sent back to claude.ai.' 'Coach: read only: look at your game and give advice' \
            "Operator: also take actions for you, within the game's limits" 'Link code from the game'; do
  grep -qF "$want" "$DOC" || fail "the tutorial no longer quotes: $want"
done
echo "ok: the tutorial quotes the page"

submit() { # submit <ticket> <scope>: post the linking form, print the response headers
  curl -s -D - -o /dev/null -X POST "$GW/authorize" --data-urlencode "client_id=$CLIENT" \
    --data-urlencode "redirect_uri=$CALLBACK" -d response_type=code -d "code_challenge=$CHALLENGE" \
    -d code_challenge_method=S256 -d state=s12 --data-urlencode "resource=$RESOURCE" \
    -d "scope=coach operator" -d "scope_choice=$2" --data-urlencode "ticket=$1" -d decision=allow
}

step "When something goes wrong: a bad code"
BAD=$(curl -s -X POST "$GW/authorize" --data-urlencode "client_id=$CLIENT" --data-urlencode "redirect_uri=$CALLBACK" \
  -d response_type=code -d "code_challenge=$CHALLENGE" -d code_challenge_method=S256 -d state=s12 \
  --data-urlencode "resource=$RESOURCE" -d "scope=coach operator" -d scope_choice=coach -d ticket=AAAA-BBBB -d decision=allow)
expect "$BAD" 'That link code did not work. Ask the game for a new one.'
grep -qF 'That link code did not work. Ask the game for a new one.' "$DOC" || fail "the tutorial no longer quotes the bad code message"

step "3 and 4. A code from the game, typed in lower case, links Claude as a coach"
T=$(ticket); [ -n "$T" ] || fail "no ticket"
HDR=$(submit "$(echo "$T" | tr 'A-Z' 'a-z')" coach)
expect "$HDR" "303"
expect "$HDR" "Location: $CALLBACK?code="
CODE=$(echo "$HDR" | tr -d '\r' | sed -n 's/^location: .*[?&]code=\([^&]*\).*/\1/Ip')
TOK=$(curl -s -X POST $GW/token -d grant_type=authorization_code -d "code=$CODE" -d "client_id=$CLIENT" \
  --data-urlencode "redirect_uri=$CALLBACK" -d "code_verifier=$VERIFIER" --data-urlencode "resource=$RESOURCE")
expect "$TOK" '"scope":"coach"'
ACCESS=$(echo "$TOK" | sed 's/.*"access_token":"\([^"]*\)".*/\1/')

step "The same code does not work twice"
expect "$(submit "$T" coach)" "401"

mcp() {
  curl -s -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' -d "$1" $GW/mcp
}

step "5. A coach sees no action tools"
TOOLS=$(mcp '{"jsonrpc":"2.0","id":1,"method":"tools/list"}')
expect "$TOOLS" '"name":"get_city_state"'
case "$TOOLS" in *sell_resource*) fail "a coach must not see sell_resource" ;; esac
expect "$(mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sell_resource","arguments":{"resource":"food","quantity":5}}}')" 'unknown tool'

step "8. Revoking in the game stops Claude on its next request"
GRANTS=$(studio --player alice --expect 200 GET /v1/studio/grants 2>/dev/null)
expect "$GRANTS" '"client_name":"Claude"'
studio --player alice --expect 200 DELETE /v1/studio/grants >/dev/null 2>&1
CODE=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' $GW/mcp)
[ "$CODE" = 401 ] || fail "a revoked token still works (HTTP $CODE)"
echo "ok: revoked token gets 401"

printf '\nPASSED: 12-connect-claude-desktop-as-a-player\n'
