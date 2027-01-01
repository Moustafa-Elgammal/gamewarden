# Decisions and open questions

## Decided

| Decision | Choice | Notes |
|---|---|---|
| License | Apache-2.0 | Patent grant, easy for studios to adopt |
| Contribution terms | Apache-2.0 inbound, no sign-off | No CLA, no DCO |
| Language | Go | Single static binary, good concurrency |
| M0 dependencies | Standard library only | Keeps the core auditable |
| Manifest format | JSON wire format, YAML authoring format (M1) | Both load through `manifest.LoadFile` by extension |
| Cap unit in M0 | Units of an integer argument | Value-based caps are open |
| Test environment | A separate fictional city simulation | Lives outside this repo |
| YAML library | `github.com/goccy/go-yaml` v1.19.2 | Strict mode rejects unknown fields and duplicate keys, matching the JSON loader. `yaml.v3` is archived. `sigs.k8s.io/yaml` was rejected for weaker error positions. YAML is authoring only: it compiles to the same `Manifest` as JSON |
| Redis client | `github.com/redis/go-redis/v9` v9.23.0 | Shared policy store. Every decision is one Lua script, so Admit, Reserve and Settle are atomic across replicas. Single node or primary/replica only: scripts touch the global switch set, so Redis Cluster is out of scope |
| Postgres driver | `github.com/jackc/pgx/v5` v5.13.0 | Confirmation store. Claims are one atomic UPDATE and a partial unique index keeps one live confirmation per call. Schema is created by `Migrate` (idempotent), no migration framework yet |
| Policy store contract | `internal/policy/policytest` | Every store must pass the same suite. Memory and Redis both do |
| Dev admin API | `GET/POST /v1/admin/switches` behind `X-Dev-Admin: true` | Studio side of kill switches until M4. Header trust means loopback only |
| Kill switches | `policy.Switch` with wildcard tenant, tool, player | Checked first in Admit and again in Reserve. Not charged to the rate limit. Block every tier they match |
| MCP SDK | `github.com/modelcontextprotocol/go-sdk` v1.8.0 | First dependency. Official SDK; raises the Go floor to 1.25. Pulled in by the M1 spike |

## Open

- [ ] Authorization server: embed a minimal one in Go, or use an external one (Keycloak, Ory Hydra, Zitadel)?
- [ ] Hosting: hosted multi-tenant service, self-hosted only, or both from the start?
- [ ] Value-based caps: add a backend dry-run call so the gateway can cap coins, or keep caps on calls and numeric arguments?
- [ ] Audit: hashes only, or redacted arguments as an opt-in?
- [x] Relay routing across replicas: Redis pub/sub and presence keys (decided for M5; revisit NATS if pilot scale needs it).
- [x] Player identity at consent: link tickets, and also OIDC against the studio's identity provider (decided and built, see "OIDC at consent (M3)").
- [ ] Which Go SDK release to pin, and how to track MCP spec revisions after 2026-07-28?
- [ ] Open core: what, if anything, stays out of the open-source repository?

## Auth (M3)

Decided with the user: the gateway is an OAuth 2.1 resource server and embeds a minimal
authorization server. A player proves who they are at consent with link tickets, and also with
OIDC against the studio's identity provider.

- **Opaque tokens, stored hashed.** Tokens are 256 bit random strings, kept as SHA-256 in the
  store. No JWT library, and revocation is immediate because validation is a lookup. Access tokens
  live 15 minutes. Refresh tokens live 30 days, rotate on every use, and reuse of a rotated token
  revokes the whole grant.
- **PKCE S256 required.** No implicit or password flow. Redirect URIs match exactly, except that
  loopback `http://127.0.0.1` and `http://[::1]` clients may vary the port (RFC 8252). Clients
  register themselves (RFC 7591) as public clients.
- **Audience binding.** `resource` (RFC 8707) is required at authorize and token. A token is bound to
  one resource, the game's MCP URL, and the gateway rejects a token whose audience is not its own.
- **Scopes.** `coach` allows read tools. `operator` allows read and action tools. The player picks
  one at consent. tools/list shows only what the scope allows and the pipeline enforces it
  (`scope_insufficient`), so a coach grant cannot call an action tool by guessing its name.
- **Grants.** One active grant per (player, client, resource). Consenting again updates its scope.
  Revoking it kills every token of the grant. Players list and revoke their grants.
- **Link tickets.** The studio's backend mints a single-use ticket (5 minutes) for a logged-in
  player through a request signed like any other studio call (`agentsig`), and sends the player to
  the consent page with it. The ticket carries the player id.
- **OIDC.** Added after the ticket flow. Built with `go-oidc/v3` and `go-jose/v4` (approved by the maintainer): see "OIDC at consent (M3)" below, and [tutorial 8](tutorials/08-sign-in-with-your-identity-provider.md).
- **Dev auth.** `X-Dev-Player` and `X-Dev-Admin` stay behind an explicit `--dev-auth` flag. Without
  it, requests need a valid bearer token.
- **Tenants.** One tenant per gateway process in M3 (`--tenant`). Per-tenant tokens and keys come with M4.

### Auth store on Postgres (`internal/auth/pgstore`)

- Tables `oauth_clients`, `oauth_tickets`, `oauth_codes`, `oauth_grants`, `oauth_access_tokens`,
  `oauth_refresh_tokens`. Only hashes are stored. `Migrate` is idempotent.
- Single use tickets and codes are one conditional `UPDATE ... RETURNING`. One active grant per
  (tenant, player, client, resource) is a partial unique index on `revoked_at IS NULL`, and
  `UpsertGrant` is `INSERT ... ON CONFLICT DO UPDATE`, so a revoked grant never returns.
- Revocation sets `revoked_at`. Token lookups join the grant, so it is effective on the next call.
- `RotateRefresh` locks the old token row (`FOR UPDATE`) in a transaction. One caller rotates,
  every other caller sees `rotated` and gets `ErrReuse`, and the grant is revoked in that commit.
- `Prune` deletes expired rows and grants revoked over 30 days ago. Rotated refresh tokens stay
  until they expire so reuse is still detected. The caller schedules it; no goroutines.

## Confirmations (M2)

A tool marked `confirm: true` needs the player's approval for each call. The agent cannot approve
for itself: approval comes from the player through an authenticated channel (the dev HTTP API
now, the player API in M4).

Flow, in pipeline order: Admit, validate, **confirmation gate**, Reserve, backend call, Settle.

1. First call: no approval exists. The gateway records a pending confirmation for
   (tenant, player, tool, SHA-256 of the validated arguments) and answers `confirmation_required`
   with `data.confirmation_id`. Repeating the same call while it is pending returns the same id.
2. The player approves or denies. Only the owning player can.
3. The agent repeats the identical call. The gateway claims the approval (approved to claimed,
   atomic, single use), then runs Reserve and the backend call. On success the confirmation is
   consumed. If the call certainly did not happen the claim returns to approved, so an unreachable
   backend does not cost the player a fresh approval. If it may have happened, the confirmation is
   consumed (see "A call that may have happened counts"). While a claim is executing, an identical call gets
   `confirmation_in_use`. A denial answers `confirmation_denied` until it expires, so a denied
   call cannot nag the player. An expired confirmation is simply replaced by a new pending one.
4. Arguments are hashed from the validated, key-sorted JSON, so whitespace and key order do not
   matter, and any changed value needs a new approval.

Rules: read tools cannot require confirmation (nothing to confirm). `confirm` is independent of
`tier`: the sensitive tier stays disabled in v1. A confirmation store error fails closed
(`confirmation_unavailable`). Expiry is 10 minutes from the request, for every state. Stores: in memory for tests
and single-process use, Postgres (pgx v5) for shared use. Both pass one contract suite.

## M1 spike findings (go-sdk v1.8.0)

- Tools register from a raw JSON schema: `Server.AddTool(&mcp.Tool{InputSchema: json.RawMessage(...)}, handler)`. No Go structs needed. The schema must be a JSON object with `type: "object"`, otherwise `AddTool` panics, so the adapter must validate compiled schemas at manifest load time.
- The non-generic `AddTool` does not validate arguments against the schema. The gateway's own validation (`internal/gateway/validate.go`) stays the single authority, which also keeps "invalid attempts count against the rate limit" intact.
- Per-player tool sets work with `mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server, nil)`: the factory sees each request's headers and returns a server with that player's tools. With the default stateful mode the factory runs when a session is created, so identity is fixed per session. Principal must come from the validated token, not from a header, once M3 lands.
- A call to a tool that was not registered for that player is rejected by the SDK.
- Test teardown: close client sessions before `httptest.Server.Close`, or open SSE streams block it.

## MCP results: structuredContent, outputSchema, cancellation

**structuredContent.** Every result carries the same body twice: a JSON text block (MCP says to
keep it) and `structuredContent` (`ok`, optional `code`, `message`, `data`). A test decodes both
with the official client and checks they are equal for success with data, for a denial with a
code and for a cap denial.

**outputSchema: declared, one permissive schema for all tools.** In go-sdk v1.8.0 the raw
`Server.AddTool` does not validate results ("Validating the result against the output schema is
the caller's responsibility"), and the Go client does not either, so the schema is
documentation for the Go ecosystem. Other clients may validate `structuredContent` against it.
A denial has no `data` and is returned with `isError`, so a schema that required `data` would
make strict clients reject every error. The schema therefore requires only `ok` (boolean), types
`code` and `message` as strings and leaves `data` unconstrained (backend data, untrusted). It
covers both shapes. Tightening it later (for example per tool `data` shapes) is a compatibility
change and needs an entry here first.

**Cancellation.** The context chain is: MCP handler ctx, `Service.Call`, `connector.HTTP.Call`
(`http.NewRequestWithContext`). Cancelling it aborts the backend request. The problem was
getting the signal in. `StreamableHTTPOptions.PropagateRequestCancellation` only applies to
requests using protocol version 2026-07-28 or later ("Requests using older protocol versions are
unaffected"), and the pinned SDK computes it as `usesNewProtocol && ...`. This server speaks the
older versions today, and in stateless mode the client's `notifications/cancelled` is a separate
POST that reaches a different, new server instance, so it cannot find the in-flight request.
A test showed the backend request kept running until its own timeout. We therefore leave the
option off (revisit when the client base moves to the new protocol) and the tool handler joins
its context with the HTTP request context (`joinCancel`). Stateless mode has one POST per call,
so the request context ends exactly when the client disconnects or gives up.

Bookkeeping after a cancel: the release of the reservation, the confirmation claim settle and
the audit event use a context detached from cancellation (values kept). Each step has its own
5 second deadline that starts with the step, because the call itself may take 10 seconds. Otherwise a networked store (Redis, Postgres) would refuse the release on a cancelled
context and leak the cap, and the audit event would be lost. A failed or cancelled call never
starts a cooldown (reversed for calls that may have happened, see "A call that may have happened
counts"). Exactly one audit event is written per call.

**What a cancel means for a call that reached the backend.** The outcome is ambiguous: the
backend may or may not have applied the action. The gateway cannot know. It releases the
reservation (so the daily cap is not burned by a call that may have done nothing) and answers
`outcome_unknown`: "the call was cut off before the game answered (cancelled or timed out). The
game may or may not have applied it. Check the game state before trying again." The audit event
is outcome `error`, code `outcome_unknown`. The same code is used when the connector's own
timeout fires mid-request. A refused connection stays `backend_unavailable` ("nothing was
changed") because nothing was sent. Releasing means the cap can be claimed again even if the
backend did apply the action, so the cap can be overshot by at most the amount of the cut off
calls. We accept that over locking the cap for an unknown outcome.
**Reversed:** see "A call that may have happened counts" below.

**What the idempotency key is for.** Each gateway attempt sends one fresh key
(`X-AG-Idempotency-Key`). It lets a backend de-duplicate transport level repeats of that same
attempt (a proxy or HTTP client retrying a request that already arrived). It does not make an
agent level retry safe, because a retry is a new call with a new key. Safe retry after
`outcome_unknown` is the agent's job: read the game state first. Letting the agent supply a
stable key so a backend can de-duplicate real retries is possible later, but it changes the
protocol and needs its own entry first.

## Public endpoint hardening (M3)

Three weaknesses in the authorization server's public endpoints, fixed together.

- **Registration is bounded.** `POST /register` is limited per client address (default 10 per
  hour, `ServerConfig.RegisterPerHour`, 429 with `Retry-After` and an RFC 7591 style error body).
  Every attempt counts, valid or not, as with the ticket limiter. The server also refuses to
  register more than `MaxClients` clients (default 10000, answered 503). The `auth.Store`
  interface does not grow a count method, because another store implementation exists, so the
  cap is counted in the `Server`. **Limitation:** the count is process local. It starts at zero
  after a restart, even if the store already holds clients, and each replica counts alone. It
  bounds growth per process, it is not a global quota. A store backed count can replace it when
  the interface next changes. Registration is also stricter: duplicate redirect URIs and URIs
  over 2048 bytes are rejected, and `client_name` must be printable text (no control, format or
  bidi override characters, valid UTF-8). The name is shown on the consent page, so this limits
  spoofing of what the player reads.
- **One client address helper.** The ticket limiter and the registration limiter both key on
  `Server.clientAddr`. By default that is the host of `RemoteAddr`. `ServerConfig.ClientIPHeader`
  (for example `X-Forwarded-For` or `X-Real-IP`) makes it the first comma separated value of that
  header. A missing or unparsable value falls back to `RemoteAddr`. The header is trusted
  blindly, so it must be set only behind a proxy that overwrites it. Otherwise any client picks
  its own address and evades the limits.
- **CORS is narrow.** `Access-Control-Allow-Origin: *`, never `Allow-Credentials`, and OPTIONS
  preflights on: `GET /.well-known/oauth-authorization-server`, `GET
  /.well-known/oauth-protected-resource` (and `/mcp`), `POST /register`, `POST /token`. Methods
  and headers are exactly what each needs (`Content-Type` for the two POSTs, none for metadata;
  `Authorization` is not needed anywhere), preflight cache 10 minutes. `/register` and `/token`
  expose `Retry-After`. `*` is acceptable there because the metadata is public, registered
  clients are public clients whose codes are protected by PKCE, and these endpoints use no
  cookies or other ambient credentials, so a page from any origin gains nothing it could not do
  with curl. It is not acceptable on `/authorize` (a consent page for a player, framing and
  cross origin reads are what we defend against), on `/v1/studio/*` (signed studio calls), or on
  the MCP endpoint (bearer tokens for an agent, and a browser page must not be able to drive it
  unprompted). Those get no CORS headers, and tests prove it.

## One verifier for studio-signed requests, with replay protection

**Problem.** Ticket minting, the grants endpoints and the confirmations endpoints each read
the body and called `agentsig.Verify`. Only ticket minting refused replays, with its own map.
A captured signed `deny` replayed inside the 5 minute window could flip an approved
confirmation, and a captured `DELETE /v1/studio/grants` repeated.

**Decision.** `internal/studiosig.Verifier` is the only place studio signatures are checked.
It reads at most 64 KiB, verifies the signature, requires a player, and accepts each
(key id, idempotency key) pair once. `auth.ServerConfig.Verifier` and
`confirm.StudioConfig.Verifier` take a shared instance, so a request captured against one
endpoint cannot be replayed against another. When nil, each builds its own from the key id and
secret, which only protects that handler. `cmd/gateway` should pass one instance to both.

**GET is replay checked too.** A replayed read leaks nothing new to the studio, but the
response goes to whoever replays it, so an exempt GET would let a captured request disclose a
player's grants or pending confirmations again. One rule for every method is also simpler to
document and to test. The cost is that a studio retrying a failed GET with the same key is
refused. Studios must send a fresh idempotency key with every request including retries
(PROTOCOL.md). That is cheap because the studio endpoints are idempotent, so retrying with a
new key is safe.

**Cache.** Pairs are recorded only after the signature verified, so unsigned traffic cannot
fill, evict or poison the cache. Each entry lives for twice the skew window from insertion,
because a timestamp up to one skew in the future is accepted (the old ticket map used one skew
and could forget a future dated request while its timestamp was still valid). Entries sit in a
FIFO queue and are dropped as they expire. The hard cap is 100000 entries. At the cap, after
dropping expired entries, new requests fail closed with `503`. Evicting the oldest entry
instead would let an attacker with a stream of valid signed requests push a captured one out
and replay it, so it is not done. Concurrent identical requests are serialised by one mutex:
exactly one wins.

**Limits.** The cache is per process. Several replicas each accept a captured request once.
A shared store is the fix and needs its own entry when the gateway is scaled out.

## Manifest upload and rollback (M4)

**Decision.** `internal/manifeststore` keeps every uploaded manifest version (Postgres with
`--postgres-url`, otherwise memory) and one active pointer per tenant. Studio-signed endpoints
upload, list and activate versions (PROTOCOL.md).

- **Separate admin key.** Manifest calls are signed with `--admin-key-id` and
  `GAMEWARDEN_ADMIN_SECRET`, not the player-call key. Whoever holds it decides which tools agents
  can call, so a leak of the player key must not reach it. `X-AG-Player` is the acting admin and
  is stored on the version. The endpoints are off when the secret is unset.
- **The store is the source of truth after the first upload.** `--manifest` only seeds a tenant
  that has no active version (actor `bootstrap`). Restarting with a different file does not
  override uploaded versions.
- **Every change is an audit event.** `admin.manifest.upload` and `admin.manifest.activate` name the
  acting admin, like the kill switch does. Until 0.5.1 a rollback left no name anywhere, because the
  version keeps its uploader. The event carries the version's `sha256` as the argument hash, so the
  `Event` model is unchanged.
- **Rollback re-validates.** Activating an old version parses it with the current validator, so
  a version the rules no longer accept is refused instead of served.
- **Poll sync.** Each replica compares the active version id to what it serves every
  `--manifest-poll` and swaps the tool set atomically (`Service.SetManifest`). A call already
  running finishes with the tools it started with. No push channel until the relay (M5).
- **Not per tenant yet.** One tenant per process (`--tenant`), as in M3.
- **Versions are kept forever.** No pruning in M4.

## Key rotation for studio and admin keys

**Decision.** `studiosig.Verifier` holds a set of keys (id to secret), replaced atomically by
`SetKeys`. `--studio-keys-file` and `--admin-keys-file` name JSON files `{"id":"secret"}` that
are added to `--studio-key-id` and `--admin-key-id`. SIGHUP reloads them. A file that fails to
load (bad JSON, no keys, empty id or secret) is logged and the keys in use stay, so a typo never
locks a studio out. Secrets and ids are never logged.

**Rotation procedure.** Add the new key to the file and send SIGHUP. Move the studio to it.
Remove the old key and send SIGHUP again. The replay cache is keyed by key id and idempotency
key and survives `SetKeys`, so rotating never reopens a replay.

**Not covered.** The gateway's own signing key toward the backend (`--key-id`, one secret) is
unchanged. Backends already pick the secret by `X-AG-Key-Id`, so they can accept two keys while
the operator restarts the gateway with the new one. Per-tenant key sets come with multi tenancy.

## Activity feed

**Decision.** The audit log becomes readable through `audit.Store` (Query, Prune), kept by
`audit.Ring` (in memory, newest 10000, dev only) or `internal/audit/pgstore` (with
`--postgres-url`). The gateway writes to the structured log and to the store. Two studio-signed
endpoints (`internal/activity`) serve it: a player feed on the studio key and an admin feed on the
admin key (`docs/PROTOCOL.md`).

- **Hash only.** The feed returns what the audit log holds: tool, tier, outcome, code, time and the
  hash of the arguments. Arguments were never stored (rule 5), so there is nothing to leak.
- **Own events only.** The player feed forces the signed player and the gateway tenant onto the
  query. A parameter cannot widen it. Only the admin feed can name another player.
- **Paging by id.** Newest first, `before` is the id cursor, and the handler fetches one extra row to
  know whether `next_before` is needed. Ids order events within one store.
- **Retention.** `--audit-retention` (default 720h, `0` is forever), pruned hourly.
- **A failed audit write never fails a call.** `Record` has no error return; the Postgres store
  reports failures through `OnError`, which the gateway logs.
- **Batched writes are opt-in.** `--audit-queue N` puts events on a bounded queue and one writer
  sends batches with `COPY`. One writer, not several, so ids keep the order the gateway recorded events.
  Overflow drops and counts by default (a call never waits on audit); `block` waits only up to the
  call's own deadline. A failed batch is counted as dropped, not retried, which matches a failed single
  insert today. A crash loses what is queued, so the default stays synchronous. `Query` and `Prune`
  flush first. Reasoning and measurements: `docs/design/audit-write-path.md`.
- **Not yet.** No export, no streaming and no aggregate counts. They can come with the M6
  dashboards. With several replicas on Postgres ids are global; on the in memory Ring they are
  per process.

## Relay (M5)

For games whose logic runs in the client (Unity and similar), the backend has no endpoint the
gateway can call. The game opens an outbound WebSocket to the gateway instead, and tool calls go
down that socket.

- **Manifest: `backend` per tool.** `"backend": "relay"` sends the call over the player's socket.
  The default, `"http"`, is unchanged. Relay tools take no `http` binding (rejected if present), so
  one manifest can mix both. A compatibility addition: old manifests parse as before.
- **Only the pipeline's last step changes.** Rate limit, validation, confirmation, caps, settle and
  audit run the same for relay tools. `connector.Mux` picks the connector by backend. A relay tool
  with no relay configured is a transport error, so it fails closed and releases its reservation.
- **Library: `github.com/coder/websocket` v1.8.15.** Context aware, no transitive dependencies,
  maintained. Chosen with the user over gorilla/websocket and a hand-rolled framer.
- **Connecting: stateless signed tickets.** The studio's backend calls the studio-signed
  `POST /v1/studio/relay/tickets` (the signed `X-AG-Player` names the player) and hands the
  returned ticket to the game client. The client connects to `GET /v1/relay/connect` with the
  ticket (`Authorization: Bearer`, or `?ticket=` where headers are not possible). A ticket is
  HMAC signed with the relay secret, carries tenant, player and expiry (60 s), and is checked
  before the upgrade. It needs no shared store, so any replica accepts it. A ticket can be reused
  until it expires; it only opens a socket for that one player, and the newer socket replaces the
  older one. The game client never holds the studio key.
- **One socket per player.** A new connection closes the previous one (code 4000). Calls pending
  on the replaced socket fail.
- **Routing across replicas: Redis presence keys and pub/sub.** A replica claims
  `tenant/player` with a TTL it refreshes while the socket lives. A call looks up the owner; if
  the owner is another replica it publishes the call to that replica's inbox, and the result comes
  back to the caller's inbox. Delivery is at most once. A lost message surfaces as a timeout,
  which fails closed. The `Bus` interface keeps NATS possible later.
- **Offline player.** No owner is an expected result `client_offline`, not a Go error. A timeout
  or a frame that was not sent in full is a Go error, and the call counts (see "A call that may have
  happened counts"). Only a failed lookup of the owner releases the reservation.
- **Wire protocol v1** is JSON text frames: `hello`, `call` (gateway to client), `result` (client
  to gateway). Results are validated no more than the HTTP connector's are: the game is the
  authority, the gateway still limits what may be asked.

### Relay v1.1

Hardening for a Unity client. All additive: a v1 client works unchanged.

- **Backward compatible by construction.** The hello still says `protocol: 1`. New fields
  (`minor`, `call_timeout_ms`, `ping_interval_ms`, `max_in_flight`, `max_frame`, `deadline_ms`,
  `retry_after_ms`) and the optional client `hello` and `bye` frames are ignored by clients that
  do not know them. Only a client that declares another major version in its own hello is refused
  (1002).
- **Relative deadlines.** `deadline_ms` is time left at send, not a clock time, so a wrong client
  clock cannot matter. Across replicas it is the caller's remaining wait when it published.
- **A cap on calls in flight per socket** (`--relay-max-in-flight`, default 8) with the denied
  result `client_busy`, instead of letting a slow client pile up work. Calls from other replicas
  count too. An entry for a remote call expires with the caller's deadline (plus one second):
  without that, a client that never answered would hold its slots forever, because the owning
  replica never learns that a remote caller gave up. This was found by the slow-client test.
- **Frame rate limit** (`--relay-max-frames-per-sec`, default 100, burst 2x) closes a flooding
  client with 1008. A token bucket per socket, no new dependency.
- **No retries.** The gateway never resends a call, so the client needs no replay protection
  beyond ignoring a repeated call id. `idem` is a fresh per-call key, as for REST backends. After a
  socket drop an in-flight call stays `outcome_unknown`; replaying it could apply an action twice.
- **`bye`** is a courtesy: calls still waiting fail with an unknown outcome, so a client should
  answer running calls first. The server does not send `bye`: close codes carry the reason.
- **Metrics.** `relay_busy_total` and `relay_socket_closes_total{reason}` through an optional
  second observer (`relay.ExtObserver`), so the existing `Observer` did not change.
- **Reference client.** `examples/unity-relay-client` (C#, `System.Net.WebSockets`, no
  dependencies). It is tested against the real gateway and a console game. It has since moved to
  Newtonsoft.Json and been run in the Unity editor (see the two entries on the Unity package).

## Observability (M6)

- **Own registry, no dependency.** `internal/obs` writes the Prometheus text format (0.0.4) itself:
  counters, gauges and fixed-bucket histograms. The client library would add a dependency tree for
  a few hundred lines of code. Revisit if OpenTelemetry metrics are needed.
- **Cardinality is capped.** One metric keeps at most 1000 label sets; more fold into a series
  whose label values are all `other`. The `tool` label uses the manifest name or `(unknown)`, so an
  agent cannot mint series by inventing tool names. HTTP metrics use the mux pattern (the route
  table), never the raw path; no match is `unmatched`.
- **Metrics.** `gateway_calls_total{tool,outcome}` (outcome is `ok` or the denial code, so a failed
  backend shows as `backend_unavailable` and a cut-off call as `outcome_unknown`),
  `gateway_call_duration_seconds{tool}`, `relay_connections`, `relay_calls_total{result}` (`ok`,
  `denied`, `offline`, `error`), `http_requests_total{route,code}`, `gamewarden_build_info{version}`.
  The pipeline is unchanged: `gateway.WithObserver` and `relay.WithObserver` are optional hooks
  called once per call.
- **Separate ops listener.** `--ops-addr` (default `127.0.0.1:9090`, empty disables) serves
  `/healthz` (200 while the process serves), `/readyz` (200 only when the manifest is loaded and
  Redis and Postgres answer, when configured; otherwise 503 with the failing checks; each check
  times out after 2 s) and `/metrics`. It is never on the public listener. In compose it is
  published on loopback only.

## Backend hardening (M6)

- **Default deny for private addresses.** `connector.NewHTTP` builds a client whose dialer
  refuses loopback, private, link-local, metadata, multicast, unspecified, CGNAT and special
  purpose ranges, checked in the dialer's `Control` hook on the resolved IP (no rebinding gap).
  `connector.AllowPrivate()` and the flag `--backend-allow-private` opt out. The compose demo
  sets the flag because its backend is on a private network. A compatibility change for
  operators: a deployment whose backend is on a private address must now set the flag.
- **Redirects are never followed**, even with the flag. A signed request is meant for the
  configured host only. A 3xx becomes a backend error. No proxy from the environment.
- **Path values.** Empty, `.` and `..` placeholder values are refused as `invalid_arguments`.
- **Identifiers in headers.** Player and call ids must be printable ASCII, at most 128 bytes,
  or the connector returns `invalid_principal` before signing.
- **Validation.** Trailing data after the arguments object is refused, string arguments are
  limited to 4096 bytes, and integer bounds are compared as int64 (float64 rounded values above
  2^53 onto the bound).

## Site (M8)

- **Astro Starlight**, chosen with the user over MkDocs Material, Docusaurus and Hugo. Markdown
  stays the source, search, dark mode and a splash landing page come with it.
- **Everything lives in `site/` and runs in a container.** `docker compose run --rm site
  build|dev|check|check-external|lock`. Node is never installed on the host. Dependencies are pinned
  exactly in `site/package.json` with a lockfile, and never touch the Go module.
- **The site reads `docs/`, it does not fork it.** `site/scripts/sync-docs.mjs` copies `docs/**` and
  the root `CHANGELOG`, `CONTRIBUTING`, `SECURITY` and `CODE_OF_CONDUCT` into
  `site/src/content/docs/` (git-ignored) before every build. It takes the title from the first H1,
  adds an edit link, sets the sidebar order, and rewrites relative links to site routes or GitHub
  URLs. `OPEN-SOURCE-PLAN`, `REPO-SETTINGS` and `AUDIT-REPORT` are process documents and stay out of
  the site. The docs read the same on GitHub.
- **Pages not written yet get a placeholder and a warning**, so a build never fails because a
  planned page is missing. The expected list is in the sync script.
- **Only the landing page (`index.mdx`), `404.md` and the two pages with charts** (`project/performance.mdx`,
  `project/soak-history.mdx`) are written by hand under `site/`.
- **Base path `/gamewarden/`**, site URL `https://moustafa-elgammal.github.io/gamewarden/`, default
  github.io for now (a custom domain later needs a `CNAME` and a new base).
- **Gates.** `site check` fails on a build warning, a broken internal link
  (`starlight-links-validator`), a missing sitemap or `robots.txt`, or a URL that escapes the base.
  `go test ./test/docs` validates every `json manifest` or `yaml manifest` code block with the real
  validator. `site check-external` checks outside links, is not a gate, and skips itself offline.
  `.github/workflows/pages.yml` runs these on pull requests and deploys on pushes to `main`.
- **Not done:** spell check and Markdown lint, an accessibility audit, versioned docs per release,
  and the terminal recording on the landing page (a text placeholder marks the spot).

## Guides (M9)

- **Tutorial scripts are the CI test.** Every `docs/tutorials/NN-slug.md` has a `NN-slug.sh` with
  the commands of that guide. `docs/tutorials/run-all.sh` runs them in order against the compose
  stack, continues after a failure, and exits nonzero if any failed (`--only NN` runs one).
  `.github/workflows/guides.yml` runs it on pull requests that touch guides, tutorials or
  examples, and weekly. A guide that stops working fails the build.
- **Versions are stated.** Each tutorial has a `Verified against` line with the release or commit it
  ran against. A Go test (`test/docs`) fails if the line, the script, or the guide is missing, so
  the pair cannot drift apart. A tutorial not written yet is logged, not failed, so guides can land
  one at a time.
- **Troubleshooting is complete by test.** `docs/guides/troubleshooting.md` needs one heading per
  code in `core.Codes`. A new result code fails the test until the page explains it. The generated
  [result codes](reference/errors.md) page holds the meaning, the guide holds cause, check and fix.
- **Guides are not generated.** The best practices, cookbook and FAQ are hand written and checked
  for broken links, dashes and invalid manifest snippets. Facts in them must match the code and the
  other docs.
- **Grouped by what the reader wants to do.** With seventeen tutorials, one list was too long. The sidebar
  (`site/nav.mjs`) has tutorials for building, for running, and for the studio portal, then the how-to
  guides. The addresses stay under `guides/`, so old links work. The build stops when a page is not listed.
- **Pictures and videos are recorded, not drawn.** `examples/portal/media.sh` clicks through the real portal in
  a container and writes `docs/images/portal`: pictures in light and dark (WebP), and videos under 30 seconds
  (H.264, no sound, a caption for each step, loaded only when played). The text next to a video says the same,
  so nobody needs it. Files are committed, about 4 MB in total. A test fails when one is not used.

## YAML is the default authoring format

Studio developers write and review manifests by hand, so the examples, tutorials and docs use
YAML: one block per tool, small maps on one line, comments allowed, and a typo reports its line
and column. JSON stays fully supported and is still what the gateway stores and what the studio
API returns. Nothing about the loader or the wire format changed.

- The format follows the file extension (`.yaml` or `.yml` is YAML, anything else JSON) for
  `--manifest`, `gwctl` and the Helm chart (`manifestFile`, default `manifest.yaml`). An upload
  uses `Content-Type: application/yaml` or `application/json`.
- `examples/city/manifest.json` stays next to `manifest.yaml` for tools and tests that read JSON.
  A test requires every JSON and YAML pair under `examples/` to describe the same manifest.
- Manifest blocks in the docs are fenced as `yaml manifest` and checked by `test/docs`. A JSON
  block is allowed only where the page is about the JSON form, and a test lists those pages.

## Kill switch API (M10)

The only way to set a kill switch was the dev admin API, which trusts a header and must stay on
loopback. The studio needs a real one for incidents.

- **Admin key, separate endpoints.** `GET`, `PUT` and `DELETE /v1/studio/switches` are signed with the
  admin key, the one that guards manifest uploads, and are mounted only when an admin key exists. The
  player key cannot reach them. The signed `X-AG-Player` is the acting admin.
- **One tenant, no cross-tenant wildcard.** The tenant is always the gateway's own. A body names a
  `tool`, a `player`, both, or neither (the whole game). The dev API's empty tenant, which means
  every tenant, is not offered, so one admin call cannot reach past its own game.
- **Strict input.** Unknown fields, a trailing document, a tool that is not a valid tool name, a
  player with spaces, control characters or more than 128 characters, and a reason over 200
  characters are `400 invalid_request`. A body over 4 KiB is `413`.
- **PUT and DELETE, not a toggle.** On and off are idempotent. The state after a call is what the
  call named, whatever it was before.
- **Fail closed.** A store error is `503 temporarily_unavailable` and nothing is audited as done.
- **Audit, without free text.** Each change is an event with tool `admin.switch.on` or
  `admin.switch.off`, tier `admin`, the admin as `player`, and a hash of the target as the argument
  hash. The `Event` model is unchanged. The reason is only logged (`kill switch changed`), because
  the audit store keeps hashes, not text.
- **Replicas.** With Redis the switch applies to every replica on the next call. Without Redis it is
  per process. Postgres keeps the lasting record since "Kill switches are recorded in Postgres".

## Coach cap and request limits (M10)

- **`--max-scope` caps grants, it does not rewrite them.** The cap is applied where scope is
  used: the consent page and `parseAuthz` (a client asking for `operator` under a coach cap is told
  `invalid_scope`, not silently downgraded), token and refresh responses, `ResourceServer.Authenticate`,
  and `gateway.Service` (`WithMaxScope`, used by `Call` and by the MCP tool list through `Capped`).
  A stored operator grant stays operator in the store, so raising the cap restores it. Code and
  dev callers with no scope become coach under a coach cap. The default is operator, so nothing
  changes unless a studio sets it. The value is configuration, not global state.
- **Body limits in one middleware.** `internal/bodylimit.FrontDoor` reads each body once, up to its
  cap, and answers 413 `{"error":"too_large"}` before the SDK or a handler sees it. It also stops a
  client that lies about Content-Length. Caps: 1 MiB (`--max-body`), 64 KiB for `/register`,
  `/token`, `/authorize` and `/v1/studio/`, and the manifest upload is exempt because its handler
  enforces its own 1 MiB. The handlers' own limits stay as a second line. Since 0.6.0 large bodies
  take turns, see [below](#before-anybody-is-known-small-headers-and-turns-for-large-bodies).
- **Timeouts.** `ReadHeaderTimeout` 5 s, `ReadTimeout` 15 s and `WriteTimeout` 30 s were already
  set; `IdleTimeout` 120 s is new. `WriteTimeout` stays because `/mcp` is stateless with plain JSON
  responses (no SSE), and the relay WebSocket is hijacked, which clears the connection deadlines.
- **MCP errors, nothing added.** The plan was a friendlier answer for a missing
  `MCP-Protocol-Version`. Probing the SDK showed it accepts a missing header on stateless `/mcp`,
  and that the bare 400s plain `curl` users hit come from a missing `Accept` header or an
  unsupported version, each with a clear one-line message. A wrapper would have refused calls the
  SDK accepts, so it was dropped and troubleshooting names the real causes.

## Rotating the primary keys without a restart

Until now the key from `--studio-key-id` and `GAMEWARDEN_SIGNING_SECRET` stayed valid for studio
verification for as long as the process lived, and the same secret signed the gateway's calls to the
backend. Rotating it meant a restart. Three small additions remove that, all opt in, so nothing
changes for a deployment that does not use them.

- **`--studio-keys-only` and `--admin-keys-only`.** With the flag, the accepted keys are exactly the
  ones in `--studio-keys-file` (or `--admin-keys-file`). The key named by the flag and the
  environment secret is not accepted. The file is already reloaded on SIGHUP and already refuses an
  empty set, so retiring the old key is "remove it from the file, send SIGHUP". The flag needs its
  file (startup fails without it). Without the flag the old behaviour holds: the environment key is
  always accepted. A flag was chosen over "a file replaces the environment key whenever it exists"
  because that would silently change the meaning of existing deployments.
- **`--backend-key-file`.** A JSON file `{"id":"...","secret":"..."}` holds the key that signs calls to
  the backend. It is read at start and on SIGHUP. The connector keeps the key behind an atomic
  pointer, so a call in flight finishes with the key it started with and the next call uses the new
  one. A file that fails to parse or has an empty id or secret keeps the current key and logs the
  error. The rotation order is: teach the backend both keys, switch the gateway, then drop the old
  key from the backend. `GAMEWARDEN_SIGNING_SECRET` is not needed when both `--studio-keys-only` and
  `--backend-key-file` are set.
- **Visibility.** A reload logs the key ids added and removed (never secrets) and counts as
  `gamewarden_key_reloads_total{kind,result}`, with `kind` one of `studio`, `admin`, `backend` and
  `result` one of `ok` or `error`. A failed reload keeps the keys in use.

`pkg/agentsig` is unchanged. The example backend (`examples/city/backend`) accepts a key file
(`GAMEWARDEN_SIGNING_KEYS_FILE`, JSON `{"id":"secret"}`, re-read when it changes) so it can verify the old
and the new key during the overlap.

## Pool and runtime metrics

- **Postgres pool settings are flags.** `--postgres-max-conns` and `--postgres-min-conns` override
  the URL's `pool_max_conns` and `pool_min_conns` when above 0. With neither, pgx decides: at most
  the larger of 4 and the CPU count, none kept idle. The effective values are logged once at
  start, because a pool that fills to its cap under load looks like a leak from outside.
- **Collectors run at scrape time.** `obs.Registry.OnScrape` runs hooks before rendering, so pool and
  runtime numbers are exact at the scrape and there is no ticker to keep in step. A counter mirrored from
  another source uses `Counter.Set`, which ignores a lower value so the series never goes back.
- **`obs` stays free of drivers.** It defines plain `PoolStats` and `RedisPoolStats` structs;
  `cmd/gateway` fills them from pgxpool and go-redis. No new dependency.
- **Go runtime names follow the Prometheus client where one exists.** GC pause time is
  `go_gc_pause_seconds_total` (a counter) instead of the client's summary, because this registry has no
  summaries.
- **Two alerts.** `GamewardenPostgresPoolSaturated` needs the pool above 90% in use and calls
  waiting for 5 minutes. `GamewardenGoroutinesGrowing` needs over 1000 goroutines and a steady climb.

## OIDC at consent (M3)

Full design: [design/oidc-consent.md](design/oidc-consent.md).

A studio can let players sign in with its own OIDC identity provider at the consent page, as an
alternative to the link code. It is off unless `--oidc-issuer` is set.

- **Split on purpose.** The standard library part is built and tested: discovery, the
  authorization redirect with PKCE, `state` and `nonce`, an AES-256-GCM sealed session cookie
  (no server-side state), the code exchange, claim checks (issuer, audience, `azp`, nonce, expiry,
  age), and the mapping from a configurable claim to the studio's player id. The signature check
  of the ID token sits behind `oidc.Verifier`.
- **Why a seam.** Verifying a signature against rotating keys is where hand-rolled code fails
  (algorithm confusion, key selection, key size, JWKS cache). Which library, if any, is a
  dependency decision, and the project rule is to ask first. `Flow` also re-checks every claim,
  so a weak `Verifier` cannot skip the nonce, audience, issuer or expiry.
- **Session in a cookie, not the store.** The auth `Store` interface is not extended. The sealed
  cookie also binds the callback to the browser that started it (login CSRF). A replay cache per
  process refuses a repeated callback quickly; the IdP's one-time code is the backstop across
  replicas.
- **Default behavior is unchanged.** `ServerConfig.OIDC` is nil unless set. The two new routes
  are always registered (so the route list, spec and drift tests are the same for every
  configuration) and answer 404 when it is nil.
- **Fail closed.** Any failure ends without a grant. An untrustworthy session (no cookie,
  tampered, expired, wrong state, replayed) redirects nowhere. Verification failures reach the
  agent only as `access_denied`.
- **The verifier is `go-oidc/v3` plus `go-jose/v4`.** Of three options (those two libraries, an
  in-house verifier, or no OIDC in the gateway behind a proxy), the libraries won: signature checks
  against rotating keys are where hand-written code fails, and both are Apache-2.0. They are used
  only inside `internal/auth/oidc/verifier_goidc.go`. `golang.org/x/oauth2` moved from an indirect
  dependency to v0.36.0 with them. The adapter accepts only the algorithms in `--oidc-algs`
  (default RS256 and ES256; `none` and the HS family are refused at start), does not follow
  redirects, and requires an https issuer unless `--oidc-allow-insecure-http` is set for a
  loopback provider. `Flow` still checks the nonce, `azp` and token age itself, because the
  library does not.
- **Flags and secrets.** `--oidc-issuer` turns it on. `--oidc-client-id`, `--oidc-player-claim`
  (default `sub`), `--oidc-scopes` and `--oidc-algs` tune it. The client secret and the session
  secret come only from `GAMEWARDEN_OIDC_CLIENT_SECRET` and `GAMEWARDEN_OIDC_SESSION_SECRET` (at least 32
  bytes), never from flags. Helm: the `oidc` values, with both secrets read from `existingSecret`.
- **Fail at start, not at the sign-in button.** The gateway discovers the provider at start and
  refuses to run if a secret is missing, the algorithm list is unsafe, the provider is unreachable
  or its document names a different issuer. Settings given without `--oidc-issuer`, or
  `--oidc-issuer` with `--dev-auth` (which has no consent page), are also start errors.
- **Tested end to end against a fake provider with real keys**, through the same `buildOIDC` that
  `main` calls: client registration, the redirect, the code exchange with PKCE and the client
  secret, the ID token signature, and the token exchange. A token signed by an unpublished key and
  a callback without the starting browser's cookie both end without a grant. Also run end to end
  against two real servers: Dex (tutorial 8) and Keycloak (`scripts/oidc-keycloak-check.sh`). Not yet
  tested against a hosted provider.

## Unity relay client uses Newtonsoft.Json

- **Why.** The C# relay client used `System.Text.Json`, which Unity does not ship, so a Unity
  project needed NuGetForUnity before the package would compile. Newtonsoft.Json is what Unity
  ships itself (`com.unity.nuget.newtonsoft-json`), so the package now declares it as a dependency
  and the Package Manager installs it with the client.
- **Breaking for the client's API, not the protocol.** `CallRequest.Args` is a `JObject` instead of
  a `JsonElement`, and `CallResult.Success(object)` serializes with Newtonsoft. The relay wire
  protocol does not change. The package version goes to 0.2.0.
- **Arguments stay as sent.** Newtonsoft turns date-like strings into `DateTime` by default; the
  client reads every frame with `DateParseHandling.None`, and a test checks it.
- **Options not taken.** A library-neutral API (arguments as a raw string) still left Unity users
  installing `System.Text.Json`. Leaving the code and documenting NuGetForUnity kept the hardest
  install step for every game developer.
- The .NET tests and console sample reference the NuGet package `Newtonsoft.Json` 13.0.2, the
  version inside `com.unity.nuget.newtonsoft-json` 3.2.1. The asmdef references
  `Newtonsoft.Json.dll`; that is checked only once the package is imported in Unity.

## Unity package layout and the editor test

- **Every file Unity imports has a `.meta`.** A package installed from a git URL is read only, and
  Unity ignores any file in it without a `.meta`. Installed from git, the 0.2.0 package compiled
  nothing: Unity skipped every file. The `.meta` files are the ones Unity generated for
  `package.json`, `README.md` and `Runtime/`; their GUIDs must not change once released.
- **Everything that is not for Unity lives in folders ending in `~`** (`Tests~`, `ConsoleGame~`,
  `E2E~`), which Unity skips. Before, `tests/`, `sample/` and `e2e/` were offered to Unity as
  assets too.
- **The Basic sample fetches its ticket** from `ticketUrl` with `HttpClient` instead of throwing.
  The client asks for a ticket off the main thread, where `UnityWebRequest` cannot run.
- **The editor test is a script, not CI.** `E2E~/unity/run.sh` creates a fresh project, installs
  the package from the checkout or a git ref, and runs a play mode test of the Basic sample
  against the real gateway. It needs a Unity license, so CI runs the .NET tests and the console
  game instead.

## A shared replay cache for studio-signed requests

**Problem.** The studio replay rule (one acceptance per key id and idempotency key) was kept in
each gateway process. With several replicas behind a load balancer, a captured signed request
could be replayed once against every replica: a captured `deny` could flip a confirmation
again, a captured `DELETE /v1/studio/grants` repeat. The entry on the one verifier named this
limit and asked for a shared store when the gateway scales out.

**Decision.** `studiosig.Verifier` records pairs through a `ReplayStore` interface with one
method, `Claim(ctx, key, ttl) (first bool, err error)`. It must be atomic across every process
that shares it and must never forget a key early.

- `MemoryReplay` is the old cache, unchanged in behavior: per process, capped at 100000 pairs,
  failing closed at the cap. It stays the default.
- `redisreplay.Store` is one `SET key 1 NX PX ttl` per claim. It is atomic, first wins, and Redis
  expires the key. The key is a SHA-256 of the pair under a prefix, so its length does not
  depend on what a studio sends. There is no cap: only signed requests reach the store, and
  every key expires after twice the skew window (10 minutes).
- `cmd/gateway` uses Redis whenever `--redis-addr` is set, which a multi-replica deployment
  already needs for limits and the relay. The studio key and the admin key keep separate
  prefixes (`gamewarden:replay:studio:`, `gamewarden:replay:admin:`), as they had separate caches.
- **Fail closed.** Any store error, including a 2 second timeout, is `ErrBusy`, which every
  handler already answers with `503 temporarily_unavailable`. A studio retries with a fresh key.
- Stores pass `replaytest.Run`: first claim wins, keys are independent, a key is held for its
  ttl and released after it, and of 32 concurrent claims exactly one wins.

**Compatibility.** No protocol change. Without Redis nothing changes. With Redis, a replay that
used to succeed once per extra replica is refused, and a Redis outage now answers studio calls
with `503` instead of accepting them unchecked. That is the point of the change.

**Tested.** Two gateway replicas on one Redis: a signed `GET /v1/studio/grants` gets `200` from
the first, then `401` from the second and from the first again, while a fresh key still gets
`200`.

## Shared link code and registration limits

**Problem.** The authorization server limits link code attempts (10 a minute) and client
registrations (`--register-per-hour`, 10 by default) per client address. Both counters lived in
the process, so with N replicas behind a load balancer one address got N budgets: N times the
link code guesses, N times the registrations. SECURITY-MODEL.md listed this as a known limit.

**Decision.** Both limits go through `auth.RateLimiter`
(`Allow(ctx, key) (ok bool, retry time.Duration, err error)`).

- `MemoryLimiter` is the old sliding window, unchanged, and stays the default.
- `redislimit.Limiter` keeps each key's attempts in a sorted set. One Lua script drops attempts
  that left the window, counts the rest, and records the new one, so concurrent attempts on
  different replicas never exceed the budget. It reads the time from Redis (`TIME`), so replicas
  with slightly different clocks agree on the window.
- `cmd/gateway` uses Redis whenever `--redis-addr` is set, with one prefix per limit.
- **Fail closed.** A limiter error or a 2 second timeout answers `503` (registration:
  `temporarily_unavailable`; the link page: "Linking is unavailable for a moment"), never an
  unchecked attempt.
- Limiters pass `limittest.Run`: the budget holds, keys are apart, attempts leave the window,
  and of 40 concurrent attempts on a budget of 5 exactly 5 pass.
- `Retry-After` on a refused link attempt is now the real wait, not a fixed 60 seconds.

**Not shared: the client cap** (`--max-clients`). It counts clients this process registered and
resets on restart. Nothing removes registered clients, so a counter in Redis would only grow and,
once at the cap, close registration for every replica for good. A shared cap needs a count of
live clients from the store first, which is a separate change.

**Tested.** Two gateway replicas on one Redis, 12 registrations from one address alternating
between them: 10 got `201`, the 11th and 12th got `429`. Before, all 12 passed.

## The relay in the browser (Unity WebGL)

**Problem.** A Unity WebGL player cannot use `System.Net.WebSockets.ClientWebSocket`: a page may
only open sockets through the browser's `WebSocket`, which cannot set an `Authorization` header.
The gateway already accepted the ticket as `?ticket=` ("where headers are not possible", relay
v1), and `relay.WithOriginPatterns` existed, but `cmd/gateway` never set it, so a page on its own
origin could not connect at all.

- **No protocol change.** A WebGL client sends the ticket in the query, as relay v1 allows. The
  ticket lives 60 seconds and only opens a socket for its one player. The cost is that it can
  appear in the access logs of proxies in front of the gateway: keep the TTL short and do not log
  query strings on that path. The subprotocol header (`Sec-WebSocket-Protocol`) was not used: it
  would need a protocol change for no gain in what the ticket can do.
- **Browser origins are a flag, empty by default.** `--relay-allowed-origins` (or
  `GAMEWARDEN_RELAY_ALLOWED_ORIGINS`) lists hosts (`game.example`, `*.game.example`) or
  `scheme://host[:port]` patterns. A request with an `Origin` that is neither the gateway's own
  nor listed gets `403` before the upgrade. Native clients send no `Origin` and are unaffected.
  `*` alone, paths and malformed patterns stop the gateway at startup. The ticket is checked
  first, so a bad ticket is `401` whatever the origin.
- **The C# client keeps one code path with a small transport seam.** `IRelaySocket` (internal)
  has two implementations: `ClientWebSocket` (editor, desktop, mobile; unchanged behavior) and,
  under `UNITY_WEBGL && !UNITY_EDITOR`, the browser's `WebSocket` through
  `Runtime/Plugins/WebGL/RelaySocket.jslib`. WebGL runs C# on one thread: calls start inline
  instead of with `Task.Run`, timers (backoff, call deadlines) use the browser's `setTimeout`, and
  awaits keep Unity's synchronization context. The public API does not change.
- **The Basic sample fetches its ticket with `UnityWebRequest` on WebGL**, where `HttpClient`
  does not work and the client runs on the main thread anyway.
- **Tested in a real browser.** `E2E~/unity/webgl.sh` builds the sample for WebGL and drives it
  in headless Chromium (Playwright's image) against the real gateway. The page and its ticket
  endpoint share one origin; the gateway lists only that origin, and the script checks that
  another origin gets `403` with a good ticket.

**Compatibility.** Additive: a new optional flag, and no change for clients that send no `Origin`.

## Distributed tracing with OpenTelemetry

**Problem.** A slow or failed tool call crosses the agent host, the gateway (policy store,
confirmation store, audit store) and the studio's backend. Metrics say that calls are slow;
they cannot say which stage of which call was slow, or line the gateway up with the backend's
own logs. ARCHITECTURE.md listed tracing as planned.

**Decision.** The gateway emits OpenTelemetry traces, exported with OTLP over HTTP.

- **Why OpenTelemetry.** It is the vendor neutral standard: every tracing backend (Jaeger,
  Tempo, Honeycomb, Datadog, the cloud providers) accepts OTLP, and W3C `traceparent` is what
  agent hosts and backend frameworks already speak. A hand written exporter would mean writing
  OTLP protobuf and batching ourselves, which is far more code than the Prometheus text format
  was. The maintainer approved the dependency.
- **Modules.** `go.opentelemetry.io/otel` (API and W3C propagation), `otel/trace`, `otel/sdk`
  (provider, batching, sampler from the environment) and
  `otel/exporters/otlp/otlptrace/otlptracehttp`. No contrib modules: the HTTP middleware and the
  client span are a few dozen lines in `internal/tracing`, and the contrib `otelhttp` handler
  records URL paths and other values we do not want in spans.
- **Why OTLP over HTTP, not gRPC.** The HTTP exporter sends protobuf with `net/http` to port
  4318, so it goes through the same proxies, TLS setup and egress rules as any HTTPS call and
  needs no gRPC client connection or HTTP/2 tuning. Measured with `go list -deps ./cmd/gateway`:
  the OTLP protobuf package (`go.opentelemetry.io/proto/otlp`) still holds the generated gRPC
  service stubs, so `google.golang.org/grpc` and `grpc-gateway` are linked into the binary all
  the same. The gateway never dials gRPC; the code is dead weight, not an open port.
- **Off by default, nothing when off.** Without `--otel` and without
  `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, no provider is built,
  the gateway uses the no-op tracer and no traceparent is read or sent. `OTEL_SDK_DISABLED=true`
  or `OTEL_TRACES_EXPORTER=none` keep it off even with an endpoint. The standard variables
  configure everything else (`OTEL_SERVICE_NAME`, default `gamewarden`;
  `OTEL_TRACES_SAMPLER` and `OTEL_TRACES_SAMPLER_ARG`; exporter headers and TLS). Spans are
  flushed on shutdown.
- **Spans.** A server span per MCP or dev API request (it joins an incoming `traceparent`), one
  `gamewarden.call` span per tool call with a child span per pipeline stage (admit, validate,
  confirm, reserve, backend, settle, audit), a client span for the signed backend request and a
  span for a relay call. Expected denials are not errors: they carry `gamewarden.outcome=denied`
  and the code, and the span status stays unset. Infrastructure failures (the audit outcome
  `error`: `backend_unavailable`, `outcome_unknown`, `policy_unavailable`,
  `confirmation_unavailable`) set the error status.
- **Propagation to the backend.** The connector adds `traceparent` (and nothing else: no
  `tracestate`, no baggage) to the signed request. The signature covers the method, path with
  query, player, idempotency key, timestamp, key id and body hash, not other headers, so the
  signed bytes do not change and backends verify as before. Incoming `tracestate` and baggage
  are dropped too: they are opaque values chosen by the caller.

**Privacy rules for spans.** A span may carry the tool name (`(unknown)` for a name not in the
manifest, as in metrics), tier, tenant, the outcome and result code, the hex SHA-256 of the
arguments (the audit `args_sha256`), the player id (the audit log already stores it, so this is
parity, not more), the HTTP method, the manifest URL template (never the filled path or query)
and the status code. Never: tool arguments, results or backend bodies, result messages, Go error
text (a transport error can quote the full URL with its query), tokens, tickets, signatures,
idempotency keys, confirmation ids, headers or secrets. A test runs calls with a recognisable
secret value through every outcome and fails if any span name, attribute, event or status holds
it.

**Not done.** Metrics stay on the Prometheus endpoint (`internal/obs`); there is no OTel metrics
or logs pipeline. The auth server, studio and admin endpoints and the store clients (Redis,
Postgres) get no spans: the stage spans already time the store calls on the call path.

**Sampling caution.** A parent based sampler (the SDK default) follows the sampled flag of the
incoming `traceparent`, which the agent sets. An agent can therefore ask for every one of its
calls to be traced. Superseded by "Untrusted traceparent by default" below: the gateway no longer
joins the caller's trace unless told to.

**Compatibility.** Additive: one new flag, off by default, and one extra header on backend
requests when tracing is on. The signed request format does not change.

## A shared client cap from live clients

**Problem.** `--max-clients` counted the clients one process had registered. With several
replicas each one allowed the full cap, and a restart reset the count to zero while the store kept
every client. It could not simply move to Redis or Postgres: nothing ever removed a client, so a
shared counter would only grow and, once at the cap, close registration for every replica for good
(see "Shared link code and registration limits").

**Decision.** The cap counts live clients in the auth store, and the hourly prune removes clients
that are not live. This changes what the cap means: it bounds the clients in use, not the clients
ever registered.

- **Live.** A client is live while it has at least one grant that is not revoked, or while it was
  registered less than the grace period ago. Grants do not expire on their own in the store: a
  grant stays until the player or the studio revokes it, or refresh token reuse revokes it. A
  grant whose tokens have all expired is still listed for the player and still keeps its client.
- **Grace period.** `--client-grace`, default `24h` (`auth.DefaultClientGrace`). A new client has
  no grant until a player consents, and that can take a while: the player adds the connector,
  then goes to the game for a link code or signs in at the identity provider. A day covers that
  comfortably. It is also short enough that a burst of registrations that never link frees its
  slots within a day and one prune. With the defaults (10 an hour per address, cap 10000) filling
  the cap inside one grace period takes about 42 addresses registering without pause, and the
  slots come back a day later instead of never.
- **Prune.** The hourly prune that already deletes expired tickets, codes and tokens also deletes
  clients registered more than the grace period ago with no active grant, in both stores. The
  memory store gains the same `Prune` as Postgres, and `cmd/gateway` runs the loop for it too.
  Nothing breaks when a client goes: tokens point at grants, never at clients, and a pruned
  client has no active grant by definition. Its revoked grants stay until their own retention,
  and token lookups already treat them as not found. Codes carry a client id without a foreign
  key, so the prune deletes the codes of the clients it removes in the same transaction; a code
  that outlived its client cannot be exchanged. There are no foreign keys to clients in the
  schema, and none are added: grants and codes are written without a client row in the store
  tests, and a key would make the prune order matter for nothing.
- **One known race.** A player on the consent page of a client that is older than the grace
  period and has no grant, at the moment the prune runs, can end up with a grant for a deleted
  client. The grant and its tokens keep working (nothing looks the client up after consent), the
  studio list shows it without a name, and the player can revoke it. Starting a new link with that
  client id fails with `unknown client_id`, as for any pruned client.
- **Atomic.** `auth.Store` gains `RegisterClientCapped(ctx, c, limit)`, which stores the client only
  when fewer than `limit` clients are live and returns `auth.ErrClientCap` otherwise, and
  `CountLiveClients`. The check and the insert are one step, so concurrent registrations never
  overshoot. Memory does both under its mutex. Postgres runs them in one transaction that first
  takes `pg_advisory_xact_lock` on a fixed key, with a 5 second `lock_timeout`. An advisory lock
  was chosen over the alternatives: a conditional `INSERT ... SELECT WHERE count < max` lets two
  concurrent transactions both see room under `READ COMMITTED`; `SERIALIZABLE` needs retry loops;
  `SELECT ... FOR UPDATE` on a counter row needs a counter kept in step with grants, revocations
  and the prune. The lock serializes registrations only, which are rare and rate limited, and it
  is released at commit, rollback or a lost connection. Every replica on the same Postgres shares
  one cap.
- **Not strictly a ceiling on live clients.** The lock covers registration, not consent. A client
  past its grace period that is not yet pruned becomes live again when a player consents to it,
  which can take the live count over the cap. Registration then refuses until clients are pruned.
  The cap still bounds what anonymous registration can create.
- **Fail closed.** A store error on registration answers `503 temporarily_unavailable`, as before.
  The cap answers the same `503` with "not accepting new client registrations".
- **Memory store.** It works as before for one process; the cap now also counts clients that the
  process holds, and the hourly prune frees them.
- **Cost.** Each capped registration counts the live clients: one indexed scan of
  `oauth_clients`, with new indexes on `oauth_clients (created_at)` and active grants by
  `client_id`. At the default cap of 10000 that is small, and registrations are rate limited.
- Stores pass new contract cases in `authtest.Run`: the cap holds, a grant keeps a client live and
  the grace period ends, the prune removes only dead clients and their codes, and 20 concurrent
  registrations against a cap of 5 store exactly 5. Without the advisory lock the same case
  stored 9 to 14.

**Tested across replicas.** Two gateway replicas on one Postgres with `--max-clients=5`, 12
registrations from separate containers alternating between them: the first 5 got `201`, the other
7 got `503`. The same 12 sent at once to both replicas: 5 got `201`, 7 got `503`, and the table
held 5 clients.

**Compatibility.** No wire change. `ServerConfig.MaxClients` and `--max-clients` keep their name
and default and now count live clients in the shared store. New optional flag `--client-grace`.
Clients registered before this change that never linked are pruned at the first prune after
upgrade if they are older than the grace period. `auth.Store` gains three methods
(`RegisterClientCapped`, `CountLiveClients`, `Prune`); out of tree stores must add them.

## Untrusted traceparent by default

**Problem.** Tracing (#36) made an incoming W3C `traceparent` the parent of the gateway's server
span on `/mcp` and the dev API. The callers are agents, which are untrusted. A parent based
sampler then follows the agent's sampled flag, so an agent could have every one of its calls
traced, multiplying export volume and cost. The advice to use `traceidratio` did not close it: the
ratio sampler decides by trace id, and while the gateway joined the caller's trace, the caller
chose the trace id, so it could pick ids that always fall inside the ratio.

**Decision.** By default an incoming `traceparent` does not become the parent. The server span
starts a new trace (`trace.WithNewRoot`) with the gateway's own trace id, and carries a span link
to the caller's span context. This is OpenTelemetry's recommendation for a public endpoint: the
gateway's sampler decides alone, and a tracing backend can still connect the two traces through
the link. `--otel-trust-traceparent` (or `GAMEWARDEN_OTEL_TRUST_TRACEPARENT=true`) restores
joining, for deployments where every caller is trusted, such as an agent host the operator runs.
`tracestate` and `baggage` stay dropped either way. The backend still receives a `traceparent`
for the gateway's own span, so a studio backend that traces continues the gateway's trace.

**Compatibility.** A behavior change of an unreleased feature: on main since #36, not in a
release. An agent host that relied on seeing the gateway inside its trace now sees a linked trace,
or sets the flag.

**Tested.** With a `ParentBased(NeverSample)` sampler and an incoming sampled flag, no span is
recorded. With `ParentBased(AlwaysSample)` the server span has a new trace id, no parent, and one
link to the caller's span. The joining behavior keeps its tests behind `TrustTraceparent()`. The
Jaeger example (a trusted caller) sets the flag and still finds its trace by the id it sent.

## OIDC back-channel logout

**Problem.** A grant made through OIDC sign-in at consent (see "OIDC at consent (M3)") lives until
the player or the studio revokes it. Ending the player's session at the studio's identity provider
(IdP), or disabling the account there, left their agents working. A studio had to call
`DELETE /v1/studio/grants` from its own account-disable path to cut them off.

**Decision.** The gateway implements OpenID Connect Back-Channel Logout 1.0 as a relying party. The
IdP POSTs a signed logout token to the gateway, and the gateway revokes the grants that were
consented through an OIDC sign-in by that IdP identity.

- **Opt in.** `--oidc-backchannel-logout` turns it on, only together with `--oidc-issuer` (a start
  error otherwise). Off by default. The endpoint is `POST /authorize/oidc/backchannel-logout`;
  register `<public-url>/authorize/oidc/backchannel-logout` at the IdP as the client's back-channel
  logout URI. Like the other OIDC routes it is always registered and answers 404 while off. Helm:
  `oidc.backchannelLogout`.
- **What is recorded at sign-in.** A logout token names the IdP identity by `sub` and, or, `sid`,
  not by the gateway's player claim (`--oidc-player-claim`, which may be `preferred_username` or a
  custom claim). So when an OIDC sign-in records a grant, the store also records the ID token's
  `iss`, `sub` and `sid` (when present) against that grant: `Store.LinkOIDC`, a new table
  `oauth_grant_oidc` in Postgres (one row per grant, deleted with the grant) and a map in the
  memory store. It is recorded whether or not back-channel logout is on, so turning it on later
  also covers grants made before. An ID token without `sub` is refused at sign-in (OIDC Core makes
  it required), so every OIDC grant has one.
- **What is revoked.** `Store.RevokeOIDC(tenant, issuer, sub, sid)` revokes, in one statement, the
  active grants of the tenant linked to that issuer and:
  - when the token has `sub`: every grant linked to that `sub`, whatever session it was made in;
  - when the token has only `sid`: the grants made in that IdP session.

  Revoking by `sub` when it is present is deliberate. A grant outlives the IdP session it was made
  in, and an IdP does not send a logout token when a session simply times out. If only the session
  named by `sid` counted, disabling an account would miss every grant made in a session that had
  already expired. Logging out of the IdP therefore cuts off all of that person's agents that were
  linked through OIDC sign-in. Revoking is the existing revoke: the grant is marked revoked and its
  access and refresh tokens stop working on the next request.
- **Link code grants are not affected.** A grant consented with a link code has no IdP identity
  recorded, and the logout leaves it alone, even for the same player id. If a player consents with
  OIDC for a (client, resource) that already had a link code grant, the upsert keeps the grant id
  and the grant becomes OIDC linked, because the latest consent was proven by the IdP. A later link
  code consent for that grant does not remove the link.
- **Validation** (spec section 2.6), all of it before anything is revoked: the signature against the
  IdP's JWKS with the same algorithm allow-list as ID tokens (`--oidc-algs`; never `none` or HS),
  through the same go-oidc adapter with its expiry check off because `exp` is optional in a logout
  token; `iss` equals the configured issuer; `aud` contains the client id, and an `azp` naming
  another client is refused; `iat` present, not in the future and at most 5 minutes old (1 minute
  of skew); `exp`, when present, not passed; `jti` present; `events` an object with the key
  `http://schemas.openid.net/event/backchannel-logout` whose value is an object; `sub` or `sid`
  present, as strings; and no `nonce` claim, so an ID token cannot be posted as a logout token.
- **Replay.** `jti` (with the issuer) is claimed in a `studiosig.ReplayStore` for the acceptance
  window plus skew. With `--redis-addr` it is the shared Redis store (prefix
  `gamewarden:replay:oidc-logout:`), so a token is accepted once across replicas; without Redis it
  is per process, like the studio replay cache. The claim happens after every other check and
  before the revoke, so a replayed token revokes nothing.
- **Responses.** `200` on success, also when no grant matched (the identity may have no OIDC
  grants, and saying so would tell an attacker nothing useful but would make the IdP retry for
  nothing). `400` with `{"error":"invalid_request"}` for a bad or replayed token, a missing
  `logout_token`, or a wrong content type. Every response has `Cache-Control: no-store`. Nothing
  but the JWKS (cached by go-oidc) is fetched while answering.
- **Fail closed.** A replay cache error or a store error is never an accept: the answer is `400`
  with `{"error":"temporarily_unavailable"}` (the spec says a logout that failed answers 400), and
  the error is logged. A token whose `jti` was claimed before a store error cannot be sent again;
  the studio can still revoke with `DELETE /v1/studio/grants`.
- **Cost of a public endpoint.** Anyone can POST to it. A token that names an unknown key id makes
  go-oidc fetch the JWKS again, so a flood of forged tokens would turn into a flood of JWKS fetches
  at the IdP. Each client address gets 20 failed logout tokens a minute per process; after that the
  endpoint answers `429` without verifying. A correctly configured IdP never fails, so it is never
  slowed.
- **Not done.** No front-channel logout and no RP-initiated logout: the gateway keeps no IdP session
  to end. There is a short window between recording a grant and recording its OIDC link at sign-in;
  a logout token that lands exactly then does not see that grant.

**Compatibility.** No change unless the flag is set, except that an OIDC sign-in now writes one
more row, and refuses an ID token without `sub`. New route, new flag, new Helm value. `auth.Store`
gains `LinkOIDC` and `RevokeOIDC`; out of tree stores must add them and pass the new `authtest`
cases. `oidc.Result` gains `Issuer`, `Subject` and `SessionID`. Postgres gets a new table through
the existing idempotent migration.

**A failed revoke releases the jti.** The jti is claimed before anything is revoked, so a replayed
token revokes nothing. If the revoke then fails (the store cannot answer), the jti is released
(`ReplayReleaser`: a Redis `DEL`, or a delete from the in-memory map) and the answer is `400
temporarily_unavailable`. Without the release, the provider's retry of the same token would be
refused as a replay while the player's agents stayed linked: fail open for the one thing this
endpoint is for. A jti is never released after a successful revoke.

## Confirmation traces are linked

**Problem.** A tool with `confirm: true` takes three requests: the call that asks
(`confirmation_required`), the player's approval or denial, and the agent's retried call. With
tracing on they were three unrelated traces, and the approve and deny endpoints had no spans, so a
trace backend could not show who waited on what.

**Decision.** Span links tie them together, only when tracing is on.

- When the gate creates a confirmation, the store also keeps the W3C `traceparent` (trace id, span
  id, flags) of the asking `gamewarden.call` span (`ask_trace`). The approve and deny handlers (dev
  API and studio-signed) get a span, `gamewarden.confirm.approve` or `gamewarden.confirm.deny`, with
  a link to that span, and the store keeps its own `traceparent` as the decision (`decision_trace`).
  The retried call's `gamewarden.confirm` stage span links to both. A backend walks ask, decision,
  retried call. Links carry one attribute, `gamewarden.link` (`ask` or `decision`).
- A link, not a parent: the three requests come from different callers at different times, and the
  approval must not join a trace the agent may have chosen.
- The approval span carries tool, tenant, player and outcome (`ok`, `not_found`, `wrong_state`,
  `error`). Never the arguments, the arguments hash or the confirmation id. The studio
  confirmation endpoints now get the front door server span too.
- The span context is kept only when the asking span is recording. With the no-op tracer, or a
  sampled-out call, the store keeps nothing (an empty field in memory, `NULL` in Postgres). The
  value is not secret but serves only tracing, so the confirmation JSON (dev API, studio list)
  never shows it. Repeats of a pending call and idempotent approvals keep the first value.

**Compatibility.** No manifest, signed request or policy change. `confirm.Store` changes: `Gate`
takes the asking span's `traceparent` and `Gate` reports both stored values; `Approve` and `Deny`
take the deciding span's `traceparent` and return the confirmation. Out of tree stores must follow
and pass `confirmtest.Run`. Postgres gets two nullable columns through the existing idempotent
migration (`ADD COLUMN IF NOT EXISTS`).

## Studio portal: a separate service on the admin API

**Problem.** Studio staff manage tools with signed requests from a script. They need a web portal to
publish, stop and watch their tools, with their own logins and roles.

**Decision.** The portal is its own service (`cmd/portal`, planned for M15) that calls the gateway's
signed admin API. The gateway gets no staff logins and no web pages.

- The gateway stays small and faces players. A portal bug cannot take it down, and the portal can
  live on a private network.
- The browser talks only to the portal. The portal checks the person's role, then signs the call with
  the game's admin key, which never reaches the browser. One portal can hold several games.
- M14 adds what the portal's screens need and the gateway did not offer: `/v1/studio/admin/*` (linked
  agents of every player, recently active players, connected game clients, calls per tool), reading
  any manifest version, and checking a manifest without publishing it.
- Players and usage are computed from the audit table for a short window (at most an hour and a day)
  instead of being kept as counters. Over a day at 100 calls per second the usage query took about 2
  seconds on a laptop. If that is too slow for a pilot, counters come next.

**Compatibility.** No manifest, signed request or policy change, and no change to existing endpoints.
Three store interfaces grow, and their contract suites cover the new methods: `auth.Store`
(`AllGrants`), `audit.Store` (`ActivePlayers`, `Usage`) and `relay.Bus` (`Keys`). Postgres gets one
index on `oauth_grants` through the existing idempotent migration. While replicas of two versions run
together, game clients connected to an old one are missing from the client list until it is replaced.

## Portal sign-in: provider accounts, invites and sealed keys

**Problem.** The portal can stop a live game's tools and holds every game's admin key. It must know
who a person is without trusting anything they can choose themselves.

**Decision.**

- A person is the issuer and subject of a verified ID token. The email is shown, never matched: it can
  change, be reassigned, or be unverified. The sign-in reuses the gateway's OIDC flow
  (`internal/auth/oidc`).
- Nobody gets in by having an account at the provider. An admin creates an invite link that works once
  and for 72 hours, and access comes with the invite. The first admin uses
  `GAMEWARDEN_PORTAL_SETUP_CODE`, which stops working once there is any staff.
- Whoever has the code of a link can use it. So it is in the fragment of the link (`/#/join/CODE`), which
  a browser never sends, and then in the body of a request. No access log on the way has it.
- A session counts only as long as the portal uses the provider it came from. Moving to another provider
  signs everybody out.
- Roles are given per game or for all games. Managing staff, games and the log counts only for all
  games, so the admin of one game cannot widen their own access. The last admin cannot be removed.
- Sessions live in the database as hashes, end after 12 hours or an hour without use, and read the
  person's access on every request, so a change or a block works at once. Requests started by another
  site are refused.
- A new gateway address needs the admin key again. The signature does not name the host, so a request
  signed for a wrong address could be passed on to the real gateway.
- Admin keys are encrypted with AES-256-GCM, bound to the game, under a secret that is only in the
  environment. A stolen database alone gives no key.

**Compatibility.** A new service. Nothing changes in the gateway. No new Go dependency.

## Portal local accounts: a password, an authenticator app, and no mail

**Problem.** A small studio may have no identity provider. The portal can stop a live game's tools, so a
stolen password alone must not be enough, and a forgotten one must not need a mail server.

**Decision.**

- Local accounts are off by default (`--local-accounts`). They work next to an identity provider or
  without one. When they are switched off again, their sessions stop at the next request.
- Everybody with a password needs a code from an authenticator app (TOTP, RFC 6238). The account is
  created only after a first code, so nobody can lock themselves out while joining. Each code works
  once, also across replicas. Ten recovery codes, each usable once, stand in for a lost phone.
- Passwords are stored as PBKDF2-HMAC-SHA256 with 600,000 rounds, from the Go standard library.
  Argon2id is stronger against graphics cards but needs a new dependency. The stored text names the
  method and the rounds, so it can change later. The app's secret is encrypted like the admin keys.
- Five wrong tries lock the account for 15 minutes. A try is counted before anything is checked, so
  parallel guesses do not help. The answer is the same for a wrong address, password, code and a
  locked account. At most half of the processors, and at least one, hash passwords at a time.
- An admin makes a reset link: once, for 24 hours. It replaces password, app and recovery codes, lifts a
  lock and ends every session. For an only admin who is locked out, the operator runs
  `portal --reset-link EMAIL` with the same settings. Both are in the staff log. Changing the password or
  blocking the person ends an open link.
- An invite or reset link is checked against its maker when it is used. It stops working when the maker is
  blocked, or when it would now give more than the maker has, for example after a promotion.
- Nobody checks the email address of a local account. So it cannot be the one of somebody who is active,
  takes plain ASCII only, and the staff list marks these accounts.
- `--public-url` must be https, except on a loopback address.
- The QR code is drawn in the page by our own encoder, about 200 lines, instead of an npm package.

**Limits.** Somebody who can reach the portal and knows an address can keep that account locked. The
portal belongs on a private network, open sessions go on, and a reset link lifts the lock. A flood of
sign-ins can keep password sign-in busy, so give the proxy in front a rate limit per address. A person
who may reset an account can sign in as it until its owner notices, so give staff management with care.

**Compatibility.** `--oidc-issuer` is no longer required when `--local-accounts` is set. No new dependency.

## Portal roles: a studio's own, never above their maker

**Problem.** The four ready-made roles do not fit every studio. But whoever can hand out roles could hand
themselves everything.

**Decision.**

- A role is a name and a set of permissions. It is read on every request, so a change works at once for
  everybody who has it. Seeing the game is always part of it.
- Nobody can give a role, change or reset a person, or make or change a role that holds a permission they
  do not have themselves. Permissions for the whole portal count only in a role for all games.
- A role that a person or an open invite has cannot be deleted.
- The ready-made roles stay and cannot be changed.

**Compatibility.** The ready-made roles work as before.

## Portal pages: React, and nothing else in the browser

**Problem.** The portal needs forms, dialogs and later a tool editor. Until now no npm package
shipped to anybody.

**Decision.** A React app in `web/portal`, written in TypeScript and built by Vite.

- Shipped to staff browsers: `react`, `react-dom` and its `scheduler` (MIT), about 72 KB compressed.
  Their notices are in the image as `/web/licenses.md`.
- Only for the build: `vite`, `@vitejs/plugin-react`, `typescript` and the two React type packages.
  They are pinned with a lock file and run only inside the image build.
- No component kit, router or state library. The browser has dialogs and form checks of its own.
- The policy header allows files from the portal only: no inline script, no other site.
- The pages decide what to show, never what is allowed. The server checks every call.
- `examples/portal/check.sh browser` clicks through every screen in Chromium and checks accessibility,
  light and dark, on desktop and phone sizes. It reuses the site audit's Playwright and axe.

## Portal monitoring reads through a fixed list

**Problem.** The monitoring pages need data from the gateway's admin API, which can also change
things. The browser must reach only what the person's role allows.

**Decision.**

- The portal maps eight names (`tools`, `usage`, `activity` and so on) to gateway endpoints, each with
  the parameters it accepts. Nothing else can be reached through it, whatever the browser sends.
- A refused admin key at the gateway is answered with 502, never 401: 401 means that the person's own
  session ended.
- Nothing is copied into the portal's database. The pages ask the gateway each time and refresh every
  30 seconds while they are visible.
- An export holds at most 5,000 events and is written to the staff log. Values that a spreadsheet
  would run as a formula are escaped, because player ids come from outside.

**Limits.** The gateway's admin API has no latency or backend health yet, so the pages show failed calls
only. Those are in the metrics (`docs/RUNBOOK.md`).

**Compatibility.** No change in the gateway.

## Portal drafts: publish what was reviewed, over what was compared

**Problem.** Several people change one game's tools. The gateway stores every upload and makes it live
at once, so a second upload silently undoes the first, and nobody can review before players are
affected.

**Decision.**

- A draft is a whole manifest in the portal's database. The gateway validates every save, so there is
  one validator and a draft always fits the gateway it is for.
- A save and a publish name the revision the person has seen. When it is not the current one, the
  answer is 409. The same goes for publishing when another version went live since the draft was
  compared: the person compares again first. There is no automatic merge.
- Publishing holds a lock per game in the portal's Postgres, across replicas. When the gateway's
  answer gets lost, a second try finds the same content live and finishes the draft without a second
  version.
- `approval` is a setting per game, off by default. With it, nobody who edited a draft can publish it,
  so the second person is the one who publishes. Only a person who manages games can change it, and
  that is written to the staff log.
- Stopping and rolling back never wait for a second person. Every version a gateway holds has been live
  before, and an incident cannot wait.

**Limits.** An upload made directly to the gateway, outside the portal, does not take the lock. One
that lands within the moment between the check and the upload is replaced, and stays in the list of
versions. The form refuses manifests with whole numbers above 2^53, which a browser cannot keep
exactly; upload a file for those.

**Compatibility.** No change in the gateway.

## Portal changes: looked at again, finished, and in the log

**Problem.** A change can wait: for its body, for another publication, or for a gateway. A person who was
blocked meanwhile still got it through. And whoever closed the browser at the right moment made a change
that the staff log did not have.

**Decision.**

- The person is looked up again right before every change, after everything it waited for.
- From then on it does not stop when the browser leaves. That goes for calls to a gateway, for the
  portal's database and, on the gateway, for uploads, rollbacks, switches and revoked agents.
- A gateway that refuses (`4xx`) has done nothing. After anything else but success the portal cannot know.
  It says "this may have happened", and the staff log has the change with that note.
- A person can change somebody's access only if they may give both the old and the new one at that moment.
  The store checks it in the same transaction.

**Compatibility.** The portal is not released yet. Nothing changes for callers of the gateway.

## Portal limits: nobody can take the stop button from the others

**Problem.** Stopping a tool must work in an incident. Each request to a gateway takes a place in its
memory of used requests for 10 minutes, and when that is full stopping fails for everybody. One person
with the smallest role could fill it. Large documents from one gateway could use up the portal's memory,
and drafts its database.

**Decision.**

- Each person can read 600 times and change something 120 times a minute, counted apart, and save 120
  drafts an hour. People do not reach this by clicking.
- Answers above 64 KiB, and drafts, need one of eight places: at most two for one person and four for one
  game. A request without a place after 10 seconds gets "busy". Stopping, cutting off an agent, rolling
  back and publishing need none.
- Publishing waits for its own game only, so a gateway that hangs does not hold up the others.
- In the gateway's own memory of used requests, reads get three quarters of the room. Its queries for
  staff take turns and use at most a quarter of the database connections, because a summary reads every
  event of a day, over the connections that players' calls need.

**Limits.** The counts are kept by each replica of the portal, in memory.

**Compatibility.** A studio that signs its own reads with the admin key gets `503` after 75,000 of them in
10 minutes instead of 100,000. With Redis there is no such cap.

## Manifests in YAML have limits

**Problem.** An alias in YAML repeats a part of the document without repeating its text, so a small file
can stand for more than a gateway's memory. Deep nesting costs a lot of time and memory too. Sending a
manifest takes the admin key, but in the portal everybody who may write a draft does it, and the gateway
that reads it serves the players.

**Decision.**

- A YAML manifest can have 50,000 values, which is about 1,000 tools, 20 levels of nesting (a manifest
  needs 6), and 1 MiB with every alias written out. Aliases keep working.
- The YAML library panics on some broken documents. That is an error like any other now.
- An upload in YAML can have 256 KiB. JSON has none of these problems and may still have 1 MiB.
- The gateway reads one uploaded manifest at a time. The next waits up to 10 seconds, then gets `503`.
- A broken manifest gets the first 50 problems and the number of the others.

**Compatibility.** A YAML file above the limits is refused with the reason: by `gwctl validate`, at start,
and on upload (`422`). Everything the examples and tutorials do is far below them.

## Before anybody is known: small headers, and turns for large bodies

**Problem.** The gateway answers strangers, so it has to take in a request before it knows who sent it.
Go allows 1 MiB of headers for each connection, and the front door kept up to 1 MiB of body. That is a
lot of memory for somebody nobody knows yet.

**Decision.**

- Headers can have 32 KiB, on the gateway and the portal. More gets `431`.
- Of each body the first 64 KiB are taken in at once. Eight requests at a time may have more. The next
  waits up to 5 seconds, then gets `503`. Calls to tools are far smaller.
- A signature covers the body, so an upload has to come in before it can be checked. Uploads have four
  places of their own, and only a request with a key id that exists gets one.
- The portal takes 8 KiB from people who are not signed in, and looks at the session before the body.

**Limits.** This bounds the cost of one connection, not their number. That is the job of the proxy in
front.

**Compatibility.** A client that sends more than 32 KiB of headers, or more than eight large bodies at the
same moment, is refused. No known MCP client does.

## A call that may have happened counts

Reverses the release rule of "MCP results: structuredContent, outputSchema, cancellation".

**Problem.** A call that was cut off gave back its daily cap and its approval and started no cooldown.
The old entry accepted an overshoot of "at most the amount of the cut off calls", which is not a fixed
limit. Also, only a timeout or a cancel was seen as unknown. A dropped relay socket, a cut answer and a
`5xx` told the agent "nothing was changed", although the game may have acted.

**Decision.**

- A call that may have reached the game counts: the daily cap is kept, the approval is used and the
  cooldown starts. The result is `outcome_unknown`, the audit event has the outcome `error`.
- A call that certainly did not happen does not count: nothing was sent (`backend_unavailable`), or the
  game refused it (`4xx`, or a relay result with `ok: false`). Every other `error` or `denied` event
  releases too.
- The certain cases are the marked ones. A connector wraps `connector.ErrNotSent` when it knows that
  nothing left the gateway. For HTTP that is an error before there was a connection. Every other error is
  unknown, so a new kind of error is on the safe side until somebody decides otherwise. The full table is
  in [PROTOCOL.md](PROTOCOL.md#when-a-call-counts).
- A `5xx` is unknown. A game can fail after it has committed, and a proxy in front of it answers `502` or
  `504` for a game that acted. A game that knows it did nothing answers `4xx`.
- A read tool cannot act, so a failed read is `backend_unavailable` and never counts.

**Considered.** Let the call to the game finish apart from the caller, and settle on the real result. It
stops hanging up, but a timeout, a cut answer and a dropped socket still need this rule, so it would be
one more mechanism and not a replacement.

**Cost.** A game that fails with `5xx` uses up its players' caps and approvals. That is the price of not
running an irreversible action twice.

**Compatibility.** No format changes. Agents see `outcome_unknown` where they saw `backend_unavailable`
for `5xx`, redirects, cut answers and lost relay sockets on action tools. While old and new replicas run
side by side, each applies its own rule to the calls it serves.

## Every attempt counts, and a player's decisions are audited

**Problem.** A call to a tool that does not exist, or outside the grant, was free: it did not count against
the rate limit. Over MCP the SDK answered it before the gateway saw it, so it was not in the audit log
either. The log also said what agents did, but not who approved a call or linked an agent.

**Decision.**

- Admit is the first step for every attempt. A name that is not in the manifest, a sensitive tool and a
  tool outside the grant all count as a read of an unknown tool. So over MCP a hidden tool and one that
  does not exist get the same answers: the protocol's unknown tool error, and `rate_limited` once the
  budget is used up. A kill switch for a hidden tool shows in no answer either. The audit event has the
  real name and the reason (`tier_disabled` or `scope_insufficient`).
- A call stopped by a kill switch still costs no budget. The game stopped it, not the agent.
- Events, metrics and spans use `(unknown)` for a name that is not in the manifest, never the name itself.
  Before, metrics said `unknown`, which a manifest may use as the name of a real tool. It cannot use
  parentheses.
- Approvals, denials, links and their end are audit events with the tier `player`. A repeat of the same
  decision changes nothing and is not another event. They sit next to `admin`:
  `audit.NotCalls` lists the tiers that are not calls, and whoever counts calls or active players leaves
  them out.
- The change and its event both happen when the caller hangs up in between.
- When the store's answer to a decision gets lost, the same decision is tried once more. That changes nothing twice,
  and its answer says how things are. It is then recorded, although an earlier tap may have been the one that
  counted: one event too many is better than an approval that nobody can find. When the second answer is lost too, or
  is a refusal because the agent used the approval in between, the event says `player.approve.(unknown)` with `outcome_unknown`, and the player gets the error.

**Compatibility.** No format changes. Dashboards and alerts that select `tool="unknown"` need
`tool="(unknown)"`. While old and new replicas run side by side, an old one shows the new events correctly
in the feeds, but counts them as calls in the usage and active player views. That ends with the upgrade.

## Kill switches are recorded in Postgres

**Problem.** Switches were only in Redis, and the runbook called Redis safe to lose. A restart of a Redis
without persistence silently started every tool that staff had stopped in an incident.

**Decision.**

- Redis still answers every call, so a switch acts on every replica on the next one. Postgres has the
  lasting record (table `kill_switches`), one per tenant. A change is made in both, under a lock in
  Postgres that all replicas share, or it fails with `503`.
- The set in Redis has a mark that says it is complete. The same script that checks the switches checks the
  mark. When Redis lost the set, the mark is gone too, so the script refuses, and the gateway writes the
  recorded switches back before it lets the call through. So a stopped tool does not run after Redis
  lost its data. If Postgres cannot be read then, the answer is `policy_unavailable`.
- Every 5 seconds and at start the two are compared. **A switch that is on in either place is on in both
  afterwards.** That takes over the switches of an earlier version, and repairs a Redis that came back with
  an old copy (an old snapshot, or a failover to a replica that was behind). Until that comparison, up to
  5 seconds or as soon as Postgres answers again, a tool that was stopped after the copy was made can run:
  the old copy has its mark.
  The price: a switch can come back on, never off, by itself.
- With the in-process policy store the record is right: it is read at start and every 5 seconds.
- Without Postgres nothing changes, except a warning at start. Redis then needs persistence and
  `noeviction`. The gateway cannot tell a lost set from an empty one without a second place to look.
- The dev API can set a switch without a tenant. It is not recorded.
- The Helm chart refuses more than one replica without a Redis address.

**Considered.** Close the 5 seconds with a version number in both places. A gateway would have to know the
latest number without asking Postgres on each call, so a replica that has not heard of the last change
would still trust the old copy. That is more machinery and still a gap.
Check Postgres for every call. That adds a query to each call and makes Postgres a part of
the hot path. Require persistence of Redis: the gateway cannot check it on managed services, and a
failover can still lose the last write.

**Compatibility.** The table is made at start. During a rolling upgrade old and new replicas obey each
other's switches at once, because both use the same set in Redis. A
switch that a replica of 0.5.1 turns **off** comes back on, because the record still has it: turn switches
off after the upgrade is done. The same holds after going back to 0.5.1 and upgrading again.

## Manifest rules for counted amounts and URLs

**Problem.** The validator accepted two kinds of manifest that do not do what they seem to: a counted param
without a lower limit or that can be left out, and a placeholder in the query of `http.url`, where a value
was not encoded as one value.

**Decision.** The param named by `amount_param` needs a `min` of 0 or more and must not be `optional`.
`http.url` must not contain `?` or `#`: params outside the path become the query of a `GET` or `DELETE`
already, encoded one by one.

**What is already in use keeps running.** An upgrade must not stop a gateway or take its tools away. So the
new rules are errors for what is new (`gwctl validate`, `POST /v1/studio/manifest/validate`, uploads, and
rollbacks, which validate again as before) and warnings for the stored active manifest and for the file a
gateway starts with. Every older rule is an error everywhere, as before.

**The gateway does not rely on the rules.** On every call, whatever the manifest says: a counted amount that
is missing or negative is `invalid_arguments`, `Reserve` refuses a negative amount in every store and a
large one cannot overflow, and a placeholder in a query is encoded as one value.

**Considered.** Refuse such a manifest at start: a rolling update would stop at the first pod, but a
gateway that restarts for another reason would not come back. Rewrite it: the studio, not the gateway,
knows what the tool should do.

**Compatibility.** A manifest that breaks a new rule cannot be uploaded or rolled back to until it is
changed. Agents that left out an optional counted amount now get `invalid_arguments`.

## Preflight says what it did not check

**Problem.** A check of a whole setup is only useful if a good result means that something was checked.

**Decision.** `gwctl preflight` never reports a check that did not run as `pass`. It is `review`, or `fix`
when its address was given.

- It reports a provider that does not announce S256 as `review`, because the gateway accepts such providers.
- It never sends an action, so a repeated idempotency key must be tested by hand.
- The backend checks are the same code as in `test/conformance`.

**Compatibility.** Additive. The gateway does not change.

## The portal's secret can be replaced in place

**Problem.** One secret seals every game's admin key and every authenticator secret in the portal's
database. Replacing it has to work with several replicas, after an interruption, and backwards.

**Decision.** The design is in [portal-next-contracts.md](design/portal-next-contracts.md), part B1.

- A sealed value carries the id of its key. Values without an id keep working.
- The portal reads with two secrets, `GAMEWARDEN_PORTAL_SECRET` and `GAMEWARDEN_PORTAL_SECOND_SECRET`. The
  database holds the id of the key that may write. The portal writes with that one if it has it, and with
  the first otherwise. A replica without that key can still read, but cannot store a sealed value.
- `portal --reseal` makes the first secret the one that writes, and encrypts again what is stored. It can be
  repeated.
- An edit of a game without a new admin key keeps the stored key, and only for the stored address.
- A value that no secret opens stops `--reseal`. When its secret is lost for good, an operator can accept
  the exact number of such values. They stay as they are.

**Limits.** Replacing the secret does not make a leaked admin key safe. After a leak, rotate the admin
keys at the gateways too. A database backup needs the secret of its time.

**Compatibility.** A build without key ids cannot open values stored by a build that has them. The portal
has not been in a release yet, so this concerns only builds from `main`.

## A draft may break a rule that is newer than its tools

**Problem.** A gateway goes on serving a manifest that breaks a rule added later, but refuses it as an
upload. A portal draft starts as a copy of the live tools, so it was refused too, and staff could not open
the tools in order to correct them.

**Decision.** `POST /v1/studio/manifest/validate?draft=1` forgives the same rules as the manifest in use and
lists them in `problems`. The portal checks drafts with it. Uploads and rollbacks do not change: they keep
every rule. The draft page names each tool to correct, in the words of the form.

**Compatibility.** An older gateway ignores `draft` and does not have the rules. An older portal does not
send it: there, download the live version, correct the file and upload it.

## The portal's metrics name nobody

**Problem.** An operator has to notice failed sign-ins and gateways that do not answer. Staff, players and
games must not appear in a monitoring system for that.

**Decision.**

- Metrics have a listener of their own, `--ops-addr`. The address that staff open has none.
- Labels are fixed words, route patterns and status codes. The log names the game that an alert is about.
- A sign-in code that the provider refuses counts as failed, not as a provider that is down. For that,
  `internal/auth/oidc` has `ErrCode`, a kind of `ErrExchange`.
- The gateway's alerts leave out jobs and deployments with `gamewarden-portal` in the name, and the portal's
  alerts take exactly those.

**Compatibility.** The portal now also listens on `127.0.0.1:9091`, and does not start if that port is
taken. `--ops-addr=` turns it off.

## A draft's limits are tried on recorded calls

**Problem.** Staff choose a cap or a cooldown without knowing whom it would stop.

**Decision.** The design is in [portal-next-contracts.md](design/portal-next-contracts.md), part C.

- `POST /v1/studio/admin/limits/preview`, signed with the admin key, replays audit events under other limits
  and answers with totals. It names no player, changes nothing and stores nothing new.
- A call counts when the gateway kept its reservation: `ok`, or `error` with `outcome_unknown`. The order is
  that of the policy store: cooldown first, then calls a day in UTC. A refused call uses nothing.
- Range, time and memory are bounded, and one preview runs at a time in each process. A partial answer says
  that it is one.
- Staff queries have at least two turns when the pool has 4 or more connections. Before, a pool of 4 to 7
  had one.

**Limits.** Amounts a day are not covered, because the audit store keeps only a hash of the arguments. That
rule stays. Calls that were refused at the time are counted, not judged. Calls that were cut off before the
gateway kept their caps are judged like later ones, so numbers for that time can be slightly too high.

**Compatibility.** Additive. An older gateway answers 404, and the portal says that it is too old.

## YAML is read as it is written, or refused

**Problem.** The YAML library changes some values without an error. Where a whole number belongs, `1.9` became 1 and `.5`
became 0, also in quotes. `017` became 15, the text `1.10` became `1.1`, and everything after a second `---` was left out.
A limit could be another one than somebody typed. The portal's comparison shows what is stored, but one has to notice it.

**Decision.** A number is written in digits only, and a file has one document. Everything else is refused with its line:
by `gwctl validate`, in uploads and in drafts. It is one rule for every number, also for forms such as `1_000` that would
be read as meant, because a rule without exceptions is easy to remember. An empty number is refused
too: it means "no limit", and looks like a limit that somebody forgot to fill in.

**Considered.** Another YAML library: each has its own surprises. Comparing the result with the text: it needs the same
list of special cases.

**Compatibility.** Only files in YAML are affected. A gateway that starts with a file that breaks the rule goes on as
before, with a warning. Versions that are stored are JSON already.

## Limits for the whole game, and daily totals without players

**Problem.** Every daily cap is per player. Many players, or one person with many accounts, can change a game's economy
while each of them keeps the limits. Nobody can see it either, because the audit log has calls and no amounts.

**Decision.** `caps` gets `game_per_day_calls` and `game_per_day_amount`, claimed in the same atomic step as the limits per
player. A tool can say with `economy` what it brings into the game or takes out of it. The gateway keeps one total for
each tool and day, without players. Details: [game-economy.md](design/game-economy.md).

**Considered.** Amounts in the audit log: simple, but the log promises to hold no arguments. Totals as the limit: they are
written every few seconds, so parallel calls could pass it. A limit for the game without one per player: one player could use
up the day for everybody, so it is refused,
and the one for the game is at least 10 times as large. Limits for the game on `relay` tools: the player's own client would decide
what counts for everybody.

**Compatibility.** The new fields are optional, and manifests without them work as before. A gateway of an earlier version
refuses a manifest that has them. So update every gateway first, then the portal, and then publish the first manifest
that has them. Going back is the other way round: first a manifest without them, then the portal, then the gateways.

## Groups and seasons change limits, and the more specific one counts

**Problem.** Every player has the same limits, and a limit for an event has to be changed back by hand. A studio also cannot
say what agents do to staying and spending.

**Decision.** A tool can have other limits for groups of players and for a time. The studio's server says who is in a group,
never the agent or the game client. For each number the first that is set counts: the season for the group, the group, the
season, the tool. Only a season that is stricter than the tool also holds for groups it does not name. When the group is not known because a store fails, the call is refused. `gwctl compare` joins the
studio's own numbers with who used an agent, on the studio's computer and without a key. The strict limit belongs in `caps`, because a
player the gateway was not told about gets it. Details:
[groups-seasons-comparison.md](design/groups-seasons-comparison.md).

**Considered.** The season before the group: an event would raise the limits of new accounts too, which are the ones a studio
wants to hold back. Payments in the gateway: it does not need them, and would have to protect them.

**Compatibility.** As above: optional fields that an earlier gateway refuses.
