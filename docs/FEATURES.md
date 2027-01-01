# Features and components

New here? Start with the [overview](get-started/overview.md), the [quickstart](get-started/quickstart.md) and [how a call flows](concepts/pipeline.md).

What is built today and where it lives in the code. The roadmap is in [ROADMAP.md](ROADMAP.md).

| Piece | Where |
|---|---|
| Manifest loader and validator, JSON or YAML (strict, reports all problems at once) | `internal/manifest` |
| Limits for the whole game: calls and amounts a day for all players together, claimed with the player's ([tutorial 19](tutorials/19-see-and-limit-the-economy.md)) | `internal/policy` |
| Daily totals: what each tool brings into the game's economy or takes out, without players (memory or Postgres, `--economy-retention`) | `internal/economy`, `internal/economy/pgstore` |
| Other limits for groups of players and for a season, groups set by the studio's backend ([tutorial 20](tutorials/20-limits-for-groups-and-seasons.md)) | `internal/groups`, `internal/core` (`CapsAt`) |
| Comparison of players with and without an agent, on the studio's computer: `gwctl agent-players` and `gwctl compare` ([tutorial 21](tutorials/21-compare-players-with-and-without-an-agent.md)) | `internal/compare`, `cmd/gwctl` |
| Policy: rate limit counted before validation, daily caps with reserve/settle, cooldowns, disabled sensitive tier | `internal/policy` |
| Request signing (HMAC-SHA256, timestamp, idempotency key), usable by Go backends | `pkg/agentsig` |
| REST connector (level 0) with path, query and JSON body mapping | `internal/connector` |
| Audit events with hashed arguments | `internal/audit` |
| Call pipeline: lookup, admit, validate, reserve, call, settle, audit | `internal/gateway` |
| Dev HTTP API around the pipeline | `internal/httpapi`, `cmd/gateway` |
| Player confirmations for tools marked `confirm` (approve or deny, single use, memory or Postgres) | `internal/confirm`, `internal/confirm/pgstore` |
| Policy store in Redis (shared across replicas, fails closed) and kill switches, recorded in Postgres so they outlive Redis | `internal/policy/redisstore`, `internal/policy`, `internal/policy/pgswitch` |
| Studio kill switch API: switch a tool, a player or the game off and on, audited (admin-signed) | `internal/switchapi` |
| MCP endpoint: tools from the manifest, one server per authenticated request, sensitive tools hidden | `internal/mcpserver` |
| OAuth 2.1 resource server and embedded authorization server (PKCE, DCR, link tickets, consent, grants, revocation) | `internal/auth` |
| OIDC sign-in at consent: discovery, PKCE, nonce, signature check with go-oidc, sealed session cookie, claim to player mapping | `internal/auth/oidc`, `cmd/gateway/oidc.go` (confidential or public client with `--oidc-public-client`) |
| Versioned manifests: upload, list, roll back, hot swap, replica sync (admin-signed, memory or Postgres) | `internal/manifeststore`, `internal/manifeststore/pgstore` |
| Studio key rotation: key sets, key files, reload on SIGHUP | `internal/studiosig` |
| Optional batched audit writes: bounded queue, one `COPY` per batch, drop-and-count overflow, drained on shutdown (`--audit-queue`) | `internal/audit` (`Batcher`), `internal/audit/pgstore` |
| Activity feed: what a player's agents did, player and admin views, retention (memory or Postgres) | `internal/activity`, `internal/audit/pgstore` |
| Manifest CLI | `cmd/gwctl` |
| Shared studio replay cache: a signed studio, admin or logout request is accepted once across every replica (Redis), fails closed | `internal/studiosig`, `internal/studiosig/redisreplay` |
| Shared link code and registration limits per client address (Redis sliding window, fails closed) | `internal/auth`, `internal/auth/redislimit` |
| OAuth client cap over live clients, shared through the auth store, with a grace period and pruning (`--max-clients`, `--client-grace`) | `internal/auth`, `internal/auth/pgstore` |
| OIDC back-channel logout: a logout token from the identity provider revokes the agents the player linked through sign-in (`--oidc-backchannel-logout`) | `internal/auth`, `internal/auth/oidc` |
| Distributed tracing with OpenTelemetry (off by default, `--otel`): a span per pipeline stage, the signed backend call and relay calls, linked confirmations, no arguments or secrets in spans, untrusted `traceparent` by default (`--otel-trust-traceparent`) | `internal/tracing`, `internal/gateway`, `internal/confirm` |
| Studio portal: a website for staff with sign-in through OpenID Connect or local accounts with an authenticator app, a role for each game, own roles, monitoring, stops, drafts, publishing and rollback, optional second person, staff log ([tutorial 13](tutorials/13-run-the-studio-portal.md)) | `cmd/portal`, `internal/portal`, `web/portal` |
| Staff endpoints, signed with the admin key: linked agents of any player, active players, connected game clients, calls per tool, any manifest version, and a check without publishing | `internal/adminapi`, `internal/manifeststore` |
| Redis with a password, an ACL user and TLS (`--redis-username`, `--redis-tls`, `--redis-tls-ca-file`) | `cmd/gateway` |
| Go-live check of your Helm values (`make golive-check`) | `deploy/helm`, [checklist](guides/go-live-checklist.md) |
| Relay browser origins for Unity WebGL (`--relay-allowed-origins`) | `internal/relay` |
| Stdio bridge for desktop MCP clients | `cmd/gwbridge`, `internal/bridge` |

Optional sign in with the studio's own OIDC identity provider at the consent page (`--oidc-issuer`; see [the design](design/oidc-consent.md) and the [runbook](RUNBOOK.md#sign-in-with-your-identity-provider-oidc)). Set `--postgres-url` to
keep clients, grants and approvals across restarts.
With `--dev-auth` (the compose demo) the dev HTTP API and the MCP endpoint take the player from a
header and must stay on loopback.

Pilot control: `--max-scope coach` makes the whole gateway read only whatever players granted, and `--max-body` caps request bodies at the front door.

Also built: the relay for client-authoritative games (`internal/relay`, protocol 1.1 with limits, deadlines and backpressure, see [PROTOCOL.md](PROTOCOL.md); a C# reference client for Unity in `examples/unity-relay-client`), metrics and health on a separate ops listener (`internal/obs`), an SSRF-safe connector, a Helm chart, a runbook and a load tool.

## OAuth flow

Without `--dev-auth`, `/mcp` needs a bearer token. An MCP client discovers everything itself:

1. `GET /.well-known/oauth-protected-resource/mcp`, then `/.well-known/oauth-authorization-server`.
2. `POST /register` (dynamic client registration), then `GET /authorize` with PKCE S256 and `resource=<public-url>/mcp`.
3. The player is on the studio's site, logged in. The studio backend calls
   `POST /v1/studio/link-tickets` signed with `agentsig` (player in `X-AG-Player`) and shows the
   player a short code. The player types it on the consent page and picks **coach** or **operator**.
4. The client exchanges the code at `POST /token`, then refreshes with rotation.

The game's own UI uses signed studio endpoints for the player's side: list and revoke linked
agents (`/v1/studio/grants`) and approve or deny a pending confirmation
(`/v1/studio/confirmations`). The studio's own tooling manages the manifest through
`/v1/studio/manifest`, signed with a separate admin key. See `docs/PROTOCOL.md`.

Flags: `--public-url` (issuer, default `http://127.0.0.1:8080`), `--studio-key-id` (secret is
`GAMEWARDEN_SIGNING_SECRET`), `--studio-keys-file` and `--admin-keys-file` (extra keys for rotation,
reloaded on SIGHUP), `--admin-key-id` (secret is `GAMEWARDEN_ADMIN_SECRET`), `--manifest-poll`
(how often replicas pick up a manifest change, default 15s), `--register-per-hour`, `--max-clients` (live clients, shared through the auth store), `--client-grace`, `--client-ip-header`, `--ops-addr` (loopback `/healthz`, `/readyz`, `/metrics`, default `127.0.0.1:9090`). The scripted end to end test is `test/conformance/auth_test.go`.
With `--postgres-url`, clients, grants and approvals are kept in Postgres and survive restarts.
Without it they live in memory, and a restart makes players link again.
