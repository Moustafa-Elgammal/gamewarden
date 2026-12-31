#!/usr/bin/env bash
# Runs the portal demo end to end: two people sign in through a real identity provider and see
# different things across two games on two real gateways. Needs Docker and curl. It starts its own
# stack and removes it on exit. "check.sh browser" clicks through the pages instead.
set -euo pipefail
cd "$(dirname "$0")"
P=http://127.0.0.1:18090
TMP=$(mktemp -d)
dc() { docker compose -f compose.yml "$@"; }
code=0
trap 'code=$?; [ $code = 0 ] || dc logs --tail 30; dc down -v --remove-orphans >/dev/null 2>&1; rm -rf "$TMP"; exit $code' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
expect() { case $1 in *"$2"*) echo "ok: $2" ;; *) fail "wanted $2 in: $1" ;; esac; }

# login NAME URL: sign in at the identity provider, keep the session in NAME's cookie jar, and
# print the address the browser ends at.
login() {
  local jar=$TMP/$1 page form
  page=$(curl -sS -L -c "$jar" -b "$jar" "$2")
  form=$(printf '%s' "$page" | sed -n 's/.*<form method="post" action="\([^"]*\)".*/\1/p' | sed 's/&amp;/\&/g')
  [ -n "$form" ] || fail "no sign-in form for $1"
  curl -sS -L -o /dev/null -w '%{url_effective}' -c "$jar" -b "$jar" "http://127.0.0.1:15557$form" \
    --data-urlencode "login=$1@example.com" --data-urlencode password=password
}
# api NAME METHOD PATH [JSON]: one API call as NAME. Prints the status, then the body.
api() {
  curl -sS -w '%{http_code} ' -o "$TMP/body" -b "$TMP/$1" -X "$2" "$P$3" -H 'Content-Type: application/json' ${4:+-d "$4"}
  cat "$TMP/body"
}

echo "==> start the portal, the identity provider and two gateways"
dc up -d --build --quiet-pull
for _ in $(seq 60); do curl -sf $P/readyz >/dev/null && break; sleep 1; done
curl -sf $P/readyz || fail "the portal is not ready"

if [ "${1:-}" = browser ]; then
  echo "==> the same story by clicking, in a real browser"
  mkdir -p out
  dc run --rm browser
  echo "PASS: portal pages (screenshots in examples/portal/out)"
  exit 0
fi

echo "==> a stranger gets nothing"
expect "$(login lee $P/login)" 'error=no_access'
expect "$(api lee GET /api/games)" '401 '

echo "==> ada uses the setup code and adds two games"
case $(login ada "$P/login?invite=demo-setup-code-0123456789") in *error=*) fail "ada cannot sign in" ;; esac
for g in city arena; do
  expect "$(api ada POST /api/games "{\"id\":\"$g\",\"name\":\"$g\",\"url\":\"http://gateway-$g:8080\",\"key_id\":\"admin-1\",\"admin_key\":\"demo-admin-key-$g\"}")" '201 '
  for _ in $(seq 30); do S=$(api ada GET /api/games/$g/status); case $S in *'"state":"ok"'*) break ;; esac; sleep 1; done
  expect "$S" '"state":"ok"'
done

echo "==> ada invites lee as team lead of city only"
LINK=$(api ada POST /api/invites '{"access":{"city":"team_lead"}}' | sed 's/.*"link":"\([^"]*\)".*/\1/')
case $(login lee "$LINK") in *error=*) fail "lee cannot join" ;; esac
expect "$(api ada GET /api/games)" '"id":"arena"'
LEE=$(api lee GET /api/games)
expect "$LEE" '"id":"city"'
case $LEE in *arena*) fail "lee sees arena" ;; esac
expect "$(api lee GET /api/games/city/status)" '"state":"ok"'
expect "$(api lee GET /api/games/arena/status)" '404 '
expect "$(api lee GET /api/staff)" '403 '

echo "==> a wrong admin key is reported, not hidden"
api ada PUT /api/games/arena '{"name":"arena","url":"http://gateway-arena:8080","key_id":"admin-1","admin_key":"wrong"}' >/dev/null
expect "$(api ada GET /api/games/arena/status)" '"state":"key_refused"'

echo "==> disabling lee ends the session at once, and a restart keeps the data"
ID=$(api lee GET /api/session | sed 's/.*"id":"\([^"]*\)".*/\1/')
expect "$(api ada PUT "/api/staff/$ID" '{"access":{"city":"team_lead"},"disabled":true}')" '204 '
expect "$(api lee GET /api/session)" '401 '
dc restart portal >/dev/null 2>&1
for _ in $(seq 30); do curl -sf $P/readyz >/dev/null && break; sleep 1; done
expect "$(api ada GET /api/log)" '"action":"staff.update"'
if dc logs portal 2>&1 | grep -E 'demo-admin-key|demo-setup-code|demo-only-portal-secret|client-secret'; then fail "a secret is in the portal's log"; fi
echo "PASS: portal"
