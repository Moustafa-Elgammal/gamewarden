# shellcheck shell=bash
# Helpers of the portal tutorials' scripts (13 to 17, 19 to 21). Source it, it does nothing on its own. It does by API
# what the tutorials do by clicking, and plays the authenticator app.
#   PORTAL_LOCAL_PORT  set it before, so that two tutorials do not share a port

P=http://127.0.0.1:${PORTAL_LOCAL_PORT:?}
TMP=$(mktemp -d)

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }
dc() { docker compose --progress quiet -p "gamewarden-t$PORTAL_LOCAL_PORT" -f examples/portal/compose.yml --profile demo --profile local "$@"; }
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$TMP"' EXIT

# labels DOC LABEL...: the tutorial and the pages must both use every label.
labels() {
  local doc=$1 label
  shift
  for label in "$@"; do
    grep -qF "**$label**" "$doc" || fail "the tutorial does not mention $label"
    grep -rqF "$label" web/portal/src || fail "no page has $label"
  done
  echo ok
}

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
# invite ACCESS: prints the code of a new invite, made by you.
invite() {
  local link
  link=$(field "$(api you POST /api/invites "{\"access\":$1}")" link)
  case $link in "$P/#/join/"*) printf '%s' "${link##*/}" ;; *) fail "no invite link: $link" ;; esac
}

# start_portal: a fresh stack in which two agents have already played.
start_portal() {
  local played=''
  dc down -v --remove-orphans >/dev/null 2>&1 || true
  dc up -d --build portal-local gateway-city player
  for _ in $(seq 60); do curl -sf "$P/readyz" >/dev/null && break; sleep 1; done
  curl -sf "$P/readyz" >/dev/null || fail "the portal is not ready"
  for _ in $(seq 90); do played=$(dc logs player 2>&1); case $played in *played*) break ;; esac; sleep 1; done
  expect "$played" played
}
# start_studio: the portal as tutorial 13 leaves it. You are the admin, lee is the team lead.
start_studio() {
  start_portal
  enroll you join demo-setup-code-0123456789 'correct horse battery'
  expect "$(api you POST /api/games '{"id":"city","name":"Tiny City","url":"http://gateway-city:8080","key_id":"admin-1","admin_key":"demo-admin-key-city"}')" '201 '
  enroll lee join "$(invite '{"city":"team_lead"}')" 'a small green lamp'
}
# tools VERSION [SED]: the tools of a version, changed by SED, as a JSON string for a draft.
tools() {
  api you GET "/api/games/city/versions/$1/file" | sed 's/^200 //' | tr -d '\n' | sed "${2:-}" | sed 's/\\/\\\\/g; s/"/\\"/g'
}
# draft NAME TITLE BASE DOCUMENT: makes a draft and prints the answer.
draft() { api "$1" POST /api/games/city/changes "{\"title\":\"$2\",\"base\":$3,\"document\":\"$4\"}"; }
draft_id() { printf '%s' "$1" | sed 's/^201 {"id":"\([^"]*\)".*/\1/'; }
# as_agent PLAYER TOOL ARGUMENTS: one call by the player's agent.
as_agent() { dc exec -T player bash examples/portal/agent.sh "$@"; }
