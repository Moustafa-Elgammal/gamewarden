# Runbook

How to run, watch and fix GameWarden. Everything here matches the code in `cmd/gateway` and the
design docs. For what the endpoints accept, see [PROTOCOL.md](PROTOCOL.md); for why, see
[SECURITY-MODEL.md](SECURITY-MODEL.md).

## Moving parts

| Part | Needed for | If it is missing |
|---|---|---|
| Gateway (this binary) | everything | no tools for any agent |
| Redis (`--redis-addr`) | shared rate limits, caps, cooldowns, kill switches, relay routing, the studio replay cache, and the link code and registration limits across replicas | each replica keeps its own limits and replay cache in memory, so a captured signed studio request is accepted once per replica and each replica grants its own link code and registration budget; the relay only works within one replica |
| Postgres (`--postgres-url`) | player confirmations, OAuth clients and grants, manifest versions, audit feed, the lasting record of kill switches, daily totals of the economy, groups of players | the same stores live in memory, per process, lost on restart. Kill switches are then only as lasting as Redis |
| Game backend (`--backend-url`) | REST tools | those calls fail with `backend_unavailable`, or with `outcome_unknown` when it fails after the request |
| Game clients (relay) | tools with `backend: relay` | calls answer `client_offline` |

Run more than one replica only with both Redis and Postgres configured.

**Redis 6.2 is the oldest supported version.** CI runs the tests of everything that uses Redis against 6.2 and the newest 7.
Redis 7.0 and Valkey 8 passed the same tests. It has to be one primary, with or without replicas, and not Redis Cluster.

## Start and stop

Docker Compose (demo, dev auth, loopback only): `docker compose up --build`, stop with
`docker compose down`.

Kubernetes: `deploy/helm/gamewarden` (see [Deploy with Helm](#deploy-with-helm)).

The gateway exits on SIGINT or SIGTERM after giving running calls up to 40 seconds to finish and
to be recorded. Then it has 5 seconds for the daily totals, 10 for queued audit events and 5 for spans. The Helm chart waits for all of it
(`terminationGracePeriodSeconds`). Docker waits only 10 seconds unless you say more: `docker stop -t 70`, or
`stop_grace_period: 70s` in Compose. A healthy gateway stops as soon as its last call is done. Open
relay sockets are closed with the process; game clients must reconnect with a fresh ticket.
On start it creates its Postgres tables if they are missing (idempotent), seeds the manifest
store from `--manifest` only if no version is active, and logs `manifest` with the active
version.

## Configuration

Flags (all in `cmd/gateway/main.go`; `gateway --help` prints them):

| Flag | Default | Meaning |
|---|---|---|
| `--manifest` | required | seed manifest file (`.json`, `.yaml`, `.yml`). Used only while the store has no active version |
| `--backend-url` | required | game backend base URL |
| `--backend-allow-private` | false | let the connector call loopback and private addresses. The default refuses them, so an in-cluster backend needs this on |
| `--key-id` | `dev-1` | key id the gateway sends when it signs backend calls |
| `--addr` | `127.0.0.1:8080` | public listener. Use `0.0.0.0:8080` in a container |
| `--ops-addr` | `127.0.0.1:9090` | `/healthz`, `/readyz`, `/metrics`. Never expose it publicly. Empty disables it |
| `--postgres-max-conns` | driver default | Most Postgres connections the shared pool opens. 0 keeps the pgx default, the larger of 4 and the CPU count, or the URL's `pool_max_conns`. The effective value is logged at start (`postgres pool`) and exposed as `gamewarden_pgx_pool_max_conns` |
| `--postgres-min-conns` | 0 | Connections the pool keeps open when idle (0 keeps none) |
| `--public-url` | `http://127.0.0.1:8080` | OAuth issuer; the MCP resource is `<public-url>/mcp` |
| `--tenant` | `dev` | tenant id |
| `--dev-auth` | false | DEV ONLY. Trusts `X-Dev-Player`. Never on a reachable network |
| `--studio-key-id` | `dev-1` | studio key id (player calls, grants, confirmations, activity, relay tickets) |
| `--admin-key-id` | `admin-1` | admin key id (manifest endpoints, admin feed). Use a different secret than the studio key |
| `--studio-keys-file`, `--admin-keys-file` | none | extra keys for rotation, reloaded on SIGHUP. With `--studio-keys-only` or `--admin-keys-only` they are the only keys, and the key from the flag and environment is retired |
| `--backend-key-file` | none | `{"id","secret"}` of the key that signs calls to the backend, reloaded on SIGHUP |
| `--redis-addr` | `$GAMEWARDEN_REDIS_ADDR` | Redis address, `host:port` |
| `--redis-username`, `--redis-tls`, `--redis-tls-ca-file` | none, off, system CAs | Redis ACL user, TLS, and the CA to trust. See [Redis with a password and TLS](#redis-with-a-password-and-tls) |
| `--postgres-url` | `$GAMEWARDEN_POSTGRES_URL` | Postgres URL |
| `--startup-wait` | `30s` | how long to keep retrying Redis and Postgres at startup (connect, migration lock, migrations) before exiting, one budget for both. Each retry logs `waiting for redis` or `waiting for postgres`. Keep it under the startup probe window (60s in the chart). `0` tries each once |
| `--audit-retention` | `720h` | audit events older than this are deleted hourly. `0` keeps them forever |
| `--audit-queue`, `--audit-batch-size`, `--audit-flush-interval`, `--audit-overflow` | `0`, `500`, `200ms`, `drop` | batch audit writes (Postgres only). `--audit-queue` is the queue size in events, 0 writes each event before the call returns. See "Audit write path" below |
| `--economy-retention` | `9600h` | daily totals of the economy older than this are deleted (400 days). `0` keeps them forever. Since the version after v0.7.0 |
| `--manifest-poll` | `15s` | how often a replica picks up a manifest activated elsewhere. `0` disables |
| `--relay-ticket-ttl` | `60s` | relay ticket lifetime |
| `--register-per-hour`, `--max-clients` | `10`, `10000` | OAuth client registration limits. The rate is per client address (shared through Redis with `--redis-addr`). The cap counts live clients in the auth store, so replicas on one Postgres share it |
| `--client-grace` | `24h` | how long a new OAuth client counts against `--max-clients` without a grant. The hourly prune deletes older clients that have no active grant |
| `--client-ip-header` | none | trusted proxy header with the client address. Set it only behind a proxy that overwrites it (nginx: `proxy_set_header X-Forwarded-For $remote_addr`, not `$proxy_add_x_forwarded_for`): the first value counts. IPv6 addresses count per /64 |

Secrets are environment variables, never flags:

| Variable | Required | Effect |
|---|---|---|
| `GAMEWARDEN_SIGNING_SECRET` | yes | secret for the studio key and for backend signing |
| `GAMEWARDEN_ADMIN_SECRET` | no | turns on the manifest endpoints and the admin feed (with `--admin-keys-file`) |
| `GAMEWARDEN_RELAY_SECRET` | no | turns on the relay (ticket minting and `/v1/relay/connect`) |
| `GAMEWARDEN_POSTGRES_URL`, `GAMEWARDEN_REDIS_ADDR` | no | same as the flags |
| `GAMEWARDEN_REDIS_PASSWORD` | no | password for Redis |
| `GAMEWARDEN_OIDC_CLIENT_SECRET`, `GAMEWARDEN_OIDC_SESSION_SECRET` | with `--oidc-issuer` | the client secret registered at the identity provider, and a key of at least 32 bytes that seals the sign-in cookie. See [Sign in with your identity provider](#sign-in-with-your-identity-provider-oidc) |

Logs are JSON on stderr. Secrets, key ids with secrets, tokens and tool arguments are never
logged; audit stores a hash of arguments.

### Redis with a password and TLS

Redis holds the limits, caps and kill switches, so whoever can write to it can lift them. Give it a
password and TLS as well as a private network:

```bash
export GAMEWARDEN_REDIS_PASSWORD='<password>'
gateway ... --redis-addr=redis.internal:6379 --redis-tls --redis-tls-ca-file=/etc/redis-ca/ca.crt
```

- The certificate must be valid for the host in `--redis-addr`. Leave `--redis-tls-ca-file` out when a
  public CA signed it, as most managed services do.
- For a Redis ACL user, add `--redis-username`. The user needs every command on the keys and
  channels that start with `gamewarden:`.
- The log line `policy store` shows `tls` and whether a password is set, never the password. A wrong
  one shows as `waiting for redis` with `WRONGPASS` or `NOAUTH`, and the gateway exits after
  `--startup-wait`.
- A setting that would do nothing, such as a password without `--redis-addr`, stops the gateway at
  start. So does a password inside `--redis-addr`.
- To change the password, let Redis accept both (`ACL SETUSER <user> ><new password>`), restart the
  gateways with the new one, then remove the old one.

Helm: put `redis-password` in the `existingSecret`, and set `config.redisTLS`, `config.redisUsername`
and `config.redisCASecret` (a Secret with `ca.crt`).

## Deploy with Helm

Before players use it, go through the [go-live checklist](guides/go-live-checklist.md).

```bash
kubectl create secret generic gamewarden-credentials \
  --from-literal=signing-secret="$(openssl rand -hex 32)" \
  --from-literal=admin-secret="$(openssl rand -hex 32)" \
  --from-literal=relay-secret="$(openssl rand -hex 32)" \
  --from-literal=postgres-url='postgres://user:pass@host:5432/gamewarden?sslmode=require'
helm install gamewarden deploy/helm/gamewarden \
  --set existingSecret=gamewarden-credentials \
  --set-file manifest=examples/city/manifest.yaml \
  --set config.publicURL=https://gamewarden.example.com \
  --set config.backendURL=http://game-backend.games.svc:8080 \
  --set config.backendAllowPrivate=true \
  --set config.redisAddr=redis-master.cache.svc:6379
```

The seed manifest is written to a ConfigMap as `manifest.yaml`. The gateway reads the format from
the file name, so for a JSON manifest also pass `--set manifestFile=manifest.json`.

The chart never takes secrets inline. Probes use the ops port (`/healthz` for liveness and
startup, `/readyz` for readiness). The ops port is on a separate `-ops` Service for scraping and
is not on the public Service or the Ingress. Turn on `serviceMonitor.enabled`,
`networkPolicy.enabled` and `autoscaling.enabled` as needed; see `values.yaml`.

Check the chart without installing it, no host tools needed:

```bash
make helm-check      # helm lint and helm template for the default and the all-options values
make deploy-check    # helm-check plus promtool on the alert rules and a parse of the dashboard
make golive-check VALUES=my-values.yaml   # your values file against the go-live checklist
```

The dashboard is `deploy/grafana/gamewarden.json` (import it in Grafana) and the alert rules are
`deploy/prometheus/alerts.yaml`.

## Health and readiness

On the ops port:

- `GET /healthz` is 200 while the process serves.
- `GET /readyz` is 200 only when every configured dependency answers within 2 seconds, else 503
  with `{"status":"unready","failing":[{"check":"redis","error":"..."}]}`. Checks: `redis` and
  `postgres` when configured, and `manifest` (an active manifest is loaded).
- `GET /metrics` is Prometheus text.

| Metric | Labels | Meaning |
|---|---|---|
| `gateway_calls_total` | `tool`, `outcome` | calls; `outcome` is `ok` or the denial code. Codes that a game client makes up count as `client_error` |
| `gateway_call_duration_seconds` | `tool` | histogram of whole-call latency |
| `relay_connections` | none | sockets held by this replica |
| `relay_calls_total` | `result` | `ok`, `denied`, `offline`, `busy`, `error` |
| `relay_busy_total` | none | calls refused because a player's socket was at its in-flight limit |
| `relay_socket_closes_total` | `reason` | `bye`, `flood`, `malformed`, `unsupported`, `ping`, `replaced`, `disconnected` |
| `gamewarden_game_cap_used_ratio` | `tool`, `kind` | how much of a limit for the whole game is used today, from 0 to 1. `kind` is `calls` or `amount`. Each replica shows what it saw at its last call, so use `max by (tool, kind)`. Only tools with such a limit have it |
| `gamewarden_economy_dropped_total` | none | calls that are missing in the daily totals for good. A database that is down for a while does not count here, see [daily totals](#daily-totals). No limit depends on them |
| `http_requests_total` | `route`, `code` | public listener requests by route pattern |
| `gamewarden_build_info` | `version` | always 1 |

"Failure" outcomes mean infrastructure trouble, not a refused player: `backend_unavailable`,
`outcome_unknown` (the call was cut off or answered with 5xx, and may or may not have happened), `policy_unavailable`
and `confirmation_unavailable`. Everything else that is not `ok` is a normal denial (rate limit,
cap, cooldown, validation, scope, kill switch).

## Connection pools and runtime metrics

`/metrics` also carries the numbers that explain slow or leaking behavior from the inside. They are read at scrape time, so a value is never older than the scrape.

| Metric | Meaning |
|---|---|
| `gamewarden_pgx_pool_acquired_conns`, `_idle_conns`, `_total_conns`, `_max_conns` | Postgres pool: in use, idle, open, and the cap |
| `gamewarden_pgx_pool_acquire_total`, `_empty_acquire_total`, `_canceled_acquire_total` | acquires, those that had to wait, those abandoned |
| `gamewarden_pgx_pool_acquire_duration_seconds_total` | time spent acquiring; its rate is seconds of waiting per second |
| `gamewarden_redis_pool_total_conns`, `_idle_conns`, `_hits_total`, `_misses_total`, `_timeouts_total` | Redis pool; rising timeouts mean it is too small |
| `go_goroutines`, `go_memstats_heap_alloc_bytes`, `go_memstats_heap_inuse_bytes`, `go_memstats_sys_bytes` | Go runtime memory and goroutines |
| `go_gc_cycles_total`, `go_gc_pause_seconds_total` | garbage collection |
| `process_open_fds` | open file descriptors (Linux) |

The Postgres pool opens connections as concurrency needs them, up to its cap, and keeps them. So
the number of Postgres connections climbs under the first minutes of load and then stays level.
That is a pool filling up, not a leak. A leak looks like `gamewarden_pgx_pool_total_conns` above
`gamewarden_pgx_pool_max_conns`, which cannot happen, or connections from the database's side
(`pg_stat_activity`) that keep rising past the sum of all replicas' caps.

## Tracing

Tracing is off by default and costs nothing then: the gateway runs the no-op tracer and reads
or sends no `traceparent`. Turn it on with OpenTelemetry's own variables:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318   # turns it on; OTLP over HTTP, port 4318
OTEL_SERVICE_NAME=gamewarden                              # optional, gamewarden is the default
OTEL_TRACES_SAMPLER=traceidratio                          # see sampling below
OTEL_TRACES_SAMPLER_ARG=0.05
```

`--otel` also turns it on (default endpoint `http://localhost:4318`). `OTEL_SDK_DISABLED=true`
or `OTEL_TRACES_EXPORTER=none` keep it off whatever else is set. Exporter headers, TLS and
timeouts come from the standard `OTEL_EXPORTER_OTLP_*` variables. Helm: set `otel.endpoint` and
the other `otel` values. The gateway flushes spans for up to 5 seconds at shutdown. An export
failure is logged as `otel export` and never fails a call.

What you see per tool call: a server span (`POST /mcp`, or the dev API route), a
`gamewarden.call` span, one child per stage (`gamewarden.admit`, `validate`, `confirm`,
`reserve`, `backend`, `settle`, `audit`), and under the backend span a client span for the signed
HTTP request (`POST`, `GET`, ...) or a `gamewarden.relay` span. Expected denials carry
`gamewarden.denied=true` and `gamewarden.code` and are not span errors. Error status means
infrastructure trouble: `backend_unavailable`, `outcome_unknown`, `policy_unavailable`,
`confirmation_unavailable`. Each of those maps to a "Failure" outcome above.

**Confirmations.** A tool with `confirm: true` takes three requests, each its own trace: the
call that asks (`confirmation_required`), the player's approval or denial, and the agent's
retried call. Span links join them. The approve and deny routes (dev API and studio-signed) have
a `gamewarden.confirm.approve` or `gamewarden.confirm.deny` span with `gamewarden.outcome` (`ok`,
`not_found`, `wrong_state`, `error`) and a link to the asking `gamewarden.call`. The retried
call's `gamewarden.confirm` span links to the asking call and to the decision; each link carries
`gamewarden.link=ask` or `decision`. In Jaeger, open the retried call and follow its references.
To keep the links the confirmation store holds two `traceparent` values (Postgres columns
`ask_trace` and `decision_trace`), set only when the span was recorded and never returned by the
confirmation APIs. A sampled-out ask leaves nothing to link to.

**In spans:** tool name (`(unknown)` for a name not in the manifest), tier, tenant, player id (the
audit log stores it too), outcome and result code, `gamewarden.args_sha256` (the audit hash, so
a trace can be matched with its audit event), HTTP method, route pattern, the manifest URL
template and status code. **Never in spans:** arguments, results, backend bodies, result
messages, Go error text, request paths and queries, headers, tokens, tickets, signatures,
idempotency keys, confirmation ids or secrets. Treat traces as personal data anyway: the player
id is in them, so give the tracing backend the same retention and access rules as the audit log.

**Joining traces.** Agents are untrusted, so by default an incoming W3C `traceparent` on `/mcp`
or the dev API does not become the parent. Each request starts a new trace with the gateway's own
trace id, and its server span carries a link to the caller's span, so a tracing backend can still
connect the two. With `--otel-trust-traceparent` (or `GAMEWARDEN_OTEL_TRUST_TRACEPARENT=true`) the
incoming `traceparent` is the parent instead, so an agent host that traces sees the gateway inside
its own trace. Turn it on only when every caller is trusted, for example an agent host you run in
front of the gateway. `tracestate` and `baggage` are always dropped. Calls to your backend carry `traceparent` (only that header); the request
signature does not cover it and verifies as before, so a backend that traces can continue the
trace. Relay calls do not send trace context to the game client.

**Sampling.** The SDK default, `parentbased_always_on`, records every call. In production use
`traceidratio` (or `parentbased_traceidratio`) with a small ratio, 0.01 to 0.1. By default the
gateway picks its own trace ids, so the caller can neither set the sampled flag nor choose a trace
id that falls inside the ratio. With `--otel-trust-traceparent` the caller does both: only trust
callers you run. Spans are
batched and exported off the call path, and a full export queue drops spans, not calls.

To try it locally with Jaeger, see `examples/tracing/README.md`.

## Pilot rollout: coach first

Start a pilot read only, then raise the cap when it has been quiet. [Your first pilot](guides/first-pilot.md)
has the whole plan: the checks before it, the daily look and how to stop.

1. Run with `--max-scope=coach` (or `GAMEWARDEN_MAX_SCOPE=coach`; Helm: `config.maxScope: coach`).
   Every agent is read only, whatever the player chose or an older grant says. The consent page
   offers only Coach, a client that asks for `scope=operator` is refused with `invalid_scope`,
   tokens and refreshes report `coach`, and action tools are not listed. A call that names one
   anyway is `scope_insufficient`.
2. Watch the activity feed and `gateway_calls_total` for a few days. Read tools should show up
   as `ok`, and there should be no `scope_insufficient` you did not expect.
3. Move to operator by restarting with `--max-scope=operator` (the default). Stored operator
   grants are back in force as they were: the cap never rewrites a grant a player made earlier.
   Players who linked while the cap was coach hold coach grants and need to link again to give
   operator.

The cap applies to every front door, including `--dev-auth`.

## Request limits

Request bodies are capped at the front door: 1 MiB by default (`--max-body`), 64 KiB for the OAuth
endpoints and the studio API, and the manifest upload keeps its own 1 MiB. An oversized body gets
`413 {"error":"too_large"}` before any handler reads it. The server also closes keep-alive
connections after 120 seconds idle.

Nobody knows yet who sends a request while it comes in, so little of it is kept: headers can have 32 KiB
(`431` above that), and only eight bodies above 64 KiB are taken in at a time. The next one waits up to 5
seconds, then gets `503 {"error":"temporarily_unavailable"}`. Manifest uploads have four places of their
own. Normal calls are far below 64 KiB and never wait.

## Studio portal

The portal (`cmd/portal`) is a separate service with its own Postgres database. The gateways do not need
it: when it is down, players notice nothing and only staff lose their pages.
[Tutorial 13](tutorials/13-run-the-studio-portal.md) shows it with a demo, and
[the flags](reference/flags.md) are listed with the gateway's.

### Install the portal

[Tutorial 18](tutorials/18-run-the-studio-portal-on-kubernetes.md) does this on a local cluster, with an ingress controller.

It holds the admin key of every game. Put it on a private network, behind TLS, with a rate limit per client
address on the proxy for `/api/local/` and `/login`.

```bash
kubectl create secret generic gamewarden-portal \
  --from-literal=postgres-url='postgres://user:pass@host:5432/portal?sslmode=require' \
  --from-literal=portal-secret="$(openssl rand -base64 48)" \
  --from-literal=oidc-client-secret='from your identity provider' \
  --from-literal=setup-code="$(openssl rand -hex 24)"
helm install portal deploy/helm/gamewarden-portal \
  --set existingSecret=gamewarden-portal \
  --set publicURL=https://portal.internal.example.com \
  --set oidc.issuer=https://login.example.com --set oidc.clientId=gamewarden-portal
```

Register `https://portal.internal.example.com/login/callback` as the redirect address at the identity
provider. Without one, set `localAccounts=true` and leave out `oidc` and its secret. Also set
`networkPolicy.ingressFrom`: while it is empty, every pod in the cluster can reach the portal.

The first admin opens `https://portal.internal.example.com/#/join/SETUP_CODE`. Then remove
`setup-code` from the Secret and restart. Each game needs its gateway's address and an admin key, which the
gateway gets from `GAMEWARDEN_ADMIN_SECRET` or `--admin-keys-file`. Give the portal a key id of its own, so
that you can replace its key alone.

### Watch the portal

The portal serves `/metrics`, `/healthz` and `/readyz` on a port of its own, `--ops-addr`, by default
`127.0.0.1:9091`. The address that staff open answers `/metrics` with 404. The metrics have no names of games,
people or players, but keep the port private anyway. An empty `--ops-addr` turns it off.

With Helm the port is `ops.port`, with a Service of its own that the Ingress never uses. Nobody can reach it until
you say who may:

```bash
helm upgrade portal deploy/helm/gamewarden-portal --reuse-values \
  --set serviceMonitor.enabled=true \
  --set 'networkPolicy.opsFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=monitoring'
```

`deploy/prometheus/alerts.yaml` has the alerts, in the group `gamewarden-portal`. The scrape job needs
`gamewarden-portal` in its name. The ServiceMonitor does that by itself when the release has its usual names.

| Alert | What to do |
|---|---|
| `GamewardenPortalDown` | Check the pod and its database. Players notice nothing. To stop a tool meanwhile, see [kill switches](#kill-switches-and-revoking-access) |
| `GamewardenPortalReplicasNotReady` | `/readyz` fails: the portal cannot reach its database, or the pod does not start |
| `GamewardenPortalPostgresPoolSaturated` | Every connection to the portal's database is in use. Look for slow queries there. To allow more, add `pool_max_conns=20` to the options of the database address |
| `GamewardenPortalGoroutinesGrowing` | A leak, or a database or gateway that does not answer. Check those, then restart the replica |
| `GamewardenPortalSignInFailures` | More than 20 failed sign-ins in 10 minutes. Look at the addresses in the proxy's log, and limit them there. An account locks by itself after 5 wrong tries |
| `GamewardenPortalSignInUnavailable` | The identity provider or the database does not answer, or the client secret is wrong or has expired. The log line `sign-in start`, `sign-in refused` or `portal store` has the reason |
| `GamewardenPortalGatewayUnreachable` | The log line `gateway call` or `gateway check` names the game. Check its address and admin key |
| `GamewardenPortalStaffLogFailing` | Actions happened that the **Log** page does not have. The process log has each one as `staff action not stored in the log`. Check the database |
| `GamewardenPortalSecretUnreadable` | See [when a stored value does not open](#when-a-stored-value-does-not-open). The number is counted at the start and then once an hour, so the alert can outlast the repair by an hour |

### Back up the portal

Back up its database **and** `portal-secret`, in different places. The database alone gives nobody the
admin keys. When the secret is lost, staff and their roles stay, but every game's admin key must be entered
again, and everybody with a password needs a reset link:
[the steps](#when-a-stored-value-does-not-open). To change the secret on purpose, see
[replace the portal's secret](#replace-the-portals-secret).

A backup also brings back the people, sessions and links of its time, somebody you blocked since then
included. After restoring one, and before you start the portal, end every session and link:

```sql
DELETE FROM portal_sessions; DELETE FROM portal_invites; DELETE FROM portal_resets;
```

Then block again whoever left since the backup.

### Replace the portal's secret

`portal-secret` encrypts the games' admin keys and the authenticator secrets of local accounts. You can
replace it while the portal runs. Nobody is signed out, and nobody has to enter anything again.

**After a leak, this is not enough.** Whoever had the secret and a copy of the database has the keys
themselves. Replace the secret, and then also:

1. Rotate the admin key of every game at its gateway, and enter the new one in the portal.
2. Reset the password and app of everybody with a local account.

Make a new secret with `openssl rand -base64 48`, and take a backup of the database. Secrets go into the
Kubernetes Secret or an environment file, never on a command line.

Each step is a complete rollout. Wait until the last old pod is gone before you start the next one.

| Step | `portal-secret` | `portal-second-secret` | To go back |
|---|---|---|---|
| 0. All replicas run a version with this feature | old | | |
| 1. Every replica learns the new secret | old | new | Remove the second |
| 2. The new one comes first | new | old | Go to step 1 |
| 3. Run `portal --reseal` until it exits with 0 | new | old | Swap the two, roll out, and run `--reseal` again |
| 4. Remove the old one | new | | Add the old one as the second |

Outside Kubernetes the two are `GAMEWARDEN_PORTAL_SECRET` and `GAMEWARDEN_PORTAL_SECOND_SECRET`. For step 1:

```bash
kubectl edit secret gamewarden-portal          # add portal-second-secret, in base64
kubectl rollout restart deploy/portal-gamewarden-portal
kubectl rollout status deploy/portal-gamewarden-portal
```

For step 3, inside a replica that has both secrets:

```bash
kubectl exec deploy/portal-gamewarden-portal -- /portal --reseal
```

It prints how many values it encrypted again, and it writes a line to the staff log. You can run it as often
as you like.

- **Is it done?** The metric `portal_sealed_values{state="old"}` is 0 on every replica, at most an hour later.
- **Interrupted?** Repeat the step. At every point each value opens with one of the two secrets.
- **`unreadable:` and nothing changed.** Is the second secret right? If it is, see
  [when a stored value does not open](#when-a-stored-value-does-not-open).
- **Step 3 follows step 2 at once.** The database remembers which secret may store, from the first `--reseal` on.
  In a later replacement, the portal goes on storing with the old secret after step 2, until `--reseal` has run.
  Everything works meanwhile, but the replacement has not happened yet.
- **"This portal's secret is not the one its database uses" on a page.** Nothing was stored. During step 3 it can
  happen for a moment, so try again. If it stays, that replica does not have the secret in use, neither as the first
  nor as the second. Finish the rollout of step 1 and 2. If nobody replaced the secret, see
  [when a stored value does not open](#when-a-stored-value-does-not-open). Reading and signing in go on for
  everything that the replica can open.
- **Before step 4**, wait half an hour after step 2 was finished. A person who began to set up an account before
  then can still finish it.
- **Do not skip step 0.** An older version cannot read what `--reseal` stores, and nothing stops it from storing
  with the old secret.
- **Keep the old secret** as long as you keep backups of the database from before step 3. To restore such a backup,
  start the portal with the old secret as the second, and run `--reseal`.

### When a stored value does not open

`portal --reseal` lists such values as `unreadable:` and changes nothing. Before you go on, make sure that the
command has the secrets of the running portal. Run it inside a replica, as in step 3 above.

**The secret is wrong here, or was changed without the steps.** You still have the old one. Add it as
`portal-second-secret`, roll out, and run `--reseal`. All is as before.

**One value is damaged.** The others open. You do not need another secret for this:

1. For `game ID`: open **Games**, **Edit**, and enter the admin key again.
2. For `staff ID`: make a reset link under **Staff**, and wait until the person has used it. The page shows the id
   next to the name.
3. Run `--reseal` again. It lists nothing more.

This also works in the middle of a replacement. For somebody who is blocked and will not come back, delete the row:
`DELETE FROM portal_credentials WHERE staff_id = 'ID';`.

**The secret is lost for good.** Staff, roles and drafts stay. Every admin key has to be entered again, and
everybody with a password needs a reset link:

1. Take a backup of the database. Make a new secret, set it as `portal-secret`, remove `portal-second-secret`, and
   roll out.
2. Run `--reseal` in a replica. It lists every value that does not open and says how many there are, for example 7.
   When it warns that not one value opens, or that the portal uses another key, that is right only if the secret is
   really gone.
3. Run it again with that number: `--reseal --accept-unreadable=7`. Nothing is deleted. From now on the database
   takes only what the new secret encrypts. Without this step the portal can store no key and no account.
4. If everybody signs in with a password, nobody can sign in now. Make a link for the first admin:
   `kubectl exec deploy/portal-gamewarden-portal -- /portal --public-url=... --local-accounts --reset-link=EMAIL`.
5. The admin enters each game's key again under **Games**, **Edit**, and makes reset links for the others.
6. Run `--reseal` without the number. When it exits with 0, all is repaired.

If the lost secret is found, add it as `portal-second-secret`, roll out, and run `--reseal`. It opens everything that
nobody entered again.

**`--accept-unreadable` by mistake.** Somebody ran it with a wrong secret, and the replicas can store nothing any more.
Reading and signing in go on, and no value was lost. Run `--reseal` with the secret of the replicas as
`GAMEWARDEN_PORTAL_SECRET` and the wrong one as `GAMEWARDEN_PORTAL_SECOND_SECRET`. The **Log** page has both runs with
the ids of the keys. The log of each replica says which key it has and which one is in use, at the start and then
once an hour.

### People who leave

- Block the person under **Staff**. They are signed out at once, and their open links stop working.
- Removing the account at the identity provider is not enough on its own. An open session goes on for up
  to 12 hours, or an hour without use.

### Portal symptoms

| Symptom | Likely cause | Action |
|---|---|---|
| It does not start: `configuration:` | A setting is missing or wrong | The log lists every problem at once |
| `/readyz` answers 503 | Postgres is not reachable | Check the database. The portal recovers by itself |
| "Gateway refuses the admin key" on a game | The gateway's admin key was rotated | **Games**, **Edit**, enter the current key |
| "Gateway does not answer" | Address, network policy, or the gateway is down | Check from the portal's network. Agents are not affected by the portal's view |
| "not like a gateway with manifest uploads on" | The address is another service, or the gateway has no admin key | Check the address, and set the gateway's admin key |
| "Another version went live meanwhile" on publishing | Somebody published or rolled back after the draft was compared | Compare again, then publish |
| Everybody sees "The portal cannot reach its database" | Postgres is down or full | As above. Use the signed API below in an incident |
| "The portal is busy" on the sign-in page | A flood of password sign-ins | Rate limit the address at the proxy. People who are signed in are not affected |
| "The portal is busy" elsewhere | Many large tool lists or drafts at once | Try again. Stopping a tool, small pages and rollbacks do not wait for this |
| "That was too much at once" | One person made over 600 reads or 120 changes in a minute, often a script with their session | It ends after a minute. Others are not affected |
| "The gateway gave no clear answer, so this may have happened" | The connection broke or the gateway failed during a change | Reload the page and look. The **Log** page has the change with the same note |
| A part of a page "cannot be shown" | The address is not a gateway, or one with another version | Check the address and the gateway's version |
| The only admin is locked out or lost their phone | | `kubectl exec deploy/portal-gamewarden-portal -- /portal --public-url=... --local-accounts --reset-link=EMAIL` |
| `the authenticator secret does not open` in the log | `portal-secret` was changed without [the steps](#replace-the-portals-secret) | Add the old secret as `portal-second-secret`. If it is lost, see [when a stored value does not open](#when-a-stored-value-does-not-open) |
| "This portal's secret is not the one its database uses" | A replacement is not finished, the secret was changed without the steps, or `--reseal` ran with another secret | [Finish the replacement](#replace-the-portals-secret), or see [when a stored value does not open](#when-a-stored-value-does-not-open) |
| `open with no secret this portal has` in the log | Values from a secret that is gone, or damaged ones | See [when a stored value does not open](#when-a-stored-value-does-not-open) |

**The portal is down and a tool must stop now.** Call the gateway directly, see
[kill switches](#kill-switches-and-revoking-access).

**What did staff do?** The **Log** page, or the process log: every action is a line `staff action` with the
person's id. The gateway's audit names the person too for everything that reaches a game: stops,
publishing, rollbacks and agents that were cut off. Drafts, staff and roles are only in the portal's log.

### Portal load

`scripts/portal-load.sh` runs 50 people who read the pages at 100 requests a second, and then again while 20
clients flood the password sign-in. One portal, one gateway and Postgres in Docker Compose on a laptop with 8
processors:

| | Slowest page, p95 | Portal memory | Failed |
|---|---|---|---|
| Reading | 6 ms | 16 MiB | 0 of 2,500 |
| Reading during the flood, 27 sign-ins a second | 5 ms | 16 MiB | 0 of 2,500 |

The flood takes half of the processors and no more. A studio's staff need far less than this: a page asks for
news every 30 seconds.

## Symptoms and actions

| Symptom or alert | Likely cause | Do this |
|---|---|---|
| `GamewardenPolicyStoreDown`, many `policy_unavailable` | Redis down or unreachable | Restore Redis. Calls fail closed meanwhile and nothing is lost. Limits and cooldowns live in Redis, so a Redis that lost its data starts everyone with fresh budgets. Kill switches come back from Postgres |
| `confirmation_unavailable` | Postgres down, for tools with `confirm: true` | Restore Postgres. Those calls are refused with "nothing was changed"; other tools still work |
| `GamewardenBackendUnavailable`, `backend_unavailable` | backend down, or the URL is private and `--backend-allow-private` is off | Check the backend. Nothing was sent, so reservations are released, no cooldown starts, and players can retry |
| `outcome_unknown` | the backend answered 5xx or was slow (10 s connector timeout), the connection broke, or the caller cancelled mid-call | Check the backend for whether the action happened before telling the player to retry. Audit shows the event. The daily cap is kept, the approval is used and the cooldown starts, so after a backend that failed for a while players may have to wait or approve again |
| `GamewardenHighLatencyP99` | slow backend or saturated replica | Compare `gateway_call_duration_seconds` by tool; scale replicas if CPU is high |
| `GamewardenReplicasNotReady` | `/readyz` failing | `curl :9090/readyz` on the pod: the `failing` list names the check |
| `GamewardenRelayOfflineSpike`, `client_offline` | clients not connected, tickets not minted, wrong relay secret | See [Relay troubleshooting](#relay-troubleshooting) |
| 401 `invalid_client` on studio calls | wrong key or secret, clock skew over 5 minutes, replayed idempotency key | Fix the signing side; each request needs a fresh `Idempotency-Key` |
| 413 `too_large` on a manifest upload | body over 1 MiB | Trim the manifest |
| 422 on a YAML manifest: over 256 KiB, "too many values", "nested too deeply" or "the aliases make this document larger" | the [limits on YAML](MANIFEST.md#size-limits) | Send it as JSON, or write out fewer aliases |
| 431 | headers over 32 KiB | Look for a client or proxy that adds large headers or cookies |
| 503 "not accepting new client registrations" on `POST /register` | `--max-clients` live clients in the auth store: clients with an active grant plus clients younger than `--client-grace` | Look for a registration burst (by address in the access log; `--register-per-hour` bounds each address). Clients that never link free their slot after `--client-grace` and the next hourly prune (`pruned auth store` log line). Raise `--max-clients` if real players fill it. With Postgres, count live clients with the query under "Backup and retention" |
| 503 "try again later" on `POST /register` | the auth store failed (Postgres down, or the registration lock waited over 5 seconds) | The log line `register client` has the error. Restore Postgres; registration fails closed meanwhile |
| An alert on `gamewarden_game_cap_used_ratio`: a limit for the whole game is used by 80 percent, or used up | many players use the tool, somebody uses many accounts, or the limit is too low | See [limits for the whole game](#limits-for-the-whole-game) |
| `gamewarden_economy_dropped_total` rising | calls are missing in the daily totals for good | Look for the reason in the log. Calls go on and no limit is affected. The totals of that day stay too low |
| `policy_unavailable` only for tools with `caps_by_group` | the gateway cannot read the groups of players | `/readyz` and the log say why: no `--postgres-url`, or Postgres is down. `/readyz` stays 200, because every other tool works. Set or restore Postgres |
| `rate_limited` rising | an agent is looping, or limits are too tight | Look at the activity feed for the player; consider a kill switch for the tool |
| `GamewardenPostgresPoolSaturated`, slow audit or confirmation writes | every pooled Postgres connection is in use and callers wait | Look at the "Postgres pool" panels: `acquired` at the cap and a rising wait rate. Raise `--postgres-max-conns` (stay under the database's `max_connections`, counting every replica), look for slow queries in Postgres, or add a replica. Connections that level off at the cap are normal, not a leak |
| `GamewardenGoroutinesGrowing` | a leak, or a dependency that stopped answering so work piles up | Check `relay_connections` and backend latency first. A steady climb with flat traffic is a leak: restart the replica and keep the heap and goroutine panels for the bug report |

## Sign in with your identity provider (OIDC)

By default a player proves who they are at the consent page with a link code from the studio's
backend. If the studio already runs an OIDC identity provider (IdP), the consent page can offer a
second way: **Sign in with your game account**. It is off until `--oidc-issuer` is set. The design
and its checks are in [design/oidc-consent.md](design/oidc-consent.md).

1. At the IdP, register a confidential client (or a public client, see below). The redirect URI is the gateway's public URL plus
   `/authorize/oidc/callback`, for example `https://gw.example.com/authorize/oidc/callback`, and it
   must match `--public-url` exactly.
2. Pick the claim that carries the player id your game uses. It must never change for a person
   and must match the id the game backend knows: use `sub` or a custom claim, not an email address
   or a display name. Set it with `--oidc-player-claim` (default `sub`).
3. Start the gateway with the issuer and client id, and the secrets in the environment:

   ```bash
   export GAMEWARDEN_OIDC_CLIENT_SECRET='<client secret from the IdP>'
   export GAMEWARDEN_OIDC_SESSION_SECRET="$(openssl rand -base64 48)"
   gateway ... --public-url=https://gw.example.com \
     --oidc-issuer=https://login.example.com --oidc-client-id=gamewarden
   ```

   Helm: set `oidc.issuer`, `oidc.clientId`, `oidc.playerClaim`, and put `oidc-client-secret` and
   `oidc-session-secret` in the `existingSecret`.

   **Public client.** If your IdP's client is registered without a secret (PKCE only), add
   `--oidc-public-client` (Helm: `oidc.publicClient: true`) and do not set
   `GAMEWARDEN_OIDC_CLIENT_SECRET`. The gateway refuses to start if both are present, so a leftover
   secret is not ignored silently. The gateway always uses PKCE with S256 either way; a secret adds
   client authentication on the token request. Prefer a confidential client when the IdP offers one,
   because the gateway is a server that can keep a secret.
4. Check the log for `oidc sign-in enabled` (it names the issuer, claim and callback, never a
   secret), then open the consent page. The sign-in button is there.

What to know:

- **The gateway checks at start.** It refuses to run if a secret is missing or the session secret
  is under 32 bytes, if the algorithm list is unsafe (`none` and the HS family are refused), if the
  IdP cannot be reached, or if its discovery document names a different issuer. A wrong issuer shows
  up at deploy time, not when a player clicks. OIDC flags without `--oidc-issuer`, and
  `--oidc-issuer` with `--dev-auth`, are also start errors.
- **Algorithms.** `--oidc-algs` defaults to `RS256,ES256`. Keys rotate at the IdP without a
  restart.
- **Every replica uses the same `GAMEWARDEN_OIDC_SESSION_SECRET`.** The sign-in state lives in a
  sealed cookie, so the callback may land on any replica. Changing the secret only fails sign-ins
  that are in progress; those players start again. Nobody is signed out.
- **A failed sign-in never grants anything.** The agent sees `access_denied` and nothing more.
  The reason (bad signature, wrong audience, missing player claim) is in the gateway log.
- **`--max-scope coach` still applies.** Players who sign in through the IdP can grant coach only.
- **Local testing** with an IdP on `http://127.0.0.1`: add `--oidc-allow-insecure-http`. Never in
  production.

### Back-channel logout: cut agents off when the IdP session ends

With back-channel logout on, ending a player's session at the IdP (the player logs out, an admin
signs them out, or the account is disabled and the IdP ends its sessions) revokes the agents the
player linked through **Sign in with your game account**. Agents linked with a link code are not
affected; revoke those with `DELETE /v1/studio/grants`. Design and validation rules:
[design/oidc-consent.md](design/oidc-consent.md#logout-and-revocation).

1. Start the gateway with `--oidc-backchannel-logout` next to `--oidc-issuer` (Helm:
   `oidc.backchannelLogout: true`). The log line `oidc back-channel logout enabled` shows the URI
   and `replay_cache`: `shared` with `--redis-addr`, otherwise per process. Run several replicas
   with Redis, so a logout token is accepted once in total.
2. At the IdP, set the client's back-channel logout URI to the gateway's public URL plus
   `/authorize/oidc/backchannel-logout`, for example
   `https://gw.example.com/authorize/oidc/backchannel-logout`. Turn on "session required" (`sid` in
   the logout token and the ID token) if the IdP offers it. The IdP must be able to reach that URL
   from its own network.
3. Check: sign in once through the consent page, end that session at the IdP, and look for
   `oidc back-channel logout` in the gateway log with `grants_revoked`. The agent's next MCP request
   gets 401.

What the gateway does with a logout token:

- **Which grants.** Every OIDC grant of the token's `sub`, whatever session made it; with only a
  `sid`, the grants made in that session. The gateway records `iss`, `sub` and `sid` at sign-in, so
  this works whatever `--oidc-player-claim` is. The identity is recorded whether or not the flag is
  on, so turning it on later covers earlier OIDC grants too. Grants made by a gateway version older
  than this feature have no recorded identity and are not revoked by a logout.
- **Answers.** `200` when the token is valid (also if nothing matched), `400 invalid_request` for a
  bad, old or replayed token, `400 temporarily_unavailable` when Redis or the store failed (nothing
  was revoked: check the log, and revoke with the studio API if needed), `429` after 20 refused tokens
  a minute from one address. Every answer is `Cache-Control: no-store`.
- **Clocks.** A token more than 5 minutes old (`iat`, plus 1 minute of skew) is refused. Keep the
  gateway's and the IdP's clocks in sync.
- **The IdP does not send a logout when a session just times out.** Grants then stay until the next
  logout of that account (which revokes all its OIDC grants) or a revoke through the studio API.

**Keycloak.** In the client's settings set *Backchannel logout URL* and keep *Backchannel logout
session required* on; turn *Front channel logout* off, and check it, because nothing else warns
you. With it on, Keycloak 26 ended the session (admin and player logout alike) but posted no logout
token to the gateway, and the OIDC agent's token kept working. Keycloak's `sub` is the user's id, not the username, which is why the gateway
records it at sign-in even when the player claim is `preferred_username`. Three ways of ending the
session send the logout token, and `scripts/oidc-keycloak-check.sh` (`make oidc-keycloak-check`)
proves each with `LOGOUT=`, for the confidential and the public client (`PUBLIC_CLIENT=1`):

- `admin` (the default): an admin signs the user out
  (`POST /admin/realms/<realm>/users/<id>/logout`).
- `self`: the player opens `/realms/<realm>/protocol/openid-connect/logout` in the browser they
  signed in with. With only the session cookie Keycloak asks "Do you want to log out?"; after the
  confirmation it answers "You are logged out".
- `self-hint`: the game sends the player to the same endpoint with `id_token_hint` and a
  `post_logout_redirect_uri`, and Keycloak logs out without asking and redirects there. The gateway
  never hands out the ID token it checks at sign-in, so the game needs its own ID token: its own
  Keycloak client, signed in through single sign-on from the same browser session (no password
  again). That client must list the redirect in *Valid post logout redirect URIs*
  (`post.logout.redirect.uris`); the example realm's `game` client does.

Any of the three ends the whole Keycloak session, so the gateway's client is logged out too, whichever
client started it. Each run then checks the gateway log line (`grants_revoked` 1 and the session's
`sid`), that the OIDC agent's token gets 401 while the link code agent of the same player keeps
working, and that a forged logout token is refused.

## Secrets and key rotation

Rotation has no downtime. Both a studio key set and an admin key set are reloaded on SIGHUP.

1. Put both the old and the new key in the key file, for example
   `{"studio-1":"<old>","studio-2":"<new>"}` (file mode 0600, JSON object of id to secret).
2. `kill -HUP <pid>` (Kubernetes: update the Secret, wait for the kubelet to refresh the mounted
   file, then signal the pods; or roll the Deployment). The log shows `studio keys loaded` with the key ids
   added and removed, never the secrets. A file that fails to parse is rejected and the current keys stay.
3. Switch the signing side to the new key id and secret.
4. Remove the old key from the file and send SIGHUP again.

### Retiring the key from the environment

By default the key from `--studio-key-id` plus `GAMEWARDEN_SIGNING_SECRET` stays valid for the life of
the process, so a bad file never locks the studio out. Start with `--studio-keys-only` (and
`--admin-keys-only` for the admin key and `GAMEWARDEN_ADMIN_SECRET`) and the file becomes the whole
set: the environment key is not accepted, and removing a key from the file plus SIGHUP retires it
with no restart. Both flags need their key file, and startup fails without it. A reload that would
leave no keys is refused and the current keys stay.

### The key that signs calls to your backend

The gateway signs every call to your backend with `--key-id` and `GAMEWARDEN_SIGNING_SECRET`. To rotate
that key without a restart, point `--backend-key-file` at a JSON file `{"id":"...","secret":"..."}`.
It is read at start and on SIGHUP, and a call already in flight finishes with the key it started
with. Rotate in this order, because the backend has to learn the new key first:

1. Make the backend accept both the old and the new key.
2. Write the new key into the file, send SIGHUP, and look for `backend signing key loaded` with
   `key_id` and `previous_key_id`.
3. Remove the old key from the backend.

A file with an empty id or secret, or one that does not parse, keeps the current key and logs
`backend key reload failed`. With `--studio-keys-only` and `--backend-key-file` together,
`GAMEWARDEN_SIGNING_SECRET` is no longer needed.

Every reload counts in `gamewarden_key_reloads_total{kind,result}` (`kind` is `studio`, `admin` or
`backend`; `result` is `ok` or `error`). Alert on a rising `error` count after a rotation.
The portal's own secret has [its own steps](#replace-the-portals-secret).
`GAMEWARDEN_RELAY_SECRET` is read at start, so rotating it needs a restart of every replica (all replicas must share one value). Tickets minted before the restart stop working; open sockets drop with the restart and clients reconnect with a new ticket.

## Manifest upload and rollback

Signed with the admin key (see [PROTOCOL.md](PROTOCOL.md), "Studio manifest endpoints").

- Upload: `PUT /v1/studio/manifest`. Invalid manifests return 422 and change nothing.
- List versions: `GET /v1/studio/manifest/versions`.
- Roll back: `POST /v1/studio/manifest/versions/{id}/activate`. Other replicas follow within
  `--manifest-poll`. A stored version that no longer validates under newer rules is refused.
- A call already running finishes with the tools it started with.
- Who did it: the admin activity feed has `admin.manifest.upload` and `admin.manifest.activate` with the
  admin in `player`, and the log has a `manifest changed` line with the version.

A rollback is also the quickest way to take a tool away from agents without a restart.

## Limits for the whole game

`game_per_day_calls` and `game_per_day_amount` count all players together, see
[MANIFEST.md](MANIFEST.md#limits-for-the-whole-game). They need a gateway after v0.7.0.

When an alert says that 80 percent are used:

1. Open **Economy** of the game in the portal, or ask `GET /v1/studio/admin/economy`. Compare today with the days before.
2. Look in the activity feed for who calls the tool. A few players with most of the calls, or many new accounts, are a
   reason to stop them, or the tool, with a [kill switch](#kill-switches-and-revoking-access).
3. If players simply play more than you thought, raise the limit: change the manifest and publish it. What was used today stays
   counted.

When the limit is used up, every agent gets `game_daily_amount_cap` or `game_daily_call_cap` until midnight UTC. People who play
the game themselves notice nothing.

**After an outage of the game,** much of the limit can be used by calls whose outcome nobody knows. `today` in the portal and the
endpoint shows how much (`unknown_calls`, `unknown_amount`). Look in your game's own books for what really happened, then raise the limit by the
rest and publish. What was used stays counted, so there is nothing to reset.

- The limit is exact across replicas with Redis. During the update from v0.7.0 or earlier, old replicas do not count for it, so it
  is exact from the next UTC day after the update.
- A Redis that lost its data starts the day at zero, and the whole game gets the limit of a day once more. If you rely on this
  limit, [give Redis persistence](#backup-and-retention).
- When an agent leaves during a call of such a tool, the gateway finishes the call and counts it by the game's answer.

## Daily totals

Tools with `economy` in the manifest have a total for each day. Each replica adds up in memory and writes every 5 seconds and at
shutdown, so a crash normally loses at most 5 seconds. When Postgres is down, the totals wait in memory and are written once when it
is back. They are lost only when the gateway stops or crashes before that. With `--postgres-url` the totals are in Postgres, otherwise in memory until the
restart. No player is stored in them. 50 tools for 400 days are about 20,000 small rows.

The totals are for people to look at. They are not a ledger: a crash, or calls with `outcome_unknown`, make them differ from your
game's own books.

## The list of players with an agent

`gwctl agent-players` asks the gateway day by day, 1000 players at a time. It reads the audit table of the same Postgres that the
calls of players use, and it shares the turns of the other staff pages, so it never takes more than its part of the connections.

On a laptop, with 10 million events of 20,000 players in 30 days, one run took 3 minutes. 100 calls per second went on at
the same time. Their p99 was 5.1 ms, and 3.7 and 5.1 ms in the minutes before and after. The slowest call took 278 ms. The time grows with the
players of each day: ten times as many take about ten times as long, and a run stops after `--timeout`, 2 hours by default. For a large
game ask for fewer days, or run it in a quiet hour. A run that was cut off writes no file, and you can start it again.

## Kill switches and revoking access

- A kill switch blocks a tool, a player or the whole game on the next call, on every replica.
  Set it with the admin key (the same one that uploads manifests), using the `studiocall` helper
  or any client that signs like [PROTOCOL.md](PROTOCOL.md):

  ```bash
  # turn a tool off, with a reason for the log
  studiocall --key-id admin-1 --secret-env GAMEWARDEN_ADMIN_SECRET --player ops-alice \
    --body '{"tool":"build_structure","reason":"duplicate items"}' PUT /v1/studio/switches
  studiocall --key-id admin-1 --secret-env GAMEWARDEN_ADMIN_SECRET --player ops-alice GET /v1/studio/switches
  # turn it back on
  studiocall --key-id admin-1 --secret-env GAMEWARDEN_ADMIN_SECRET --player ops-alice \
    --body '{"tool":"build_structure"}' DELETE /v1/studio/switches
  ```

  Body fields: `tool`, `player`, `reason`. Leave `tool` and `player` out to switch the whole game
  off. Only one switch per target exists, and on or off twice is harmless. A switch blocks every
  tier it matches, reads included. The agent gets `switched_off`. Each change is an audit event
  (`admin.switch.on` or `admin.switch.off`, with the admin in `player`) in the admin activity feed,
  and a `kill switch changed` warning in the log carries the reason. With
  Postgres a switch lasts until somebody turns it off, whatever happens to Redis or to the gateway
  (see [Backup and retention](#backup-and-retention)). Without `--redis-addr` other replicas follow
  within 5 seconds instead of on the next call. The endpoint exists only when an
  admin key is set. The dev admin API (`/v1/admin/switches`) is for demos only.
- Other ways to cut access: upload a manifest without the tool (or
  roll back), or revoke a player's agents with `DELETE /v1/studio/grants/{id}` or
  `DELETE /v1/studio/grants` (effective immediately; tokens are looked up, not self-contained).

## Relay troubleshooting

| Check | How |
|---|---|
| Is the relay on? | Startup log `relay` with `enabled=true`. Off without `GAMEWARDEN_RELAY_SECRET`, and never mounted under `--dev-auth` |
| Ticket 401 `invalid_ticket` | expired (60 s), signed with a different relay secret (replicas must share it), or the client waited too long to connect |
| Mint call 401 | studio signature wrong: it uses the studio key, not the admin key |
| `client_offline` | no socket for that player on any replica. Check `relay_connections` and that all replicas share one Redis |
| Calls time out (10 s) | the client connected but is not answering `call` frames with matching `id`; or a replica lost Redis pub/sub |
| Socket closes with code 4000 | the same player connected again; the older one is replaced |
| Socket closes with code 1008 | the client sent a frame that is not valid JSON, a binary frame, or more than `--relay-max-frames-per-sec` frames a second (`relay_socket_closes_total{reason="malformed"}` or `"flood"`) |
| Socket closes with code 1002 | the client's `hello` declared a major protocol version other than 1 (`reason="unsupported"`) |
| Socket closes with code 1001 | the client stopped answering pings (`reason="ping"`); usually a game paused in the background or a dead network |
| Many `client_busy` results | the game client answers slowly, so `--relay-max-in-flight` calls pile up. Check `relay_busy_total`; fix the client, or raise the flag |
| A player reconnects in a loop | two clients for the same player keep replacing each other (code 4000). `relay_socket_closes_total{reason="replaced"}` climbs. Find the second client |
| Flags | `--relay-max-in-flight` (default 8), `--relay-max-frames-per-sec` (default 100) |

## Redis and Postgres outages

- **Redis down:** policy checks fail closed (`policy_unavailable`); `/readyz` fails the `redis`
  check; relay calls across replicas fail or time out. Nothing is allowed through to the
  backend while limits cannot be checked.
- **Postgres down:** calls to `confirm: true` tools fail closed (`confirmation_unavailable`),
  OAuth token checks fail so MCP calls are refused, studio endpoints answer 503
  `temporarily_unavailable`, calls to tools with `caps_by_group` are refused (`policy_unavailable`), daily totals
  wait in memory until it is back, and audit writes are logged as errors (`audit store write failed`)
  while the stdout audit line still records the call. `/readyz` fails the `postgres` check.
  Kill switches keep working as they are, but cannot be changed (`503`).
- **Both, one after the other:** when Redis comes back empty while Postgres is down, calls answer
  `policy_unavailable` until the kill switches can be read again.
- **A store that fails while a call ends:** the log has `a call was not settled` with the store and the
  tool. With `keep=false` the player's cap or approval was not given back, with `keep=true` the cooldown
  may not have started or the approval stays `confirmation_in_use` until it expires. The call itself is in
  the audit log.
- **Backend down:** see the symptom table. A call that never reached the backend releases its
  reservation and starts no cooldown. One that may have reached it counts.

## Backup and retention

- Postgres holds everything durable: manifest versions, OAuth clients and grants, confirmations
  and the audit feed. Back it up with your usual `pg_dump` or snapshots. The tables are
  `manifest_versions`, `manifest_active`, `audit_events`, `kill_switches`, the confirmation and auth
  tables, and since the version after v0.7.0 the daily totals and the groups of players.
- **The groups of players** can come back from your own system: send them again with `PUT /v1/studio/player-groups`. A restored
  backup has the groups of its time, so do that after every restore. **The daily totals** exist only here.
- **With Postgres**, Redis is safe to lose: rate limits, daily caps, the limits for the whole game and cooldowns start fresh, and kill
  switches come back from Postgres before the next call is allowed. A Redis that comes back with an
  old copy (an old snapshot, or a failover to a replica that was behind) is corrected within 5 seconds, or
  as soon as Postgres answers again. Until then a tool that was stopped after that copy was made can run, so
  look for `kill switches are not compared with their record` in the log after a failover. A lost Redis does give every player
  the caps of the day again, and the whole game its limit of the day. So give it persistence (`appendonly yes`, on a volume) if you use
  `game_per_day_calls` or `game_per_day_amount`, or if your caps protect something of value.
- **Without Postgres**, Redis is the only place that has the kill switches, and the gateway says so at
  start. Give it persistence (`appendonly yes`, on a volume) and `maxmemory-policy noeviction`. Without
  them a restart of Redis starts every tool that staff stopped. After Redis lost data, set the switches
  again.
- Set `maxmemory-policy noeviction` in every case. A Redis that evicts keys lifts daily caps and
  cooldowns without a word.
- `--audit-retention` (default 30 days) prunes `audit_events` hourly, 10,000 rows at a time; the log line
  `pruned audit store` shows the row count. Keep a longer copy in your log pipeline if you need
  it, since the gateway also writes every audit event to stdout as JSON.
- The hourly auth prune (log line `pruned auth store`) deletes expired tickets, codes and tokens,
  grants revoked more than 30 days ago, and OAuth clients older than `--client-grace` with no
  active grant, with their codes. A pruned client's agent must register again. To see how many
  clients count against `--max-clients` (grace of 24 hours):

  ```sql
  SELECT count(*) FROM oauth_clients c
  WHERE c.created_at > now() - interval '24 hours'
     OR EXISTS (SELECT 1 FROM oauth_grants g WHERE g.client_id = c.id AND g.revoked_at IS NULL);
  ```

## Audit write path

By default each call writes its audit event to Postgres before the result is returned. That is the
safest setting and the right one for a pilot under about 20 calls per second.

For more volume, set `--audit-queue` (for example `--audit-queue=10000`). Events go on an in-process
queue and one writer sends them to Postgres in batches (up to `--audit-batch-size` events, or after
`--audit-flush-interval`, whichever comes first) with one `COPY`. The call never waits for the
database. In a test, Postgres commits fell by a factor of about 400, so use it when Postgres is the
thing you are protecting. See [design/audit-write-path.md](design/audit-write-path.md) for the numbers
and the other options.

What you give up, and how to see it:

- **A crash or kill can lose queued events**, at most the queue size and normally no more than one
  flush interval. A graceful stop (`SIGTERM`) writes the queue first, within 10 seconds
  (see [Start and stop](#start-and-stop)).
- **A full queue drops the event** (`--audit-overflow=drop`, the default) and counts it. With
  `--audit-overflow=block` a call waits for room until its own 5 second deadline, then drops.
- **A failed batch is lost**, not retried, and logged as `audit batch write failed`. Today's single
  insert behaves the same way: audit never turns a good call into an error.
- **The feed lags other replicas by up to one flush interval.** On the replica that took the call, the
  feed flushes first, so it is current.
- The stdout `agent_call` log line is unchanged and still written for every call. It is your second
  copy of each event.

Alert on any rate of `audit_dropped_total{reason}` and on `audit_flush_errors_total`. Watch
`audit_queue_depth` (it should sit near zero) and `audit_flush_duration_seconds`.

## Upgrade

1. Read the release notes and [DECISIONS.md](DECISIONS.md) for compatibility notes.
2. Run `docker compose run --rm dev go run ./cmd/gwctl validate <manifest>` against the new
   build's manifest rules.
3. Roll out one replica at a time (`helm upgrade` does a rolling update with no unavailable
   pods). New versions create missing tables on start; there is no destructive migration.
4. Watch `/readyz`, the failure share and p99 for 10 minutes. To go back, `helm rollback`; the
   manifest version in the store is not touched by a binary rollback.

### Update from v0.7.0, and the way back

After v0.7.0 a manifest can have `groups`, `economy`, `caps_by_group`, `seasons`, `game_per_day_calls` and `game_per_day_amount`.
v0.7.0 and earlier refuse a manifest with any of them. So the order matters:

- **Forward:** first every gateway, then the portal, then publish the first manifest with the new fields.
- **Back, the other way round:** first publish a manifest without the new fields, then the portal, then the gateways. Rolling back to
  a manifest from before the update does the first step.

The portal of v0.7.0 does not show the new fields, and its form drops them. So nobody should edit tools with it while the manifest has
them.

If you go back in the wrong order, the older gateway cannot use the active manifest. Put the newer gateway back, publish a manifest
without the new fields, and try again. The file that `--manifest` names must be without them too.

A limit for the whole game is exact from the next UTC day after the update, because the old replicas did not count for it.

The new tables can stay when you go back. An earlier gateway does not look at them.

## Load and soak

`test/load` drives a running gateway through the dev HTTP API, so start the gateway with
`--dev-auth` (the compose `gateway` service does). It reports throughput, errors, denials by
code and p50, p95 and p99, and exits 1 when a threshold is breached.

```bash
docker compose up -d --build gateway

# Smoke, 30 seconds
docker compose run --rm load --url http://gateway:8080 --duration 30s --rate 200 \
  --max-error-rate 0.01 --max-p99 300ms

# Soak, one hour at a steady rate; watch the dashboard while it runs
docker compose run --rm load --url http://gateway:8080 --duration 1h --rate 100 \
  --concurrency 32 --players 500 --max-error-rate 0.001 --max-p99 500ms
```

The soak script does the whole thing, including a clean stack and resource sampling:

```bash
DURATION=1h RATE=100 PLAYERS=2000 scripts/soak.sh
```

Reference result, one hour at 100 calls per second, 32 workers and 2000 players, on a laptop with
Docker Compose, one gateway, Redis, Postgres and the fake backend on the same machine:

| Measure | Result |
|---|---|
| Calls | 359,763 (287,870 succeeded, 71,892 denied by the fake backend, 1 failed) |
| Latency p50, p95, p99 | 1.9 ms, 4.4 ms, 6.5 ms (slowest call 202 ms) |
| Gateway memory | 15 to 19 MiB after warm-up, no sustained growth |
| Gateway CPU | 7 to 14 percent of one core |
| Redis keys | 4,000, which is two per simulated player |
| Postgres sessions | 14, flat for the second half: the gateway's pool at its cap of 8 plus Postgres's own 6 |
| `/readyz` | 200 in all 97 samples |

### What the gateway adds per call

`scripts/bench-overhead.sh` sends the same signed request straight to the fake city backend
(`test/load --direct-url`) and through the gateway, with the same workers and rate, so the
difference is the gateway's own work: policy in Redis, validation, signing and the audit write.

```bash
scripts/bench-overhead.sh                                            # about 20 minutes, 3 repetitions
DURATION=10 MAX_DURATION=5 WARMUP=2 REPS=1 scripts/bench-overhead.sh # quick check of the script
python3 scripts/bench-report.py overhead bench-results/<run>         # write site/src/data/overhead.json
```

Each repetition runs two tools, a read tool (`get_city_state`) and a capped action tool
(`sell_resource`), each direct and then through the gateway, in two phases: paced at `RATE` calls
per second for `DURATION` seconds, and flat out (rate 0) for `MAX_DURATION` seconds. The first
`WARMUP` seconds of every run are dropped, and the reported value of each measure is the median over
the repetitions. The stack uses its own compose project (`gamewarden-bench`) and a fake backend with a
huge stock (`scripts/bench.compose.yml`), so every action call succeeds and takes the full path:
reserve, signed call, settle.

Read it with care. The fake backend answers in microseconds, so the gateway looks large in relative
terms. A real backend that takes tens of milliseconds makes the gateway's share small. "Flat out" is
bounded by the machine and by the load generator, so treat it as a floor for one gateway process.
`test/load --direct-url` and `--warmup` also work on their own.

Read your own run against these. The numbers show what the gateway adds, not what a real game
backend costs. The Postgres container's memory kept rising during the run (27 to 154 MiB), which
is what the audit write path note (`docs/design/audit-write-path.md`) is about.

It starts the compose stack under its own project name, runs the load tool, and samples the
gateway, Redis and Postgres every 30 seconds (memory, Redis keys, Postgres connections, CPU,
`/readyz`). It writes `soak-results/<time>/` with `load.txt`, `samples.csv` and `summary.txt`, and
exits nonzero if the load tool breaches a threshold, gateway memory or Postgres connections grow
by more than `MAX_GROWTH_PCT` (default 30) between the first and last quarter, or `/readyz` ever
fails. Use `DURATION=2m` to check the script itself.

### Soak with the batching audit writer

`AUDIT_QUEUE=1 DURATION=15m scripts/soak.sh` runs the same stack with `--audit-queue=10000`
(`scripts/soak.audit-queue.yml`). At the end it compares the Postgres audit row count with the
calls sent and fails if any event was dropped. One run on a laptop, 100 calls per second for
15 minutes:

- 89,900 calls, 0 errors, p50 2.2 ms, p95 4.6 ms, p99 7.0 ms.
- 89,901 audit rows (one more than the load tool counted), 0 dropped, queue depth 0 at the end.
  The writer made 4,368 batch writes of about 20 events, 3.4 ms each on average.
- Gateway memory 17 to 19 MiB, 2 Postgres connections against a cap of 8, 24 goroutines, `/readyz`
  200 in all 40 samples.

At this rate the batching writer does not lower latency: the 1 hour synchronous run above had a
p99 of 6.5 ms. The writer pays off at higher rates and with a slower database, where each call no
longer waits for an INSERT. A crash can still lose the events that are queued.

Flags: `--rate` (0 means as fast as the workers go), `--concurrency`, `--players` (each player has
its own limits), `--mix tool=weight,...` (default `get_city_state=8,sell_resource=2`),
`--args-file` (JSON `{"tool": {args}}` for tools not built in), `--min-rps`, `--timeout`.
Denials such as `rate_limited` are counted by code and are not failures; the demo limits are low
by design, so a high rate on one player shows them. Use many `--players` to measure throughput
rather than limits. A soak should show flat memory and a flat p99; watch both on the dashboard.

### Soak with the audit prune

`AUDIT_RETENTION=1h AUDIT_SAMPLE=1 DURATION=4h scripts/soak.sh` measures the audit table under the
hourly retention prune, the baseline of `docs/design/audit-partitioning.md`. `AUDIT_RETENTION` sets
`--audit-retention` (`scripts/soak.audit-retention.yml`, or the batching writer's override with
`AUDIT_QUEUE`), so the prune deletes an hour of rows from hour two on. `AUDIT_SAMPLE=1` turns on
statement statistics and autovacuum logging in Postgres (`scripts/soak.audit-postgres.yml`) and runs
`scripts/soak-audit-sample.sh`: table and index sizes, live and dead rows, autovacuums and per-minute
`INSERT` and `DELETE` timings every 60 seconds, and the gateway's latency histogram every 10 seconds.
At the end `scripts/soak-audit-report.py` prints the sizes by hour and each prune (rows, `DELETE`
time, the vacuum after it, calls over 25 and 100 ms) to `soak-results/<time>/audit/report.md`.

The `soak-audit` workflow (`.github/workflows/soak-audit.yml`) runs the same thing on a hosted runner,
started by hand (at most 5 hours of load, the job limit is 6). The report lands in the job summary
and the raw samples in an artifact.

The baseline (3.5 hours, two prunes of about 360,000 rows each) and its decision are in the design
note: the table levelled off at 224 MiB once the window was full, and the autovacuum after each prune
removed every dead row within 36 seconds.

`SOAK_PROJECT` (default `gamewarden-soak`), `GAMEWARDEN_HTTP_PORT` and `GAMEWARDEN_OPS_PORT` run a
soak beside another stack, and `SOAK_COMPOSE_FILES` adds compose override files.

### Audit prune on a large table

`scripts/audit-volume.sh` loads three days of audit rows (27 million, about 15 GB of disk) into a
throwaway Postgres with 2 GB of memory and measures the prune while inserts keep arriving: two hourly
prunes, then a large backlog in portions and with one `DELETE` for comparison. It takes 10 to 15
minutes and fails when an insert is lost during the gateway's own prunes. `HOURS=720` loads 30 days
(about 95 GB and over an hour). The `audit-volume` workflow runs it on a hosted runner. Results are in
`docs/design/audit-partitioning.md`.
