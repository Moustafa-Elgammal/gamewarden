#!/usr/bin/env bash
# Runs the package's Basic sample (Samples~/Basic/RelayBehaviour.cs) inside the Unity editor, in
# play mode, against the real gateway in Docker. Needs Docker, curl, python3 and a licensed Unity
# editor, so CI cannot run it. Run from the repository root:
#
#   bash 'examples/unity-relay-client/E2E~/unity/run.sh'                  # this checkout
#   PACKAGE_REF=main bash 'examples/unity-relay-client/E2E~/unity/run.sh'  # install from GitHub
#
# It creates a fresh project (PROJECT, default a temporary folder), installs the package from
# this checkout or, with PACKAGE_REF, from the git URL a game developer would use, imports the
# Basic sample and runs RelayPlayModeTests.cs. The test drives the sample; this script mints
# relay tickets as the game's backend would, and plays the agent over MCP.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
PKG=$(cd "$HERE/../.." && pwd)
UNITY=${UNITY:-$(ls -d /Applications/Unity/Hub/Editor/*/Unity.app/Contents/MacOS/Unity 2>/dev/null | sort -V | tail -1)}
[ -x "$UNITY" ] || { echo "set UNITY to the Unity editor binary" >&2; exit 2; }
PROJECT=${PROJECT:-$(mktemp -d)/RelayTest}
STATE=$(dirname "$PROJECT")/relay-e2e-state
rm -rf "$STATE"; mkdir -p "$STATE"

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }

export TUTORIAL_PORT=18110 TUTORIAL_OPS_PORT=19110
PORT=$TUTORIAL_PORT OPS=$TUTORIAL_OPS_PORT TICKET_PORT=18140
dc() { docker compose --progress quiet -p gamewarden-unity-editor -f docker-compose.yml -f examples/tutorials/compose.ports.yml -f examples/tutorials/compose.oauth.yml -f 'examples/unity-relay-client/E2E~/unity/compose.yml' "$@"; }
studio() { dc run --rm -T dev bin/studiocall "$@"; }
oauth() { dc run --rm -T dev bin/oauthclient "$@"; }
export -f dc studio
TICKETS_PID=
cleanup() { [ -n "$TICKETS_PID" ] && kill "$TICKETS_PID" 2>/dev/null; dc down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

step "0. A fresh Unity project with the package, the Basic sample and the play mode test"
if [ -n "${PACKAGE_REF:-}" ]; then
  SOURCE="https://github.com/Moustafa-Elgammal/gamewarden.git?path=examples/unity-relay-client#$PACKAGE_REF"
else
  SOURCE="file:$PKG"
fi
[ -d "$PROJECT/Assets" ] || "$UNITY" -batchmode -nographics -createProject "$PROJECT" -quit -logFile "$STATE/create.log"
python3 -I - "$PROJECT/Packages/manifest.json" "$SOURCE" <<'PY'
import json, sys
path, source = sys.argv[1], sys.argv[2]
m = json.load(open(path))
m["dependencies"]["com.gamewarden.relay-client"] = source
m["dependencies"].setdefault("com.unity.test-framework", "1.6.0")
json.dump(m, open(path, "w"), indent=2)
PY
mkdir -p "$PROJECT/Assets/Samples/Basic" "$PROJECT/Assets/Tests"
cp "$PKG/Samples~/Basic/"*.cs "$PROJECT/Assets/Samples/Basic/" # what "Import sample" does
cp "$HERE/RelayPlayModeTests.cs" "$HERE/RelayPlayModeTests.asmdef" "$PROJECT/Assets/Tests/"
echo "project: $PROJECT"
echo "package: $SOURCE"

step "1. Start the gateway with the relay on and the Basic sample's two tools"
dc down -v --remove-orphans >/dev/null 2>&1 || true
dc up -d --build gateway
for _ in $(seq 1 60); do curl -sf http://127.0.0.1:$OPS/readyz >/dev/null && break; sleep 1; done
curl -s http://127.0.0.1:$OPS/readyz | grep -q ready || fail "gateway is not ready"

step "2. Build the helpers and serve relay tickets for alice, as the game's backend would"
dc build --quiet dev
dc run --rm -T dev go build -o bin/ ./examples/studiocall ./examples/oauthclient
python3 -I - "$TICKET_PORT" >"$STATE/tickets.log" 2>&1 <<'PY' &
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

step "3. Unity runs the play mode test: the Basic sample fetches a ticket and connects"
RELAY_URL=ws://127.0.0.1:$PORT/v1/relay/connect TICKET_URL=http://127.0.0.1:$TICKET_PORT/ STATE_DIR=$STATE \
  "$UNITY" -batchmode -projectPath "$PROJECT" -runTests -testPlatform PlayMode \
  -testResults "$STATE/results.xml" -logFile "$STATE/unity.log" &
UNITY_PID=$!
for _ in $(seq 1 300); do
  curl -s http://127.0.0.1:$OPS/metrics | grep -q '^relay_connections 1$' && break
  kill -0 $UNITY_PID 2>/dev/null || { tail -40 "$STATE/unity.log"; fail "Unity exited before connecting"; }
  sleep 1
done
curl -s http://127.0.0.1:$OPS/metrics | grep '^relay_connections ' | tee /dev/stderr | grep -q ' 1$' || fail "the sample did not connect"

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
touch "$STATE/agent-done"

step "5. The test checks the game state, destroys the object, and the sample says bye"
wait $UNITY_PID || true
if grep -q "has no meta file, but it's in an immutable folder" "$STATE/unity.log"; then
  grep "has no meta file" "$STATE/unity.log" | sort -u | head
  fail "Unity ignored package files that have no .meta"
fi
grep -o 'result="[A-Za-z]*" total="[0-9]*" passed="[0-9]*" failed="[0-9]*"' "$STATE/results.xml" | head -1 | tee /dev/stderr | grep -q 'result="Passed"' \
  || { grep -A5 '<failure' "$STATE/results.xml" | head -20; fail "the play mode test failed"; }
echo "wood seen by the test: $(cat "$STATE/wood")"
OUTP=$(mcp get_wood '{}'); echo "$OUTP"; expect "$OUTP" 'client_offline'
curl -s http://127.0.0.1:$OPS/metrics | grep -E '^relay_socket_closes_total' | tee /dev/stderr | grep -q 'reason="bye"' || fail "the bye was not counted"

printf '\nPASS: the Basic sample in the Unity editor (%s) against the real gateway\n' "$(basename "$(dirname "$(dirname "$(dirname "$(dirname "$UNITY")")")")")"
