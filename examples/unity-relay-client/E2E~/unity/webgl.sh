#!/usr/bin/env bash
# Builds a WebGL player of the package's Basic sample and runs it in headless Chromium against
# the real gateway, all in Docker except the Unity build. Needs Docker, curl, python3 and a
# licensed Unity editor with WebGL Build Support, so CI cannot run it. Run from the repository
# root:
#
#   bash 'examples/unity-relay-client/E2E~/unity/webgl.sh'
#
# The player is a one-scene project: webgl/WebGLBootstrap.cs adds RelayBehaviour (the sample,
# unchanged) with the relay and ticket URLs from the page's query string. The `web` container
# serves the build and a /ticket endpoint on one origin (http://web:8000), as a web game's own
# backend would; this script mints the tickets behind it. The gateway allows that origin with
# --relay-allowed-origins and no other. The `browser` container (Playwright's Chromium) opens
# the page; this script plays the agent over MCP; then the page tells the player to finish, the
# sample says bye, and the page closes.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
PKG=$(cd "$HERE/../.." && pwd)
UNITY=${UNITY:-$(ls -d /Applications/Unity/Hub/Editor/*/Unity.app/Contents/MacOS/Unity 2>/dev/null | sort -V | tail -1)}
[ -x "$UNITY" ] || { echo "set UNITY to the Unity editor binary" >&2; exit 2; }
WORK=${WORK:-$(mktemp -d)}
PROJECT=$WORK/RelayWebGL
export WEBGL_BUILD=$WORK/build-webgl
export WEBGL_STATE=$WORK/state-webgl
rm -rf "$WEBGL_STATE"; mkdir -p "$WEBGL_STATE"

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }

export TUTORIAL_PORT=${WEBGL_GATEWAY_PORT:-18180} TUTORIAL_OPS_PORT=${WEBGL_OPS_PORT:-19180}
export WEBGL_PAGE_PORT=${WEBGL_PAGE_PORT:-18181} WEBGL_TICKET_PORT=${WEBGL_TICKET_PORT:-18182}
PORT=$TUTORIAL_PORT OPS=$TUTORIAL_OPS_PORT TICKET_PORT=$WEBGL_TICKET_PORT
dc() { docker compose --progress quiet -p gamewarden-unity-webgl -f docker-compose.yml -f examples/tutorials/compose.ports.yml -f examples/tutorials/compose.oauth.yml -f 'examples/unity-relay-client/E2E~/unity/compose.yml' -f 'examples/unity-relay-client/E2E~/unity/webgl/compose.yml' "$@"; }
studio() { dc run --rm -T dev bin/studiocall "$@"; }
oauth() { dc run --rm -T dev bin/oauthclient "$@"; }
export -f dc studio
TICKETS_PID= BROWSER_PID=
cleanup() {
  [ -n "$BROWSER_PID" ] && kill "$BROWSER_PID" 2>/dev/null
  [ -n "$TICKETS_PID" ] && kill "$TICKETS_PID" 2>/dev/null
  dc --profile tools down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

step "0. Build the WebGL player of the Basic sample"
if [ ! -d "$PROJECT/Assets" ]; then
  "$UNITY" -batchmode -nographics -createProject "$PROJECT" -quit -logFile "$WORK/create.log"
  python3 -I - "$PROJECT/Packages/manifest.json" "file:$PKG" <<'PY'
import json, sys
path, source = sys.argv[1], sys.argv[2]
m = json.load(open(path))
m["dependencies"]["com.gamewarden.relay-client"] = source
json.dump(m, open(path, "w"), indent=2)
PY
fi
# Copied on every run, so a kept WORK folder builds the current files.
mkdir -p "$PROJECT/Assets/Samples/Basic" "$PROJECT/Assets/Scripts/Editor" "$PROJECT/Assets/WebGLTemplates/Relay"
cp "$PKG/Samples~/Basic/"*.cs "$PROJECT/Assets/Samples/Basic/" # what "Import sample" does
cp "$HERE/webgl/WebGLBootstrap.cs" "$PROJECT/Assets/Scripts/"
cp "$HERE/webgl/Editor/BuildWebGL.cs" "$PROJECT/Assets/Scripts/Editor/"
cp "$HERE/webgl/template/index.html" "$PROJECT/Assets/WebGLTemplates/Relay/"
if [ ! -f "$PROJECT/Assets/Scenes/Relay.unity" ]; then
  "$UNITY" -batchmode -nographics -projectPath "$PROJECT" -buildTarget WebGL -executeMethod BuildWebGLCli.MakeScene -quit -logFile "$WORK/scene.log" \
    || { tail -40 "$WORK/scene.log"; fail "could not make the scene"; }
fi
rm -rf "$WEBGL_BUILD"
"$UNITY" -batchmode -nographics -projectPath "$PROJECT" -buildTarget WebGL -executeMethod BuildWebGLCli.Build \
  -out "$WEBGL_BUILD" -quit -logFile "$WORK/build-webgl.log" || { tail -60 "$WORK/build-webgl.log"; fail "the build failed"; }
grep '\[build\]' "$WORK/build-webgl.log"
if grep -q "has no meta file, but it's in an immutable folder" "$WORK/build-webgl.log"; then
  fail "Unity ignored package files that have no .meta"
fi
ls "$WEBGL_BUILD/Build/"*.wasm >/dev/null 2>&1 || fail "no .wasm in the build: this is not a WebGL build"
grep -q GwRelayOpen "$WEBGL_BUILD/Build/"*.framework.js || fail "the build does not contain RelaySocket.jslib"

step "1. Start the gateway with the relay on, the Basic sample's two tools and one allowed origin"
dc --profile tools down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build gateway
for _ in $(seq 1 60); do curl -sf http://127.0.0.1:$OPS/readyz >/dev/null && break; sleep 1; done
curl -s http://127.0.0.1:$OPS/readyz | grep -q ready || fail "gateway is not ready"
dc logs gateway 2>&1 | grep -o '"browser_origins":"[^"]*"' | head -1 || true

step "2. Build the helpers and mint relay tickets for alice, as the game's backend would"
dc build --quiet dev
dc run --rm -T dev go build -o bin/ ./examples/studiocall ./examples/oauthclient
python3 -I - "$TICKET_PORT" >"$WEBGL_STATE/tickets.log" 2>&1 <<'PY' &
import http.server, json, subprocess, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        out = subprocess.run(["bash", "-c", "studio --player alice --expect 201 POST /v1/studio/relay/tickets"],
                             capture_output=True, text=True).stdout
        body = json.dumps({"ticket": json.loads(out[out.index("{"):])["ticket"]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
        print("minted a ticket", flush=True)
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY
TICKETS_PID=$!
for _ in $(seq 1 30); do curl -sf http://127.0.0.1:$TICKET_PORT/ 2>/dev/null | grep -q '"ticket"' && break; sleep 1; done
curl -sf http://127.0.0.1:$TICKET_PORT/ | grep -q '"ticket"' || fail "the ticket endpoint does not work"
dc up -d web
for _ in $(seq 1 30); do curl -sf http://127.0.0.1:$WEBGL_PAGE_PORT/ticket 2>/dev/null | grep -q '"ticket"' && break; sleep 1; done
curl -sf http://127.0.0.1:$WEBGL_PAGE_PORT/ticket | grep -q '"ticket"' || fail "the page server's /ticket does not work"
curl -sf -o /dev/null http://127.0.0.1:$WEBGL_PAGE_PORT/index.html || fail "the page server does not serve the build"

step "2b. A page on an origin the gateway does not list is refused, even with a good ticket"
T=$(curl -sf http://127.0.0.1:$TICKET_PORT/ | sed 's/.*"ticket": *"\([^"]*\)".*/\1/')
ws_status() { curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' -H "Origin: $1" \
  "http://127.0.0.1:$PORT/v1/relay/connect?ticket=$2" || true; }
CODE=$(ws_status http://evil.test "$T"); echo "Origin http://evil.test, good ticket: $CODE"; [ "$CODE" = 403 ] || fail "expected 403, got $CODE"
CODE=$(ws_status http://web:8000 nope); echo "Origin http://web:8000, bad ticket: $CODE"; [ "$CODE" = 401 ] || fail "expected 401, got $CODE"

step "3. Headless Chromium opens the page: the sample fetches a ticket and connects from the browser"
dc --profile tools run --rm -T browser >"$WEBGL_STATE/driver.log" 2>&1 &
BROWSER_PID=$!
for _ in $(seq 1 300); do
  curl -s http://127.0.0.1:$OPS/metrics | grep -q '^relay_connections 1$' && break
  kill -0 $BROWSER_PID 2>/dev/null || { cat "$WEBGL_STATE/driver.log"; tail -40 "$WEBGL_STATE/console.log" 2>/dev/null; fail "the browser exited before connecting"; }
  sleep 1
done
curl -s http://127.0.0.1:$OPS/metrics | grep '^relay_connections ' | tee /dev/stderr | grep -q ' 1$' \
  || { cat "$WEBGL_STATE/driver.log"; tail -40 "$WEBGL_STATE/console.log" 2>/dev/null; fail "the page did not connect"; }
grep -E '^\[(driver|page|boot)\]' "$WEBGL_STATE/driver.log" || true

step "4. alice links an agent as operator and calls the sample's tools"
LT=$(studio --player alice --expect 201 POST /v1/studio/link-tickets 2>/dev/null | sed 's/.*"ticket":"\([^"]*\)".*/\1/')
ACCESS=$(oauth --ticket "$LT" --scope operator | sed 's/.*"access_token":"\([^"]*\)".*/\1/')
mcp() {
  curl -s -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2}}" http://127.0.0.1:$PORT/mcp
  echo
}
OUTP=$(mcp get_wood '{}'); echo "$OUTP"; expect "$OUTP" '\"wood\":10'
OUTP=$(mcp chop_tree '{"count":3}'); echo "$OUTP"; expect "$OUTP" '\"wood\":13'
OUTP=$(mcp chop_tree '{"count":0}'); echo "$OUTP"; expect "$OUTP" 'invalid_arguments'
OUTP=$(mcp get_wood '{}'); echo "$OUTP"; expect "$OUTP" '\"wood\":13'
touch "$WEBGL_STATE/agent-done"

step "5. The page tells the player to finish: the sample says bye and the page closes"
set +e; wait $BROWSER_PID; code=$?; set -e; BROWSER_PID=
cat "$WEBGL_STATE/driver.log"
[ "$code" = 0 ] || { tail -40 "$WEBGL_STATE/console.log" 2>/dev/null; fail "the browser driver exited with $code"; }
[ "$(cat "$WEBGL_STATE/wood" 2>/dev/null)" = 13 ] || fail "the player saw wood $(cat "$WEBGL_STATE/wood" 2>/dev/null || echo missing), not 13"
echo "wood seen by the player: 13"
OUTP=$(mcp get_wood '{}'); echo "$OUTP"; expect "$OUTP" 'client_offline'
curl -s http://127.0.0.1:$OPS/metrics | grep -E '^relay_socket_closes_total' | tee /dev/stderr | grep -q 'reason="bye"' || fail "the bye was not counted"
if [ -s "$WEBGL_STATE/errors" ]; then cat "$WEBGL_STATE/errors"; fail "the page logged errors"; fi
grep -E 'Exception' "$WEBGL_STATE/console.log" && fail "the player logged an exception"

printf '\nPASS: the Basic sample in a WebGL player (%s) in headless Chromium against the real gateway\n' "$(basename "$(dirname "$(dirname "$(dirname "$(dirname "$UNITY")")")")")"
