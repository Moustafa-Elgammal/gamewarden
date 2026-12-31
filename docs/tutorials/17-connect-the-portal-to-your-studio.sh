#!/usr/bin/env bash
# Verifies tutorial 17 (docs/tutorials/17-connect-the-portal-to-your-studio.md). Run from the repository root:
#   bash docs/tutorials/17-connect-the-portal-to-your-studio.sh
# Needs Docker (Compose v2) and curl, and the ports 18090 and 15557. It does by API what the tutorial does by
# clicking. It starts its own stack and removes it on exit.
set -euo pipefail

DOC=docs/tutorials/17-connect-the-portal-to-your-studio.md
P=http://127.0.0.1:18090
TMP=$(mktemp -d)
KEYS=.tutorial-keys
step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }
KEYS_UID=$(id -u) KEYS_GID=$(id -g)
export KEYS_UID KEYS_GID
dc() { docker compose --progress quiet -p gamewarden-t17 -f examples/portal/compose.yml -f examples/portal/own-key.yml "$@"; }
[ ! -e "$KEYS/admin-keys.json" ] || fail "$KEYS/admin-keys.json exists. Remove it first"
trap 'dc down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$TMP" "$KEYS/admin-keys.json"; rmdir "$KEYS" 2>/dev/null || true' EXIT

# login NAME [CODE]: sign in at the identity provider, with the code of an invite if there is one.
login() {
  local jar=$TMP/$1 page form to=$P/login
  if [ -n "${2:-}" ]; then
    to=$(curl -sS -c "$jar" -b "$jar" "$P/api/signin" -d "{\"invite\":\"$2\"}" | sed 's/.*"url":"\([^"]*\)".*/\1/')
  fi
  page=$(curl -sS -L -c "$jar" -b "$jar" "$to")
  form=$(printf '%s' "$page" | sed -n 's/.*<form method="post" action="\([^"]*\)".*/\1/p' | sed 's/&amp;/\&/g')
  [ -n "$form" ] || fail "no sign-in form for $1"
  curl -sS -L -o /dev/null -w '%{url_effective}' -c "$jar" -b "$jar" "http://127.0.0.1:15557$form" \
    --data-urlencode "login=$1@example.com" --data-urlencode password=password
}
api() {
  curl -sS -w '%{http_code} ' -o "$TMP/body" -b "$TMP/$1" -X "$2" "$P$3" -H 'Content-Type: application/json' ${4:+-d "$4"}
  cat "$TMP/body"
}
game() { printf '{"id":"city","name":"Tiny City","url":"http://gateway-city:8080","key_id":"%s","admin_key":"%s"}' "$1" "$2"; }

step "The tutorial has the settings that this script uses"
for text in /login/callback '--oidc-issuer=' '--oidc-client-id=' GAMEWARDEN_PORTAL_SECRET GAMEWARDEN_PORTAL_SETUP_CODE --admin-keys-file --ops-addr 'wget -qO- http://127.0.0.1:9091/metrics' demo-setup-code-0123456789; do
  grep -qF -- "$text" "$DOC" || fail "the tutorial does not mention $text"
done
echo ok

step "1. Start the portal with an identity provider"
dc down -v --remove-orphans >/dev/null 2>&1 || true
mkdir -p "$KEYS"
printf '{"portal-1":"tutorial-portal-admin-key-0001"}\n' >"$KEYS/admin-keys.json"
chmod 600 "$KEYS/admin-keys.json"
dc up -d --build portal gateway-city
for _ in $(seq 60); do curl -sf $P/readyz >/dev/null && break; sleep 1; done
curl -sf $P/readyz >/dev/null || fail "the portal is not ready"

expect "$(dc exec -T dex wget -qO- http://127.0.0.1:9091/metrics)" 'portal_sign_ins_total{way="sso",result="ok"} 0'
[ "$(curl -s -o /dev/null -w '%{http_code}' $P/metrics)" = 404 ] || fail "the staff's address serves the metrics"

step "2. What the portal says about missing settings"
expect "$(dc run --rm --no-deps -e GAMEWARDEN_PORTAL_SECRET=short portal --public-url=http://portal.example.com 2>&1 || true)" configuration

step "3. Become the first admin"
expect "$(login lee)" 'error=no_access'
case $(login ada demo-setup-code-0123456789) in *error=*) fail "ada cannot sign in" ;; esac
expect "$(api ada GET /api/session)" 'ada@example.com'

step "4. Give the portal a key of its own"
expect "$(api ada POST /api/games "$(game portal-1 tutorial-portal-admin-key-0001)")" '201 '
for _ in $(seq 30); do S=$(api ada GET /api/games/city/status); case $S in *'"state":"ok"'*) break ;; esac; sleep 1; done
expect "$S" '"state":"ok"'
printf '{"portal-2":"tutorial-portal-admin-key-0002"}\n' >"$KEYS/admin-keys.json"
dc kill -s HUP gateway-city
for _ in $(seq 10); do S=$(api ada GET /api/games/city/status); case $S in *key_refused*) break ;; esac; sleep 1; done
expect "$S" key_refused
api ada PUT /api/games/city "$(game portal-2 tutorial-portal-admin-key-0002)" >/dev/null
expect "$(api ada GET /api/games/city/status)" '"state":"ok"'

step "5. Invite a colleague"
LINK=$(api ada POST /api/invites '{"access":{"city":"tech_manager"}}' | sed 's/.*"link":"\([^"]*\)".*/\1/')
expect "$LINK" "$P/#/join/"
case $(login lee "${LINK##*/}") in *error=*) fail "lee cannot join" ;; esac
expect "$(api lee GET /api/games)" '"name":"Tiny City"'

printf '\nPASSED: 17-connect-the-portal-to-your-studio\n'
