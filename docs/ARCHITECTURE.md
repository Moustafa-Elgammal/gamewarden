# Architecture

GameWarden is a stateless gateway. A player's AI agent connects to a per-game endpoint,
every call passes one pipeline, and approved calls reach the studio's backend as signed
HTTP requests. The gateway holds no game logic.

## Call pipeline

Implemented in `internal/gateway`. The order is deliberate.

| Step | What happens | Why this position |
|---|---|---|
| 1. Lookup | Find the tool in the manifest | An unknown name goes on to step 2 as a read, so it is counted and audited too |
| 2. Admit | Kill switch, per-minute rate limit, then the tier and the scope of the grant | Counts every attempt, also one for an unknown, sensitive or not granted tool, so bad requests cannot dodge the limit |
| 3. Validate | Check arguments against the manifest params | Errors name the field and the fix so the agent can self-correct |
| 4. Reserve | Cooldown, daily caps of the player and those of the whole game, claimed atomically. For tools with `caps_by_group` the group is read first, and the time picks the season | Concurrent calls cannot both pass a cap that has room for one, or a cooldown |
| 5. Call | Signed request to the backend | Transport errors are Go errors, so the caller fails closed. One from before sending is marked `connector.ErrNotSent` |
| 6. Settle | Keep the claim when the game acted or may have, release it when it certainly did not | A refused call costs nothing ([table](PROTOCOL.md#when-a-call-counts)) |
| 7. Audit | Record the outcome, including denials | The log is complete, not only successes |

Expected failures are results (`ok:false`, `code`, `message`), not protocol errors.

## Packages

```text
cmd/gateway        dev server (M0)
cmd/gwctl          manifest CLI and preflight
internal/core      shared types: Tool, Tier, Principal, Caps, Result
internal/manifest  strict JSON and YAML manifest loader and validator
internal/manifeststore  versioned manifests: Store, Manager (upload, rollback, bootstrap, sync), admin Handler, pgstore, storetest contract
internal/studiosig one verifier for studio and admin signed requests: key sets, rotation, replay cache
internal/policy    Policy and Switchboard interfaces, in-memory store
internal/policy/redisstore  shared Redis store (Lua scripts, atomic across replicas)
internal/policy/pgswitch  the lasting record of kill switches in Postgres
internal/policy/policytest  the contract every store must pass
internal/economy   daily totals of what tools do to the game's economy: Recorder (adds up in memory), Store, memory store; pgstore and economytest below it
internal/groups    which group a player is in: Store, memory store, a cache of fixed size; pgstore and groupstest below it
internal/compare   the comparison report of gwctl compare. Runs on the studio's computer, without a key or the network
internal/connector Connector interface, level 0 REST connector, Mux (picks the connector by tool backend)
internal/relay     WebSocket relay for client-authoritative games: Hub, tickets, handlers, Bus (Memory); redisbus and bustest below it
internal/groups    which group a player is in: Store, memory store, pgstore (Postgres), Cache for the gateway, studio Handler, groupstest contract
internal/audit     Auditor and Store interfaces, Ring (memory), slog, pgstore (Postgres)
internal/limitpreview  replays recorded calls against other limits. KeepsReservation must agree with internal/gateway
internal/activity  activity feed endpoints: player feed (studio key) and admin feed (admin key)
internal/tracing   OpenTelemetry setup (OTLP over HTTP, off by default), traceparent in and out, front door server span
internal/obs       metrics registry (Prometheus text format, no dependency), HTTP route middleware, ops handler (healthz, readyz, metrics)
internal/preflight  checks of a running setup from outside, used by gwctl preflight and test/conformance
internal/redisconf  the --redis-* settings, shared by the gateway and gwctl
internal/gateway   the pipeline (the tool set is swapped whole by SetManifest, safe during calls)
internal/confirm   player confirmations: Store interface, memory store, pgstore (Postgres), confirmtest contract
internal/auth/pgstore   auth.Store on Postgres (clients, tickets, codes, grants, token hashes); Migrate and Prune
internal/httpapi   dev-only JSON front door (also the player's approve and deny endpoints)
internal/mcpserver MCP front door (streamable HTTP, stateless, per-request principal)
pkg/agentsig       request signing and verification (importable by Go backends)
examples/city      example manifest and a fake backend
site               project site and docs (Astro Starlight, built in a container, reads docs/); test/docs validates manifest examples in the docs
```

## Limits, groups and the economy

One function decides which limits hold: `Tool.CapsAt(group, now)` in `internal/core`. The pipeline gives the policy store a tool
whose `Caps` are its result, so the stores know neither groups nor seasons. The order is in
[MANIFEST.md](MANIFEST.md#which-limit-counts).

The limits for the whole game are counters of the policy store, next to those of each player, and are claimed in the same step. The
daily totals are something else: `internal/economy` adds them up after a call, for people to look at. No limit reads them, and a
failure there never stops a call.

## Tracing

Off by default. With `--otel` or an `OTEL_EXPORTER_OTLP_ENDPOINT`, the gateway exports
OpenTelemetry spans over OTLP/HTTP (`internal/tracing`). One trace per tool call:

```text
POST /mcp                      server span; links to an incoming traceparent (joins it with --otel-trust-traceparent)
  gamewarden.call              tool, tier, tenant, player, args_sha256, outcome, code
    gamewarden.admit
    gamewarden.validate
    gamewarden.group           action tools with limits by group only
    gamewarden.confirm         tools with confirm only; on a repeat, links to the ask and the decision
    gamewarden.reserve
    gamewarden.backend         backend=http|relay
      POST                     client span of the signed request; sends traceparent
      gamewarden.relay         relay tools instead
    gamewarden.settle          kept=true|false
    gamewarden.audit

POST /v1/confirmations/{id}/approve      dev API, or the studio-signed /v1/studio/confirmations/{id}/approve
  gamewarden.confirm.approve   tool, tenant, player, outcome; links to the gamewarden.call that asked
                               (gamewarden.confirm.deny for a denial)
```

A stage that stops the call ends the list (a rate limited call has admit and audit only).
A confirmation spans three traces joined by span links (`gamewarden.link=ask|decision`): the
call that asks, the player's decision and the retried call. The confirmation store keeps the
`traceparent` of the asking call and of the decision, only when those spans are recorded, and
never shows them in the confirmation JSON.
Denials are an attribute (`gamewarden.denied`), not a span error; the error status is kept for
the audit outcome `error`. The connector adds only `traceparent` to the signed request, and the
signature does not cover it. Spans never hold arguments, results, messages, error text, tokens,
tickets, signatures or idempotency keys; see the decision "Distributed tracing with
OpenTelemetry".

## Stdio bridge

`cmd/gwbridge` (package `internal/bridge`) lets stdio-only desktop MCP clients use the gateway.
It is an MCP server on stdio and an MCP client of the gateway's `/mcp`, with fixed extra headers
(a bearer token, or `X-Dev-Player` for `--dev-auth`). It answers `tools/list` and `tools/call`
straight from the upstream on every request, so a changed tool set shows up without a restart.
Results, including `isError` denials, pass through unchanged. A transport failure becomes a tool
error so the stdio session survives; a local cancel cancels the upstream call. It makes no
policy decisions and never logs to stdout.

## Studio portal

`cmd/portal` (package `internal/portal`) is a separate service for a studio's staff, with its own
Postgres database. A person signs in at the studio's identity provider and is matched by issuer and
subject, never by email. With `--local-accounts` a person can have a password and an authenticator app
instead (`internal/portal/local.go`). New people join with a one-time invite link. Each has a role per
game, or for all games (`*`): a ready-made one, or one the studio made. Managing staff and games needs
a role for all games, and nobody can give more than they have.

The portal stores each game's gateway address and admin key, the key encrypted. The browser never
gets a key: the portal checks the role, then signs the call to that game's gateway in the person's
name. Reading a game goes through a fixed list of gateway endpoints and parameters
(`internal/portal/monitor.go`), so the portal is not an open door to the admin API.

Tools change through drafts (`internal/portal/tools.go`), kept in the portal's database. A draft is a
whole manifest that the game's gateway has validated. Publishing uploads it as a new version, under a
lock per game, and only over the version it was compared with. Stop and start use the kill switches.

The pages are a React app in `web/portal`, built into the `portal` image and served by the same
process. `examples/portal` runs it with two games, and `deploy/helm/gamewarden-portal` is its chart.

Each encrypted value names its key (`internal/portal/vault.go`). `portal_settings.write_key` in the
database says which key may write. The portal encrypts with that key if it has it, and
`internal/portal/reseal.go` moves the values to a new one. Metrics are served on `--ops-addr`, never on
the address that staff open.

## Integration levels

| Level | Studio effort | How |
|---|---|---|
| 0 | A manifest | Tools map onto existing REST endpoints (`http.method`, `http.url`) |
| 1 | One signed endpoint | Backend verifies the signature and handles tool calls, any language |
| 2 | Optional SDKs | Decorators and types on top of the same protocol |

## Interfaces that matter

```go
type Policy interface {
    Admit(ctx, Principal, Tool) (Decision, error)
    Reserve(ctx, Principal, Tool, amount int64) (Reservation, Decision, error)
    Settle(ctx, Reservation, ok bool) error
}

type Connector interface {
    Call(ctx, Principal, Tool, args map[string]any, idempotencyKey string) (Result, error)
}
```

The Redis-backed `Policy` replaces the in-memory one (`--redis-addr` or `GAMEWARDEN_REDIS_ADDR`)
without touching the pipeline. If Redis is unreachable every call is refused with
`policy_unavailable` and audited as an error. Sensitive tools are refused without asking Redis.
