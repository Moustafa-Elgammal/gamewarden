#!/usr/bin/env bash
# Verifies tutorial 18 (docs/tutorials/18-run-the-studio-portal-on-kubernetes.md). Run it with
#   make k8s-portal-check
# which creates a kind cluster, runs this script in the k8s tools container, and deletes the cluster. It refuses
# to run unless the current kubectl context is the one in K8S_CONTEXT.
# It uses the namespaces gamewarden-tutorial and traefik, and refuses to start if one exists already.
set -euo pipefail

DOC=docs/tutorials/18-run-the-studio-portal-on-kubernetes.md
PORTAL_LOCAL_PORT=18443
. docs/tutorials/portal-lib.sh      # step, fail, expect, api, enroll, invite, labels
P=https://portal.localhost:18443    # must equal publicURL in examples/tutorials/k8s/portal-values.yaml
GW=http://127.0.0.1:18209           # must equal config.publicURL in examples/tutorials/k8s/values.yaml
NS=gamewarden-tutorial
BIN=.tutorial-tmp/bin
PIDS=()
CREATED=""
stop_forwards() { for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done; PIDS=(); }
cleanup() {
  code=$?
  if [ "$code" != 0 ] && [ -n "$CREATED" ]; then
    kubectl -n $NS get pods || true
    kubectl -n $NS logs -l app.kubernetes.io/name=gamewarden-portal --tail 20 || true
  fi
  stop_forwards
  if [ -n "$CREATED" ]; then
    helm uninstall portal gamewarden -n $NS >/dev/null 2>&1 || true
    helm uninstall traefik -n traefik >/dev/null 2>&1 || true
    kubectl delete namespace $NS traefik --wait=true >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP"
  exit "$code"
}
trap cleanup EXIT
forward() { # forward NAMESPACE SERVICE LOCAL:REMOTE URL : port-forward in the background and wait until URL answers
  kubectl -n "$1" port-forward "svc/$2" "$3" >/dev/null 2>&1 &
  PIDS+=($!)
  for _ in $(seq 30); do curl -s -o /dev/null "$4" && return 0; sleep 1; done
  fail "port-forward to $2 did not come up"
}
mcp() { # mcp TOOL [ARGUMENTS]: one call by mia's agent
  local arguments=${2:-}
  curl -sS "$GW/mcp" -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":${arguments:-"{}"}}}"
  echo
}

step "The tutorial names the buttons as the pages do"
labels $DOC "Create account" "I saved them" "Add game" "Connected" "Staff" "Invite" "Tools" "Activity"

step "1. A cluster that is yours to play with"
CONTEXT=$(kubectl config current-context 2>/dev/null || true)
[ "$CONTEXT" = "${K8S_CONTEXT:-kind-kind}" ] || fail "kubectl points at '${CONTEXT:-none}', not '${K8S_CONTEXT:-kind-kind}'"
for n in $NS traefik; do
  if kubectl get namespace $n >/dev/null 2>&1; then fail "the namespace $n already exists, so it is left alone"; fi
done

step "2. Build the three images and load them into the cluster"
export TAG=$(date +%s)
docker build -q --target gateway -t gamewarden:$TAG .
docker build -q --target portal -t gamewarden-portal:$TAG .
docker build -q -f examples/pet-backend-go/Dockerfile -t pet-shop:$TAG .
kind load docker-image gamewarden:$TAG gamewarden-portal:$TAG pet-shop:$TAG --name "${CONTEXT#kind-}"

step "3. The game and its gateway"
CREATED=yes
kubectl apply -f examples/tutorials/k8s/namespace.yaml
SIGNING_SECRET=$(openssl rand -hex 24)
ADMIN_SECRET=$(openssl rand -hex 24)
kubectl -n $NS create secret generic gamewarden-credentials \
  --from-literal=signing-secret="$SIGNING_SECRET" \
  --from-literal=admin-secret="$ADMIN_SECRET" \
  --from-literal=postgres-url='postgres://gamewarden:gamewarden-dev@postgres:5432/gamewarden?sslmode=disable'
kubectl apply -f examples/tutorials/k8s/data.yaml
sed "s#pet-shop:tutorial#pet-shop:$TAG#" examples/tutorials/k8s/pet-shop.yaml | kubectl apply -f -
kubectl -n $NS rollout status deploy/postgres deploy/redis deploy/pet-shop --timeout=180s
helm install gamewarden deploy/helm/gamewarden -n $NS \
  -f examples/tutorials/k8s/values.yaml \
  --set image.tag=$TAG --set config.tenant=pets --set config.backendURL=http://pet-shop:9090 \
  --set-file manifest=examples/pet-shop/manifest.yaml \
  --wait --timeout 180s

step "4. The entry to the cluster, with a certificate"
helm install traefik traefik --repo https://traefik.github.io/charts --version 43.4.0 \
  -n traefik --create-namespace -f examples/tutorials/k8s/traefik-values.yaml --wait --timeout 180s
openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=portal.localhost \
  -addext subjectAltName=DNS:portal.localhost -keyout "$TMP/portal.key" -out "$TMP/portal.crt" 2>/dev/null
kubectl -n $NS create secret tls portal-tls --cert="$TMP/portal.crt" --key="$TMP/portal.key"
export CURL_CA_BUNDLE=$TMP/portal.crt

step "5. The portal's database, its Secret and its chart"
kubectl -n $NS exec deploy/postgres -- psql -U gamewarden -c 'CREATE DATABASE portal'
SETUP_CODE=$(openssl rand -hex 24)
kubectl -n $NS create secret generic portal-credentials \
  --from-literal=postgres-url='postgres://gamewarden:gamewarden-dev@postgres:5432/portal?sslmode=disable' \
  --from-literal=portal-secret="$(openssl rand -base64 48)" \
  --from-literal=setup-code="$SETUP_CODE"
helm install portal deploy/helm/gamewarden-portal -n $NS \
  -f examples/tutorials/k8s/portal-values.yaml --set image.tag=$TAG --wait --timeout 180s
PODS=$(kubectl -n $NS get pods -l app.kubernetes.io/name=gamewarden-portal)
echo "$PODS"
[ "$(echo "$PODS" | grep -c '1/1 *Running *0 ')" = 2 ] || fail "want two portal pods that never restarted"
forward traefik traefik 18443:443 "$P/readyz"
expect "$(curl -sS "$P/readyz")" ok

step "6. Become the first admin and add the game"
enroll you join "$SETUP_CODE" 'correct horse battery'
expect "$(api you POST /api/games "{\"id\":\"pets\",\"name\":\"Pawprint Pets\",\"url\":\"http://gamewarden\",\"key_id\":\"admin-1\",\"admin_key\":\"$ADMIN_SECRET\"}")" '201 '
for _ in $(seq 20); do S=$(api you GET /api/games/pets/status); case $S in *'"state":"ok"'*) break ;; esac; sleep 1; done
expect "$S" '"state":"ok"'

step "7. Take the setup code away"
kubectl -n $NS patch secret portal-credentials --type=json -p '[{"op":"remove","path":"/data/setup-code"}]'
kubectl -n $NS rollout restart deploy/portal-gamewarden-portal
kubectl -n $NS rollout status deploy/portal-gamewarden-portal --timeout=180s
expect "$(api you GET /api/games)" '"name":"Pawprint Pets"'   # still signed in
for _ in $(seq 30); do # the old pods still answer for a few seconds
  S=$(curl -sS "$P/api/local/setup" -d "{\"code\":\"$SETUP_CODE\"}")
  case $S in *link_invalid*) break ;; esac
  sleep 1
done
expect "$S" link_invalid

step "8. An agent plays, you stop a tool, and the agent is refused"
docker compose --progress quiet -p gamewarden-t18 build --quiet dev
docker compose --progress quiet -p gamewarden-t18 run --rm -T --no-deps -e CGO_ENABLED=0 dev go build -o $BIN/ ./examples/studiocall ./examples/oauthclient
forward $NS gamewarden 18209:80 "$GW/"
TICKET=$(GAMEWARDEN_SIGNING_SECRET=$SIGNING_SECRET $BIN/studiocall --url $GW --key-id studio-1 --player mia --expect 201 POST /v1/studio/link-tickets | sed 's/.*"ticket":"\([^"]*\)".*/\1/')
ACCESS=$($BIN/oauthclient --url $GW --ticket "$TICKET" --scope operator --name "Helper of mia" | sed 's/.*"access_token":"\([^"]*\)".*/\1/')
expect "$(mcp feed_pet '{"pet":"rex","food":"kibble","amount":2}')" '"ok\":true'
expect "$(api you PUT /api/games/pets/switches '{"tool":"feed_pet","reason":"tutorial","stop":true}')" '204 '
expect "$(mcp feed_pet '{"pet":"rex","food":"kibble","amount":2}')" switched_off
expect "$(mcp get_shop)" '"ok\":true'
expect "$(api you PUT /api/games/pets/switches '{"tool":"feed_pet","stop":false}')" '204 '
expect "$(mcp feed_pet '{"pet":"rex","food":"kibble","amount":2}')" '"ok\":true'
expect "$(api you GET '/api/games/pets/read/activity?tool=feed_pet')" '"player":"mia"'

step "9. Who reaches the portal"
inside() { kubectl -n $NS exec deploy/redis -- wget -q -T 5 -O- "$1" 2>&1 || true; }
expect "$(inside http://gamewarden/.well-known/oauth-protected-resource/mcp)" '"resource"' # the same pod reaches the gateway
case "$(inside http://portal-gamewarden-portal/readyz)" in *ok*) fail "a pod reaches the portal past the network policy" ;; esac
echo "ok: another pod does not reach the portal"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$P/metrics")" = 404 ] || fail "staff's address serves the metrics"
echo "ok: no metrics on the staff's address"

step "10. Lose a pod, and restart everything"
ask() { # ask PATH NEEDLE: asks the portal until $TMP/stop exists, and writes down every wrong answer
  while [ ! -e "$TMP/stop" ]; do
    got=$(api you GET "$1" 2>&1 || true)
    case $got in *"$2"*) echo right ;; *) echo "wrong: $got" ;; esac >>"$TMP/answers"
    sleep 0.1
  done
}
ask /api/games/pets/status '"state":"ok"' &
ASK=$!
POD=$(kubectl -n $NS get pods -l app.kubernetes.io/name=gamewarden-portal -o jsonpath='{.items[0].metadata.name}')
kubectl -n $NS delete pod "$POD"
kubectl -n $NS rollout status deploy/portal-gamewarden-portal --timeout=180s
kubectl -n $NS rollout restart deploy/portal-gamewarden-portal deploy/gamewarden
kubectl -n $NS rollout status deploy/portal-gamewarden-portal --timeout=180s
kubectl -n $NS rollout status deploy/gamewarden --timeout=180s
touch "$TMP/stop"
wait $ASK
if grep wrong "$TMP/answers"; then fail "an answer got lost"; fi
echo "ok: $(grep -c right "$TMP/answers") answers in a row while every portal and gateway pod was replaced"

step "11. The way back in when no admin can sign in"
expect "$(kubectl -n $NS exec deploy/portal-gamewarden-portal -- /portal --public-url=$P --local-accounts --reset-link=you@example.com)" "$P/#/reset/"

step "12. Remove everything"
stop_forwards
helm uninstall portal gamewarden -n $NS
helm uninstall traefik -n traefik
kubectl delete namespace $NS traefik --wait=true
CREATED=""

printf '\nPASS: tutorial 18\n'
