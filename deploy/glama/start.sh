#!/bin/sh
# Demo entrypoint for MCP directories such as Glama: runs the example city backend and the
# gateway on loopback inside one container, then serves MCP over stdio through gwbridge.
# DEV ONLY: dev auth, in-memory stores and a throwaway signing secret. Not for deployment.
# The ports stay off 8080, which Glama's own MCP proxy listens on in the same container.
set -eu
export GAMEWARDEN_SIGNING_SECRET="${GAMEWARDEN_SIGNING_SECRET:-demo-secret}"

BACKEND_ADDR=127.0.0.1:19090 /usr/local/bin/backend >&2 &
/usr/local/bin/gateway \
  --manifest=/etc/gamewarden/manifest.yaml \
  --backend-url=http://127.0.0.1:19090 \
  --backend-allow-private \
  --addr=127.0.0.1:18080 \
  --public-url=http://127.0.0.1:18080 \
  --ops-addr=127.0.0.1:19091 \
  --dev-auth >&2 &

i=0
until wget -q -O /dev/null http://127.0.0.1:19091/readyz 2>/dev/null; do
  i=$((i + 1))
  if [ "$i" -ge 100 ]; then echo "gateway did not become ready" >&2; exit 1; fi
  sleep 0.1
done

exec /usr/local/bin/gwbridge --url http://127.0.0.1:18080/mcp --header "X-Dev-Player: ${GAMEWARDEN_DEMO_PLAYER:-demo}"
