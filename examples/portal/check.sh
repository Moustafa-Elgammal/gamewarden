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
trap 'code=$?; [ $code = 0 ] || dc logs --tail 30; dc --profile demo --profile local --profile check down -v --remove-orphans >/dev/null 2>&1; rm -rf "$TMP"; exit $code' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
expect() { case $1 in *"$2"*) echo "ok: $2" ;; *) fail "wanted $2 in: $1" ;; esac; }

# login NAME [CODE]: sign in at the identity provider, with the code of an invite if there is one, keep
# the session in NAME's cookie jar, and print the address the browser ends at.
login() {
  local jar=$TMP/$1 page form to=$P/login
  if [ -n "${2:-}" ]; then
    to=$(curl -sS -c "$jar" -b "$jar" "$P/api/signin" -d "{\"invite\":\"$2\"}" | sed 's/.*"url":"\([^"]*\)".*/\1/')
    case $to in "http://127.0.0.1:15557/"*) ;; *) fail "no address to sign in at: $to" ;; esac
    case $to in *"$2"*) fail "the code is in the address: $to" ;; esac
  fi
  page=$(curl -sS -L -c "$jar" -b "$jar" "$to")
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
dc --profile demo --profile local up -d --build --quiet-pull
for _ in $(seq 60); do curl -sf $P/readyz >/dev/null && break; sleep 1; done
curl -sf $P/readyz || fail "the portal is not ready"
curl -sf http://127.0.0.1:18091/readyz || fail "the portal without an identity provider is not ready"
for _ in $(seq 60); do PLAYED=$(dc logs player 2>&1); case $PLAYED in *played*) break ;; esac; sleep 1; done
expect "$PLAYED" played

if [ "${1:-}" = browser ]; then
  echo "==> the same story by clicking, in a real browser"
  mkdir -p out
  dc run --rm browser
  echo "==> the operator can make a reset link for an admin who is locked out"
  expect "$(dc exec -T portal-local /portal --public-url=http://127.0.0.1:18091 --local-accounts --reset-link=max@example.com)" 'http://127.0.0.1:18091/#/reset/'
  if dc logs portal-local 2>&1 | grep -E 'correct horse|green lamp|demo-setup-code|demo-only-portal-secret'; then fail "a secret is in the portal's log"; fi
  echo "PASS: portal pages (screenshots in examples/portal/out)"
  exit 0
fi

echo "==> a stranger gets nothing"
expect "$(login lee)" 'error=no_access'
expect "$(api lee GET /api/games)" '401 '

echo "==> from outside, without an account"
for base in $P http://127.0.0.1:18091; do
  # Every route in the handler, read from the code so that a new one is tested too.
  ROUTES=0
  while read -r method path; do
    path=$(printf '%s' "$path" | sed 's/{[a-z]*}/1/g')
    case $path in /api/logout | /api/signin | /api/local/setup | /api/local/join | /api/local/reset | /api/local/login) continue ;; esac
    for cookie in "" "gwportal=0000000000000000000000000000000000000000000000000000000000000000" "gwportal=1%27%20OR%201=1"; do
      S=$(curl -sS -o /dev/null -w '%{http_code}' -X "$method" ${cookie:+-H "Cookie: $cookie"} -H 'X-AG-Player: ada@example.com' -H 'X-Dev-Player: ada' "$base$path" -d '{}')
      case $S in 401) ;; 404) [ "$path" = /api/local/password ] || fail "$method $path: $S" ;; *) fail "$method $path without an account: $S" ;; esac
    done
    ROUTES=$((ROUTES + 1))
  done < <(sed -n 's/.*mux.HandleFunc("\([A-Z]*\) \(\/api\/[^"]*\)".*/\1 \2/p' ../../internal/portal/handler.go)
  [ "$ROUTES" -gt 25 ] || fail "only $ROUTES routes found"
  echo "ok: $ROUTES routes refuse a stranger"
  HEAD=$(curl -sS -D - -o /dev/null "$base/")
  for want in "Content-Security-Policy: default-src 'self'" "frame-ancestors 'none'" 'X-Content-Type-Options: nosniff' 'Referrer-Policy: no-referrer' 'Cross-Origin-Opener-Policy: same-origin'; do expect "$HEAD" "$want"; done
  expect "$(curl -sS -X POST "$base/api/logout" -H 'Origin: https://evil.example' -H 'Sec-Fetch-Site: cross-site')" cross_origin
  for path in /../portal /%2e%2e/portal /assets/ /assets/..%2f..%2fportal /.git/config; do
    S=$(curl -sS --path-as-is -o /dev/null -w '%{http_code}' "$base$path")
    case $S in 404 | 400 | 301 | 307) ;; *) fail "$path: $S" ;; esac
  done
  echo "ok: no files outside the pages"
  S=$(curl -sS -o /dev/null -w '%{http_code}' -H "X-Large: $(head -c 100000 /dev/zero | tr '\0' a)" "$base/")
  [ "$S" = 431 ] || fail "100 KB of headers: $S"
done
L=http://127.0.0.1:18091/api/local
expect "$(curl -sS $L/login -d '{"email":"x@example.com","password":"wrong wrong wrong","totp":"000000"}')" wrong_login
expect "$(curl -sS $L/setup -d '{"code":"guess"}')" link_invalid
expect "$(head -c 3000000 /dev/zero | tr '\0' ' ' | curl -sS $L/join --data-binary @-)" invalid_request
expect "$(curl -sS -X POST $P/api/local/login -d '{}')" not_found

echo "==> ada uses the setup code and adds two games"
case $(login ada demo-setup-code-0123456789) in *error=*) fail "ada cannot sign in" ;; esac
for g in city arena; do
  expect "$(api ada POST /api/games "{\"id\":\"$g\",\"name\":\"$g\",\"url\":\"http://gateway-$g:8080\",\"key_id\":\"admin-1\",\"admin_key\":\"demo-admin-key-$g\"}")" '201 '
  for _ in $(seq 30); do S=$(api ada GET /api/games/$g/status); case $S in *'"state":"ok"'*) break ;; esac; sleep 1; done
  expect "$S" '"state":"ok"'
done

echo "==> ada invites lee as team lead of city only"
LINK=$(api ada POST /api/invites '{"access":{"city":"team_lead"}}' | sed 's/.*"link":"\([^"]*\)".*/\1/')
expect "$LINK" "$P/#/join/"
case $(login lee "${LINK##*/}") in *error=*) fail "lee cannot join" ;; esac
expect "$(api ada GET /api/games)" '"id":"arena"'
LEE=$(api lee GET /api/games)
expect "$LEE" '"id":"city"'
case $LEE in *arena*) fail "lee sees arena" ;; esac
expect "$(api lee GET /api/games/city/status)" '"state":"ok"'
expect "$(api lee GET /api/games/arena/status)" '404 '
expect "$(api lee GET /api/staff)" '403 '

echo "==> ada sees an open invite and removes it, lee cannot"
UNUSED=$(api ada POST /api/invites '{"access":{"city":"viewer"}}' | sed 's/.*"link":"\([^"]*\)".*/\1/')
OPEN=$(api ada GET /api/invites)
expect "$OPEN" '"by":"ada@example.com"'
case $OPEN in *"${UNUSED##*/}"*) fail "the list has the code of a link" ;; esac
OPEN=$(printf '%s' "$OPEN" | sed 's/.*"invites":\[{"id":"\([^"]*\)".*/\1/')
expect "$(api lee GET /api/invites)" '403 '
expect "$(api lee DELETE "/api/invites/$OPEN")" '403 '
expect "$(api ada DELETE "/api/invites/$OPEN")" '204 '
expect "$(api ada DELETE "/api/invites/$OPEN")" '404 '
expect "$(api ada GET /api/invites)" '"invites":[]'
expect "$(login lee "${UNUSED##*/}")" 'error=invite_invalid'

echo "==> lee finds who used a tool today, and cannot cut an agent off"
expect "$(api lee GET "/api/games/city/read/activity?tool=sell_resource&outcome=ok&since=$(date -u +%Y-%m-%dT00:00:00Z)")" '"player":"alice"'
expect "$(api lee GET /api/games/city/read/usage)" '"tool":"get_city_state","ok":3'
expect "$(api lee GET /api/games/city/read/players)" '"player":"bob"'
expect "$(api lee GET /api/games/city/read/clients)" '"players":["alice"]'
expect "$(api lee GET /api/games/city/read/tools)" '"name":"sell_resource"'
expect "$(api lee GET /api/games/city/read/switches)" '"switches":[]'
expect "$(api lee GET /api/games/city/activity.csv)" ',alice,sell_resource,medium,denied,invalid_arguments,'
expect "$(api ada GET /api/games/arena/read/clients)" '"error":"not_available"'
AGENT=$(api lee GET '/api/games/city/read/agents?player=bob' | sed 's/.*"id":"\([^"]*\)".*/\1/')
expect "$(api lee DELETE "/api/games/city/agents/$AGENT?player=bob")" '403 '
expect "$(api ada DELETE "/api/games/city/agents/$AGENT?player=bob")" '204 '
expect "$(api lee GET '/api/games/city/read/agents?player=bob')" '"grants":[]'

echo "==> lee drafts a change, ada publishes it and rolls it back"
DOC=$(api lee GET /api/games/city/versions/1/file | sed 's/^200 //' | tr -d '\n')
case $DOC in *'"per_day_amount": 300'*) ;; *) fail "no limit of 300 in: $DOC" ;; esac
NEW=$(printf '%s' "$DOC" | sed 's/"per_day_amount": 300/"per_day_amount": 200/; s/\\/\\\\/g; s/"/\\"/g')
CHANGE=$(api lee POST /api/games/city/changes "{\"title\":\"Lower limit\",\"base\":1,\"document\":\"$NEW\"}")
expect "$CHANGE" '"state":"draft"'
CHANGE=$(printf '%s' "$CHANGE" | sed 's/^201 {"id":"\([^"]*\)".*/\1/')
expect "$(api lee POST "/api/games/city/changes/$CHANGE/publish" '{"rev":1}')" '403 '
expect "$(api ada POST "/api/games/city/changes/$CHANGE/publish" '{"rev":1}')" '"version":2'
expect "$(api lee GET /api/games/city/read/tools)" '"per_day_amount":200'
expect "$(api ada POST /api/games/city/versions/1/activate)" '204 '
# The gateway names the person too, not only the portal's own log.
expect "$(api ada GET '/api/games/city/read/activity?tool=admin.manifest.activate')" '"player":"ada@example.com"'
expect "$(api lee GET /api/games/city/read/tools)" '"per_day_amount":300'

echo "==> a draft shows what its limits would have refused"
LOOK=$(printf '%s' "$DOC" | sed 's/"name": "get_city_state",/&"caps": {"cooldown_seconds": 3600},/; s/"per_day_amount": 300/"per_day_amount": 200/; s/\\/\\\\/g; s/"/\\"/g')
LOOK=$(api lee POST /api/games/city/changes "{\"title\":\"Look less often\",\"base\":1,\"document\":\"$LOOK\"}" | sed 's/^201 {"id":"\([^"]*\)".*/\1/')
PAST=$(api lee GET "/api/games/city/changes/$LOOK/preview?days=7")
expect "$PAST" '"complete":true'
expect "$PAST" '{"name":"get_city_state","calls":3,"players":2,"refused_cooldown":1,"refused_day":0,"players_refused":1,"refused_before":0}'
expect "$PAST" '"not_covered":[{"tool":"sell_resource","why":"amount"}]'
case $PAST in *alice* | *bob*) fail "the preview names a player" ;; esac
expect "$(api lee GET "/api/games/city/changes/$LOOK/preview?days=8")" '400 '
expect "$(api lee DELETE "/api/games/city/changes/$LOOK")" '204 '
expect "$(api lee GET "/api/games/city/changes/$LOOK/preview")" '"error":"changed_meanwhile"'

echo "==> lee stops a tool and starts it again"
expect "$(api lee PUT /api/games/city/switches '{"tool":"sell_resource","reason":"price bug","stop":true}')" '204 '
expect "$(api lee GET /api/games/city/read/switches)" '"tool":"sell_resource"'
expect "$(api lee PUT /api/games/city/switches '{"tool":"sell_resource","stop":false}')" '204 '
expect "$(api lee GET /api/games/city/read/switches)" '"switches":[]'

echo "==> the portal's secret is replaced, and back"
OLD=demo-only-portal-secret-0123456789abcdef NEW=demo-only-portal-secret-the-next-one-1234
reseal() { dc exec -T -e GAMEWARDEN_PORTAL_SECRET="$1" -e GAMEWARDEN_PORTAL_SECOND_SECRET="$2" portal /portal --reseal; }
expect "$(dc exec -T -e GAMEWARDEN_PORTAL_SECRET=$NEW portal /portal --reseal || true)" 'unreadable: game city'
expect "$(api ada GET /api/games/city/status)" '"state":"ok"' # that changed nothing
expect "$(reseal $NEW $OLD)" '2 encrypted again, 2 now current, 0 left, 0 unreadable'
expect "$(reseal $NEW $OLD)" '0 encrypted again, 2 now current'
expect "$(api ada POST /api/games '{"id":"late","name":"late","url":"http://gateway-city:8080","key_id":"admin-1","admin_key":"demo-admin-key-city"}')" '503 {"error":"portal_key_replaced"}'
expect "$(reseal $OLD $NEW)" '2 encrypted again'
wrong() { dc exec -T -e GAMEWARDEN_PORTAL_SECRET=$NEW portal /portal --reseal "$@" 2>&1; }
expect "$(wrong || true)" '--accept-unreadable=2 goes on'
expect "$(wrong --accept-unreadable=1 || true)" 'nothing was changed'
expect "$(wrong --accept-unreadable=2)" 'If this was a mistake, go back now'
expect "$(api ada POST /api/games '{"id":"late","name":"late","url":"http://gateway-city:8080","key_id":"admin-1","admin_key":"demo-admin-key-city"}')" '503 {"error":"portal_key_replaced"}'
expect "$(reseal $OLD $NEW)" '2 now current, 0 left, 0 unreadable'
expect "$(api ada GET /api/games/city/status)" '"state":"ok"'
expect "$(api ada GET /api/log)" '"action":"secret.reseal"'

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

echo "==> the metrics are on the ops port only, and name nobody"
curl -s -o /dev/null -w '%{http_code}\n' $P/metrics | grep -qx 404 || fail "the staff's address serves the metrics"
METRICS=$(dc exec -T dex wget -qO- http://127.0.0.1:9091/metrics) # dex shares the portal's network
expect "$METRICS" 'portal_http_requests_total{route="GET /api/log",code="200"}'
expect "$METRICS" 'portal_sign_ins_total{way="sso",result="unavailable"} 0'
expect "$METRICS" 'portal_sealed_values{state="current"} 2'
expect "$METRICS" 'pgx_pool'
case $METRICS in *example.com*|*city*|*arena*) fail "a name is in the metrics" ;; esac
expect "$(dc exec -T dex wget -qO- http://127.0.0.1:9091/readyz)" '"ready"'
if dc logs portal 2>&1 | grep -E 'demo-admin-key|demo-setup-code|demo-only-portal-secret|client-secret'; then fail "a secret is in the portal's log"; fi
echo "PASS: portal"
