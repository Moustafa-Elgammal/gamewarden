#!/usr/bin/env bash
# Builds a standalone macOS player of the package's Basic sample with the Mono or IL2CPP
# scripting backend, then runs it against the real gateway in Docker. Needs Docker, curl,
# python3 and a licensed Unity editor with Mac Build Support (and its IL2CPP variation for
# il2cpp), so CI cannot run it. Run from the repository root:
#
#   bash 'examples/unity-relay-client/E2E~/unity/player.sh' mono
#   bash 'examples/unity-relay-client/E2E~/unity/player.sh' il2cpp
#
# The player is a one-scene project: player/PlayerBootstrap.cs adds RelayBehaviour (the sample,
# unchanged), waits for this script to play the agent, records the wood, destroys the object so
# the sample says bye, and quits. The gateway side is the same as run.sh (the editor test).
set -euo pipefail

BACKEND=${1:?usage: player.sh mono|il2cpp}
case "$BACKEND" in mono|il2cpp) ;; *) echo "usage: player.sh mono|il2cpp" >&2; exit 2 ;; esac
HERE=$(cd "$(dirname "$0")" && pwd)
PKG=$(cd "$HERE/../.." && pwd)
UNITY=${UNITY:-$(ls -d /Applications/Unity/Hub/Editor/*/Unity.app/Contents/MacOS/Unity 2>/dev/null | sort -V | tail -1)}
[ -x "$UNITY" ] || { echo "set UNITY to the Unity editor binary" >&2; exit 2; }
WORK=${WORK:-$(mktemp -d)}
PROJECT=$WORK/RelayPlayer
APP=$WORK/builds/$BACKEND/RelayPlayer.app
STATE=$WORK/state-$BACKEND
LOG=$WORK/player-$BACKEND.log
rm -rf "$STATE"; mkdir -p "$STATE"

step() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() { case "$1" in *"$2"*) printf 'ok: found %s\n' "$2" ;; *) fail "expected to find: $2"$'\n'"got: $1" ;; esac; }

export TUTORIAL_PORT=18110 TUTORIAL_OPS_PORT=19110
PORT=$TUTORIAL_PORT OPS=$TUTORIAL_OPS_PORT TICKET_PORT=18140
dc() { docker compose --progress quiet -p gamewarden-unity-player -f docker-compose.yml -f examples/tutorials/compose.ports.yml -f examples/tutorials/compose.oauth.yml -f 'examples/unity-relay-client/E2E~/unity/compose.yml' "$@"; }
studio() { dc run --rm -T dev bin/studiocall "$@"; }
oauth() { dc run --rm -T dev bin/oauthclient "$@"; }
export -f dc studio
TICKETS_PID= PLAYER_PID=
cleanup() {
  [ -n "$PLAYER_PID" ] && kill "$PLAYER_PID" 2>/dev/null
  [ -n "$TICKETS_PID" ] && kill "$TICKETS_PID" 2>/dev/null
  dc down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

step "0. Build the $BACKEND player of the Basic sample"
if [ ! -d "$PROJECT/Assets" ]; then
  "$UNITY" -batchmode -nographics -createProject "$PROJECT" -quit -logFile "$WORK/create.log"
  python3 -I - "$PROJECT/Packages/manifest.json" "file:$PKG" <<'PY'
import json, sys
path, source = sys.argv[1], sys.argv[2]
m = json.load(open(path))
m["dependencies"]["com.gamewarden.relay-client"] = source
json.dump(m, open(path, "w"), indent=2)
PY
  mkdir -p "$PROJECT/Assets/Samples/Basic" "$PROJECT/Assets/Scripts/Editor"
  cp "$PKG/Samples~/Basic/"*.cs "$PROJECT/Assets/Samples/Basic/" # what "Import sample" does
  cp "$HERE/player/PlayerBootstrap.cs" "$PROJECT/Assets/Scripts/"
  cp "$HERE/player/Editor/BuildPlayer.cs" "$PROJECT/Assets/Scripts/Editor/"
  "$UNITY" -batchmode -nographics -projectPath "$PROJECT" -executeMethod BuildPlayerCli.MakeScene -quit -logFile "$WORK/scene.log"
fi
rm -rf "$WORK/builds/$BACKEND"
"$UNITY" -batchmode -nographics -projectPath "$PROJECT" -executeMethod BuildPlayerCli.Build \
  -backend "$BACKEND" -out "$APP" -quit -logFile "$WORK/build-$BACKEND.log" || { tail -40 "$WORK/build-$BACKEND.log"; fail "the build failed"; }
grep '\[build\]' "$WORK/build-$BACKEND.log"
if [ "$BACKEND" = il2cpp ]; then
  [ -f "$APP/Contents/Frameworks/GameAssembly.dylib" ] || fail "no GameAssembly.dylib: this is not an IL2CPP build"
else
  [ -d "$APP/Contents/Resources/Data/Managed" ] || fail "no Managed folder: this is not a Mono build"
fi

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

step "3. Launch the $BACKEND player: the sample fetches a ticket and connects"
RELAY_URL=ws://127.0.0.1:$PORT/v1/relay/connect TICKET_URL=http://127.0.0.1:$TICKET_PORT/ STATE_DIR=$STATE \
  "$APP/Contents/MacOS/RelayPlayer" -batchmode -nographics -logFile "$LOG" &
PLAYER_PID=$!
for _ in $(seq 1 120); do
  curl -s http://127.0.0.1:$OPS/metrics | grep -q '^relay_connections 1$' && break
  kill -0 $PLAYER_PID 2>/dev/null || { tail -60 "$LOG"; fail "the player exited before connecting"; }
  sleep 1
done
curl -s http://127.0.0.1:$OPS/metrics | grep '^relay_connections ' | tee /dev/stderr | grep -q ' 1$' || { tail -60 "$LOG"; fail "the player did not connect"; }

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

step "5. The player destroys the object, the sample says bye, and the player quits"
for _ in $(seq 1 60); do kill -0 $PLAYER_PID 2>/dev/null || break; sleep 1; done
kill -0 $PLAYER_PID 2>/dev/null && fail "the player did not quit within 60 s"
set +e; wait $PLAYER_PID; code=$?; set -e; PLAYER_PID=
[ "$code" = 0 ] || { tail -40 "$LOG"; fail "the player exited with $code"; }
[ "$(cat "$STATE/wood" 2>/dev/null)" = 13 ] || fail "the player saw wood $(cat "$STATE/wood" 2>/dev/null || echo missing), not 13"
echo "wood seen by the player: 13"
OUTP=$(mcp get_wood '{}'); echo "$OUTP"; expect "$OUTP" 'client_offline'
curl -s http://127.0.0.1:$OPS/metrics | grep -E '^relay_socket_closes_total' | tee /dev/stderr | grep -q 'reason="bye"' || fail "the bye was not counted"
grep -qE 'Exception' "$LOG" && { grep -E 'Exception' "$LOG" | head; fail "the player logged an exception"; }

printf '\nPASS: the Basic sample in the %s macOS player (%s) against the real gateway\n' "$BACKEND" "$(basename "$(dirname "$(dirname "$(dirname "$(dirname "$UNITY")")")")")"
