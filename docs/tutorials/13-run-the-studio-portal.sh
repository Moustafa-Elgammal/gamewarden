#!/usr/bin/env bash
# Verifies tutorial 13 (docs/tutorials/13-run-the-studio-portal.md). Run from the repository root:
#   bash docs/tutorials/13-run-the-studio-portal.sh
# Needs Docker (Compose v2), curl and openssl. It does by API what the tutorial does by clicking, and
# plays the authenticator app. examples/portal/check.sh browser does the clicking. It starts its own
# stack and removes it on exit.
set -euo pipefail

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }

export PORTAL_LOCAL_PORT=18113
P=http://127.0.0.1:$PORTAL_LOCAL_PORT
DOC=docs/tutorials/13-run-the-studio-portal.md
TMP=$(mktemp -d)
dc() { docker compose --progress quiet -p gamewarden-t13 -f examples/portal/compose.yml --profile demo --profile local "$@"; }
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$TMP"' EXIT

# api NAME METHOD PATH [JSON]: one call as NAME. Prints the status, then the body.
api() {
  curl -sS -w '%{http_code} ' -o "$TMP/body" -b "$TMP/$1" -c "$TMP/$1" -X "$2" "$P$3" -H 'Content-Type: application/json' ${4:+-d "$4"}
  cat "$TMP/body"
}
field() { printf '%s' "$1" | sed "s/.*\"$2\":\"\([^\"]*\)\".*/\1/"; }

# totp KEY AHEAD: the six digits an authenticator app shows, AHEAD steps of 30 seconds from now.
totp() {
  local abc=ABCDEFGHIJKLMNOPQRSTUVWXYZ234567 hex='' buf=0 n=0 i v mac off
  for ((i = 0; i < ${#1}; i++)); do
    v=${abc%%"${1:i:1}"*}
    buf=$(((buf << 5 | ${#v}) & 0xffff)) n=$((n + 5))
    if ((n >= 8)); then n=$((n - 8)) hex+=$(printf '%02x' $(((buf >> n) & 255))); fi
  done
  mac=$(printf '%b' "$(printf '%016x' $(($(date +%s) / 30 + $2)) | sed 's/../\\x&/g')" |
    openssl dgst -sha1 -mac HMAC -macopt "hexkey:$hex" | sed 's/.* //')
  off=$((16#${mac:39:1}))
  printf '%06d' $(((16#${mac:off*2:8} & 0x7fffffff) % 1000000))
}
# enroll NAME join|reset CODE PASSWORD: what the page behind an invite or reset link does.
enroll() {
  local got key
  got=$(api "$1" POST /api/local/setup "{\"code\":\"$3\"}")
  key=$(field "$got" secret)
  [ ${#key} = 32 ] || fail "no key for the app: $got"
  printf '%s' "$key" >"$TMP/$1.key"
  got=$(api "$1" POST "/api/local/$2" "{\"code\":\"$3\",\"email\":\"$1@example.com\",\"password\":\"$4\",\"setup\":\"$(field "$got" setup)\",\"totp\":\"$(totp "$key" 0)\"}")
  expect "$got" '200 {"recovery":["'
}

step "The tutorial names the buttons as the pages do"
for label in 'Create account' 'I saved them' 'Add game' 'Invite' 'Create link' 'New role' 'Stop now' 'Start again' 'New draft' \
  'Make draft' 'Amount a day' 'Save to draft' 'Publish' 'Roll back' 'Reset password and app' 'Connected'; do
  grep -qF "**$label**" "$DOC" || fail "the tutorial does not mention $label"
  grep -rqF "$label" web/portal/src || fail "no page has $label"
done
echo ok

step "1. Start the portal and a game"
dc down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build portal-local gateway-city player
for _ in $(seq 60); do curl -sf $P/readyz >/dev/null && break; sleep 1; done
curl -sf $P/readyz >/dev/null || fail "the portal is not ready"
for _ in $(seq 90); do PLAYED=$(dc logs player 2>&1); case $PLAYED in *played*) break ;; esac; sleep 1; done
expect "$PLAYED" played

step "2. Become the first admin"
expect "$(curl -sS -o /dev/null -w '%{redirect_url}' "$P/login?invite=demo-setup-code-0123456789")" "$P/#/join/demo-setup-code-0123456789"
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
FILE=$(api lee GET /api/games/city/versions/1/file | sed 's/^200 //' | tr -d '\n')
expect "$FILE" '"per_day_amount": 300'
NEW=$(printf '%s' "$FILE" | sed 's/"per_day_amount": 300/"per_day_amount": 200/; s/\\/\\\\/g; s/"/\\"/g')
DRAFT=$(api lee POST /api/games/city/changes "{\"title\":\"Lower limit\",\"base\":1,\"document\":\"$NEW\"}")
expect "$DRAFT" '"publish":"forbidden"'
ID=$(printf '%s' "$DRAFT" | sed 's/^201 {"id":"\([^"]*\)".*/\1/')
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
expect "$(dc exec -T portal-local /portal --public-url=$P --local-accounts --reset-link=you@example.com)" "$P/#/reset/"

printf '\nPASSED: 13-run-the-studio-portal\n'
