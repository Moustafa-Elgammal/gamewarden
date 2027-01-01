# Tutorial 18: Run the studio portal on Kubernetes

Verified against GameWarden v0.8.0 (see the [changelog](../../CHANGELOG.md)) on kind v0.33.0
(Kubernetes v1.37.0). About 30 minutes. The script
[`18-run-the-studio-portal-on-kubernetes.sh`](18-run-the-studio-portal-on-kubernetes.sh) does the same steps,
and plays your browser. It needs a Kubernetes cluster, so it is not part of `make guides-check`. It runs
with `make k8s-portal-check`.

[Tutorial 13](13-run-the-studio-portal.md) ran the portal with Docker Compose. Here you install it with its Helm
chart, `deploy/helm/gamewarden-portal`, next to a gateway for a new game: a made-up pet shop. You open the portal in
your browser, stop a tool, lose a pod, and see who can reach what.

The portal has a chart of its own, apart from the gateway's. Agents of players reach the gateway. The portal
holds the admin key of every game, so it belongs on a private network. One portal serves several games.

## What you need

- Docker with Compose v2, the repository
  (`git clone https://github.com/Moustafa-Elgammal/gamewarden && cd gamewarden`), and `make`.
- The port 18443.
- An authenticator app on your phone.

kind, `kubectl` and `helm` run in a container, as in [tutorial 9](09-run-it-on-kubernetes.md).

## What you are building

```mermaid
flowchart LR
  You["Your browser"] -->|https| T["Ingress controller"]
  T --> P1["portal, 2 pods"]
  P1 -->|signed with the admin key| G["gateway, 2 pods"]
  Agent["A player's agent"] --> G
  G -->|signed calls| S["pet shop"]
  P1 --> DB[("Postgres<br/>database portal")]
  G --> DB2[("Postgres<br/>database gamewarden")]
```

## 1. Start a cluster

```bash
make k8s-portal-shell
```

This creates a kind cluster called `gamewarden-t18` and opens a shell that uses it. Leaving the shell deletes the
cluster. Your own `~/.kube/config` does not change. Every command below runs in this shell.

## 2. Build the images and load them into the cluster

```bash
export TAG=$(date +%s)
docker build --target gateway -t gamewarden:$TAG .
docker build --target portal -t gamewarden-portal:$TAG .
docker build -f examples/pet-backend-go/Dockerfile -t pet-shop:$TAG .
kind load docker-image gamewarden:$TAG gamewarden-portal:$TAG pet-shop:$TAG --name gamewarden-t18
```

In your own cluster you leave this out. The charts use the published images of their version.

## 3. Install the game and its gateway

This is tutorial 9 in short, with another game:

```bash
kubectl apply -f examples/tutorials/k8s/namespace.yaml
kubectl config set-context --current --namespace=gamewarden-tutorial

SIGNING_SECRET=$(openssl rand -hex 24)
ADMIN_SECRET=$(openssl rand -hex 24)
kubectl create secret generic gamewarden-credentials \
  --from-literal=signing-secret="$SIGNING_SECRET" \
  --from-literal=admin-secret="$ADMIN_SECRET" \
  --from-literal=postgres-url='postgres://gamewarden:gamewarden-dev@postgres:5432/gamewarden?sslmode=disable'

kubectl apply -f examples/tutorials/k8s/data.yaml
sed "s#pet-shop:tutorial#pet-shop:$TAG#" examples/tutorials/k8s/pet-shop.yaml | kubectl apply -f -
kubectl rollout status deploy/postgres deploy/redis deploy/pet-shop

helm install gamewarden deploy/helm/gamewarden \
  -f examples/tutorials/k8s/values.yaml \
  --set image.tag=$TAG --set config.tenant=pets --set config.backendURL=http://pet-shop:9090 \
  --set-file manifest=examples/pet-shop/manifest.yaml \
  --wait
```

The portal needs the `admin-secret`. Without it the gateway has no endpoints for staff.

## 4. Open a way in, with https

Staff sign in, so the portal's chart accepts only an `https` address. Your cluster probably has an ingress controller
and real certificates. This one is empty, so install Traefik and make a certificate for the tutorial:

```bash
helm install traefik traefik --repo https://traefik.github.io/charts --version 43.4.0 \
  -n traefik --create-namespace -f examples/tutorials/k8s/traefik-values.yaml --wait

openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=portal.localhost \
  -addext subjectAltName=DNS:portal.localhost -keyout /tmp/portal.key -out /tmp/portal.crt
kubectl create secret tls portal-tls --cert=/tmp/portal.crt --key=/tmp/portal.key
```

## 5. Install the portal

It needs a database of its own, and a Secret with these keys:

```bash
kubectl exec deploy/postgres -- psql -U gamewarden -c 'CREATE DATABASE portal'

SETUP_CODE=$(openssl rand -hex 24)
kubectl create secret generic portal-credentials \
  --from-literal=postgres-url='postgres://gamewarden:gamewarden-dev@postgres:5432/portal?sslmode=disable' \
  --from-literal=portal-secret="$(openssl rand -base64 48)" \
  --from-literal=setup-code="$SETUP_CODE"
```

| Key | What it is for |
|---|---|
| `postgres-url` | The portal's database. Back it up |
| `portal-secret` | Encrypts the admin keys of your games. Keep a copy in your secret store |
| `setup-code` | Makes the first person an admin. You remove it in step 7 |

Read `examples/tutorials/k8s/portal-values.yaml`. These settings matter:

- `publicURL` is the address that staff type, to the letter and with the port.
- `localAccounts: true` lets people sign in with a password and an authenticator app. With an identity provider,
  set `oidc` instead, see [tutorial 17](17-connect-the-portal-to-your-studio.md).
- `allowHTTPGateways: true` is needed when the portal reaches a gateway inside the cluster, without https.
- `networkPolicy.ingressFrom` names who may reach the portal. While it is empty, every pod can.

```bash
helm install portal deploy/helm/gamewarden-portal \
  -f examples/tutorials/k8s/portal-values.yaml --set image.tag=$TAG --wait
kubectl get pods -l app.kubernetes.io/name=gamewarden-portal
```

Two pods are `1/1 Running`. Now open the way from your computer to the ingress controller:

```bash
kubectl -n traefik port-forward --address 0.0.0.0 svc/traefik 18443:443 >/dev/null &
```

The shell runs in a container, so `0.0.0.0` is that container. Only your own computer can reach it, at port 18443.

## 6. Become the first admin and add the game

```bash
echo "https://portal.localhost:18443/#/join/$SETUP_CODE"
echo "$ADMIN_SECRET"
```

1. Open the first line in your browser. It warns about the certificate, because you made it yourself. Continue.
   If your browser does not find `portal.localhost`, use Chrome or Firefox.
2. Enter your email and a password, scan the code with your authenticator app, and click **Create account**.
3. Save the recovery codes, and click **I saved them**.
4. Click **Add game** and enter:

| Field | Value |
|---|---|
| Name | `Pawprint Pets` |
| Id | `pets` |
| Gateway address | `http://gamewarden` |
| Admin key id | `admin-1` |
| Admin key | the second line from above |

The card says **Connected**. The gateway address is the name of its Service, because the portal calls it from
inside the cluster. For a gateway in another namespace, use `http://gamewarden.NAMESPACE`.

## 7. Take the setup code away

Nobody needs it any more. Remove it, and restart the portal:

```bash
kubectl patch secret portal-credentials --type=json -p '[{"op":"remove","path":"/data/setup-code"}]'
kubectl rollout restart deploy/portal-gamewarden-portal
kubectl rollout status deploy/portal-gamewarden-portal
```

You are still signed in. Other people get an invite, from **Staff** and **Invite**.

## 8. Stop a tool

Link an agent for a player called mia, and let it feed a pet:

```bash
docker compose -p gamewarden-t18 run --rm --no-deps -e CGO_ENABLED=0 dev \
  go build -o .tutorial-tmp/bin/ ./examples/studiocall ./examples/oauthclient
kubectl port-forward svc/gamewarden 18209:80 >/dev/null &
GW=http://127.0.0.1:18209

TICKET=$(GAMEWARDEN_SIGNING_SECRET=$SIGNING_SECRET .tutorial-tmp/bin/studiocall --url $GW --key-id studio-1 \
  --player mia POST /v1/studio/link-tickets | sed 's/.*"ticket":"\([^"]*\)".*/\1/')
ACCESS=$(.tutorial-tmp/bin/oauthclient --url $GW --ticket "$TICKET" --scope operator --name "Helper of mia" |
  sed 's/.*"access_token":"\([^"]*\)".*/\1/')
feed() {
  curl -s $GW/mcp -H "Authorization: Bearer $ACCESS" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"feed_pet","arguments":{"pet":"rex","food":"kibble","amount":2}}}'
}
feed
```

The answer has `"ok":true`. Open **Pawprint Pets** in the portal, go to **Tools**, and stop `feed_pet`. Run `feed` again:
the agent gets `switched_off`, whichever gateway pod answers. Start the tool again, and `feed` works. **Activity** shows
each call, and why one was refused.

## 9. See who reaches the portal

Ask from another pod, first the gateway and then the portal:

```bash
kubectl exec deploy/redis -- wget -q -T 5 -O- http://gamewarden/.well-known/oauth-protected-resource/mcp
kubectl exec deploy/redis -- wget -q -T 5 -O- http://portal-gamewarden-portal/readyz
```

The first one answers. The second one times out, because the network policy lets only the ingress controller's
namespace in. A network policy works only when the cluster's network plugin enforces it. kind's does. Run this check in
your own cluster too.

The metrics are on another port, with a Service of its own, `portal-gamewarden-portal-ops`. Nobody reaches it until you
set `networkPolicy.opsFrom`.

## 10. Lose a pod, and restart everything

```bash
POD=$(kubectl get pods -l app.kubernetes.io/name=gamewarden-portal -o jsonpath='{.items[0].metadata.name}')
kubectl delete pod "$POD"
kubectl rollout restart deploy/portal-gamewarden-portal deploy/gamewarden
```

Click around in the portal meanwhile. It keeps working, and you stay signed in: sessions, staff and games are in
Postgres, and another pod answers. A pod that stops goes on answering for `drainSeconds`, until the cluster sends it
nothing more. So an update loses no request.

## 11. Know the way back in

When no admin can sign in, somebody with access to the cluster makes a reset link. Use the email from step 6:

```bash
kubectl exec deploy/portal-gamewarden-portal -- /portal \
  --public-url=https://portal.localhost:18443 --local-accounts --reset-link=YOUR_EMAIL
```

So whoever can run commands in the portal's pod can become an admin. Limit who that is.

## 12. Clean up

```bash
exit
```

That deletes the cluster and everything in it.

## In your own cluster

- Use the published images: leave out `image` in both values files.
- Use your ingress controller, a real certificate, and a name that only your private network resolves.
- Limit the requests per client address for `/api/local/` and `/login` at the ingress.
- Use a managed Postgres, with a backup of the portal's database, and `sslmode=require` in `postgres-url`.
- Leave out `allowHTTPGateways` and give the gateways https addresses, unless your cluster encrypts its traffic. Over
  http somebody on the way could read or change what the portal shows.
- Create the Secrets with sealed-secrets or external-secrets, not with `--from-literal`.
- Give the portal an admin key of its own, as in [tutorial 17](17-connect-the-portal-to-your-studio.md), and let your
  monitoring [read its metrics](../RUNBOOK.md#watch-the-portal).

## When it does not work

| You see | Look at |
|---|---|
| `helm install` says that `publicURL` must start with `https://` | The portal does not run without https. See step 4 |
| A pod does not become ready | `kubectl logs deploy/portal-gamewarden-portal`. It lists every wrong setting at once |
| The browser shows a 404 page of Traefik | The host in `ingress.host`, and that you opened exactly that name |
| You can open the page, but every form is refused | `publicURL` must be the address in your browser, with the port |
| Gateway does not answer | The address has to work from inside the cluster, and needs `allowHTTPGateways` without https |

The runbook has [all symptoms](../RUNBOOK.md#portal-symptoms).

## What you learned

- The portal is a second Helm release, with its own database and its own Secret.
- Only the ingress controller reaches it, and it reaches each gateway by its address inside the cluster.
- Its pods keep nothing, so you can lose one, or restart all of them.
