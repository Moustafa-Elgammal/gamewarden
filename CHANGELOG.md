# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and the project follows [Semantic Versioning](https://semver.org). Before 1.0,
the manifest format, the signed request and some protocol details may change in a minor release.
Each such change has an entry in [docs/DECISIONS.md](docs/DECISIONS.md).

## [Unreleased]

## [0.8.0] - 2027-01-01

Limits for the whole game, for groups of players and for a season, and daily totals of what agents do to the economy. The portal
can edit the manifest. All new manifest fields are optional.

**Update in this order: every gateway, then the portal, then publish the first manifest with the new fields below. To go back to
v0.7.0, do it the other way round: first a manifest without them, then the portal, then the gateways.** v0.7.0 refuses a manifest that
has them, and its portal drops them. See the
[runbook](docs/RUNBOOK.md#update-from-v070-and-the-way-back).

### Added

- Limits for the whole game: `game_per_day_calls` and `game_per_day_amount` count all players together. When one is used up, agents get
  `game_daily_call_cap` or `game_daily_amount_cap`. The metric `gamewarden_game_cap_used_ratio` and alerts tell you before that. Such a limit
  is at least 10 times the limit for one player, is not for `relay` tools, and is exact from the next UTC day after the update. It is
  counted in Redis, so give Redis persistence. A call of such a tool goes on when the agent leaves.
- Daily totals: with `economy` in the manifest, the gateway adds up what a tool brings into the game or takes out, for each day and
  without players. They are in the new part **Economy** of the portal and at `GET /v1/studio/admin/economy`, and are kept for
  `--economy-retention` (400 days).
- Other limits for groups of players (`groups`, `caps_by_group`) and for a time (`seasons`). Your backend says who is in a group, with
  `PUT /v1/studio/player-groups`. Put the strict limit into `caps`, and let groups raise it. Groups need Postgres.
- `gwctl agent-players` writes down who used an agent, and `gwctl compare` compares players with and without one. The comparison needs no
  key and no network, so your payments stay on your computer.
- Tutorials [19](docs/tutorials/19-see-and-limit-the-economy.md), [20](docs/tutorials/20-limits-for-groups-and-seasons.md) and
  [21](docs/tutorials/21-compare-players-with-and-without-an-agent.md) show all of this. The city example has a limit for the game.
- In the studio portal, **Edit** next to a tool on the Tools page makes a draft of the change, and **Edit as text** in a draft
  opens the whole manifest as YAML or JSON. Both go through the same checks and roles as before. The pages say what the manifest is.
- `make site-ui` looks at every page of the docs site like a visitor, and presses every copy button. The portal's browser
  check uses the same rules.

### Changed

- A gateway that is told to stop may take longer when Redis or Postgres hang, so that no call is lost. The Helm chart gives it 75 seconds
  now. With plain Docker, use `docker stop -t 70`. A normal stop is as fast as before.
- The docs and the site write the name as GameWarden. Nothing in code, packages, images or settings is renamed.

### Fixed

- With Redis 6.2 and 7.0, a call that the game refused gives its limits and its cooldown back, as with newer versions. Redis 6.2 is
  now named as the oldest supported version, and CI tests with it.
- A call that is given back counts once, also when the connection to Redis breaks at that moment and the gateway repeats the command.
- YAML that would be read as another value is refused, with its line: `cooldown_seconds: 1.9` became 1, `017` became 15, and
  a second document was left out. **Write whole numbers in digits only, and text that looks like a number in quotes.**
  A file that a gateway starts with already keeps working, with `breaks newer rules` in the log. See
  [MANIFEST.md](docs/MANIFEST.md#numbers-in-yaml).
- On a small screen, the portal's message that something worked no longer covers buttons.

## [0.7.0] - 2027-01-01

A new design for the studio portal, and restarts that lose nothing. Games that connect through the relay should
upgrade soon, see "Fixed". With plain Docker, read the step in bold there first.

### Changed

- The studio portal has a new design. **Stop every tool** and what is stopped are on every page of a game, calls
  are shown as bars that can be compared, a refused call looks different from a failed one, and the activity
  page says in words why a call was refused. The portal confirms what worked. On a phone, the
  button that stops a tool stays in view.

### Added

- [Tutorial 18](docs/tutorials/18-run-the-studio-portal-on-kubernetes.md): run the studio portal on Kubernetes with its Helm
  chart, next to a gateway for another example game. `make k8s-portal-check` runs it on a throwaway kind cluster.

### Fixed

- An agent that cancelled a call just while the gateway sent it to the player's game closed the relay socket of that
  game, and cut off other calls on it. The gateway now finishes sending what it has begun.
- With several replicas, a game that was slow to read its relay calls could delay those of other players. Each call is now
  sent on its own.
- The portal no longer says that a tool is on, or that nothing is stopped, when the gateway does not answer any more. It
  says that this is unknown.
- A gateway that stops gives running calls 25 seconds, not 10, to finish and to be recorded. With slow stores
  the audit event of a finished call could get lost. The chart's `terminationGracePeriodSeconds` is 50. **With Docker, set a
  longer stop time yourself**, see the [runbook](docs/RUNBOOK.md#start-and-stop).
- An approval or a denial is recorded also when the answer of the database gets lost. The gateway asks once more, so the
  player's tap usually works too.
- A restart or an update with the Helm charts could lose a few requests, because a pod stopped before the
  cluster had stopped sending to it. Both charts now let a stopping pod answer for 5 more seconds
  (`drainSeconds`, on Kubernetes 1.30 and later), and give it more time to end (`terminationGracePeriodSeconds`).

## [0.6.0] - 2027-01-01

The first release with the studio portal. It also has fixes that matter for every gateway of 0.5.1 or
earlier, so upgrade soon. Read the steps in bold under "Changed" and "Security" first.

### Added

- Studio portal (`cmd/portal`, `web/portal`, image `gamewarden-portal`): staff sign in
  through the studio's identity provider, join by invite link, and have a role per game. It keeps
  each game's gateway address and encrypted admin key, checks the connection, and logs staff actions.
  Per game it shows calls and failures of the last hour, every tool with its state, limits and usage,
  the activity feed with filters and CSV export, and players: recently active, connected game
  clients, and linked agents with a way to cut one off.
  Staff can stop and start a tool, a player or the whole game, and change the tools without a command
  line: draft with a form or a file, compare with what is live, publish, and roll back. A game can
  require a second person to publish. A studio without an identity provider can use accounts with a
  password and an authenticator app (`--local-accounts`), and a studio can make roles of its own. Start with [tutorial 13](docs/tutorials/13-run-the-studio-portal.md) and the
  [runbook](docs/RUNBOOK.md#studio-portal). Chart: `deploy/helm/gamewarden-portal`.
- Endpoints for a studio's staff, signed with the admin key, the groundwork for the studio portal:
  list and revoke the linked agents of any player, recently active players, connected game clients,
  and calls per tool (`/v1/studio/admin/*`). Also `GET /v1/studio/manifest/versions/{id}` to read any
  version and `POST /v1/studio/manifest/validate` to check a manifest without publishing it. Stores
  outside this repository need the new methods of `auth.Store`, `audit.Store` and `relay.Bus`.
- Four more tutorials for the studio portal, with pictures and short videos:
  [handle an incident](docs/tutorials/14-handle-an-incident-in-the-portal.md),
  [change tools](docs/tutorials/15-change-tools-in-the-portal.md),
  [give staff the right access](docs/tutorials/16-give-staff-the-right-access.md) and
  [connect the portal to your studio](docs/tutorials/17-connect-the-portal-to-your-studio.md).
  `examples/portal/media.sh` records the pictures and videos again when the pages change.
- A new design for the project site: a home page that starts with your job, tutorials grouped by what you want
  to do, pictures in your theme, and a page of its own for [performance](https://elgx.me/gamewarden/project/performance/).
- Redis with a password and TLS: `GAMEWARDEN_REDIS_PASSWORD`, `--redis-username`, `--redis-tls` and
  `--redis-tls-ca-file`, and in the Helm chart `redis-password` in the Secret and
  `config.redisUsername`, `config.redisTLS` and `config.redisCASecret`. Off by default, so nothing
  changes for existing deployments. The gateway stops at start when a Redis setting would have no
  effect, or when `--redis-addr` is a URL.
- A one page [go-live checklist](docs/guides/go-live-checklist.md) with every production setting, a
  sample production values file for the Helm chart, and `make golive-check VALUES=my-values.yaml`,
  which checks a values file against it.
- `gwctl preflight` checks a running setup from outside before a first pilot: manifest, backend signature
  checks, public address, identity provider and Redis. It only reads. An address that is given and whose
  checks cannot start is a `fix`, and the last line counts the checks that did not run. The Dockerfile has a
  `gwctl` target. New guide: [Your first pilot](docs/guides/first-pilot.md).
- The portal's secret can be replaced while it runs: `GAMEWARDEN_PORTAL_SECOND_SECRET` and
  `portal --reseal`. If a secret is lost for good, `--reseal --accept-unreadable=N` goes on without the
  values that nothing opens, and deletes nothing. See the
  [runbook](docs/RUNBOOK.md#studio-portal).
- A portal draft of live tools that break the new manifest rules opens, and lists what to correct. For this,
  `POST /v1/studio/manifest/validate` takes `?draft=1`.
- The portal's staff page lists invite and reset links that nobody has used, and removes them.
- The portal serves metrics on `--ops-addr` (default `127.0.0.1:9091`), with alerts in
  `deploy/prometheus/alerts.yaml`. The chart has an ops Service, a ServiceMonitor and
  `networkPolicy.opsFrom`.
- A draft in the studio portal shows how many recorded calls and players its calls a day and cooldowns would
  have refused, over 1, 3 or 7 days. New endpoint `POST /v1/studio/admin/limits/preview`, signed with the
  admin key. Amounts a day are not covered. Stores outside this repository need the new `Calls` of
  `audit.Store`.

### Changed

- `make golive-check` says that each pod counts alone when several replicas run without Redis, and asks for
  a look when no client address header is set and the chart's Ingress is off. An error about
  `--redis-tls-ca-file` no longer shows the path.
- A call that may have happened now counts: when a call to an action tool is cut off after the request may
  have reached the game, or the game answers `5xx`, the daily cap is kept, the approval is used and the
  cooldown starts, and the agent gets `outcome_unknown`. Before, all three were given back. **Before you
  upgrade, make sure that your backend answers `4xx`, not `5xx`, when it knows that nothing happened.**
  Dropped relay sockets, relay timeouts and cut answers are also `outcome_unknown` now, not
  `backend_unavailable`. See [when a call counts](docs/PROTOCOL.md#when-a-call-counts). The alert
  `GamewardenBackendUnavailable` watches both codes.
- A tool with `cooldown_seconds` runs one call at a time for each player: a call holds the cooldown while
  it runs, so a second one at the same moment gets `cooldown`. Before, calls that overlapped all passed.
- A manifest in YAML has limits: 50,000 values, 20 levels of nesting, and 1 MiB with every alias written
  out. An upload in YAML can have 256 KiB. JSON may still have 1 MiB. See
  [DECISIONS.md](docs/DECISIONS.md#manifests-in-yaml-have-limits).
- Request headers can have 32 KiB, and eight requests at a time may send more than 64 KiB of body. The
  others wait, and get `503` after 5 seconds. See the [runbook](docs/RUNBOOK.md#request-limits).
- Every attempt counts against the rate limit, also one for a tool that does not exist, is disabled or is
  outside the grant. All three count as a read, and over MCP get the same answers.
  Metrics, audit events and traces show `(unknown)` for a tool that is not in the
  manifest. **Change dashboards and alerts that select `tool="unknown"`.**
- The activity feeds also show what players decide: approvals, denials, links and their end, with the tier
  `player`. They are not counted as calls. During a rolling upgrade a replica of 0.5.1 does count them.
- The manifest has two new rules: a param that counts against `per_day_amount` needs a `min` of 0 or more and
  must not be `optional`, and `http.url` must not contain `?` or `#`. Uploads, rollbacks and
  `gwctl validate` refuse a manifest that breaks them. One that is already in use keeps running and is
  named in a warning at start: **look for `breaks newer rules` in the log after the upgrade.** See
  [MANIFEST.md](docs/MANIFEST.md#rules-added-after-051).

### Security

- The gateway keeps little of a request in memory before it knows who sent it. Up to 0.5.1 is affected.
  Upgrade soon when players reach yours without a proxy that limits headers and connections.
- Holders of the admin key can no longer stop the gateway with a small YAML manifest, or keep others from
  the kill switch and slow down players' calls by reading too much.
- Revoking a grant, by a player, the studio, staff or a back-channel logout, also ends authorization codes
  that the agent has not redeemed yet. A code no longer makes or changes a grant. The table `oauth_codes`
  gets a column `grant_id` at start. Until every replica is upgraded, a code redeemed at an old replica still
  follows the old rule.
- A browser can send the consent form only from the consent page. A form that another site sends to
  `/authorize` or `/authorize/oidc` gets `403`. Programs, the token and registration endpoints, the sign-in
  callback and back-channel logout are not affected. Behind a proxy, `--public-url` must be the address
  players see.
- The limits per client address count an IPv6 address as its /64 network. Players behind one IPv6 network
  now share a budget, as they do behind one IPv4 address. **If you use `--client-ip-header`, check that your
  proxy replaces the header.** The nginx example appended to it, and now sets it to the address of the
  connection.
- What a game client answers through the relay is checked before it is stored or counted. A `code` is 1 to 64
  letters, digits, `_`, `-` or `.`; anything else becomes `client_error`, and so do the codes that say the
  gateway itself failed. In `gateway_calls_total` every code that only the game client knows counts as
  `client_error`; the audit log keeps the code. **Change dashboards that select your client's own codes.**
- One audit event that Postgres refuses no longer takes the rest of its batch with it (`--audit-queue`), and
  text that Postgres cannot hold is cleaned instead of refused.
- A tool, player or game that staff switched off stays off when Redis loses its data. With `--postgres-url`
  kill switches are recorded in the new table `kill_switches`, and existing ones are taken over at start.
  **Turn switches off only when every replica is upgraded**: one that 0.5.1 turns off comes back on.
  Without Postgres, Redis needs persistence and `noeviction`, see the
  [runbook](docs/RUNBOOK.md#backup-and-retention).
- The Helm chart refuses more than one replica without `config.redisAddr`. **An install that ran two replicas
  without Redis has to set `config.redisAddr`, or `replicaCount: 1`, before the upgrade.**
- Release images and binaries are built from inputs with fixed versions: base images by digest, and
  GoReleaser and the Go tools by version. Dependabot raises them.
- Images, binaries and CI are built with Go 1.27.5. Code that imports `pkg/agentsig` can still use Go 1.26.

### Fixed

- A manifest rollback now leaves a trace of who did it. Every upload and every activation is an audit event
  (`admin.manifest.upload`, `admin.manifest.activate`) with the acting admin. Before, a version kept the
  name of its uploader only.
- A YAML manifest with certain typing mistakes, such as a stray `}` after a tag, now gets an error message.
  Before, it crashed `gwctl validate`, and an upload got no answer.
- The `examples/relayclient` sample crashed right after it connected.
- The hourly audit prune deletes 10,000 rows at a time and rests in between. A backlog of several days
  used to go in one `DELETE`, which could slow other writes past their 2 second limit, so some audit
  events were lost. Several gateway replicas can prune at the same time.
- The accessibility audit and the Unity WebGL test run again: their Playwright images move to
  1.66.1, the version of the npm package. The package had been bumped without the image, so the
  browser was missing. A test now fails when the two differ. Tooling only, nothing in the gateway.
- The docs site is built with `domutils` 4.1.2, which fixes six advisories. Nothing of it is in a release.
- Diagrams on the docs site have an accessible name again, taken from the heading above them.
  Mermaid 13 draws them as images without one.
- When a game took more than 5 seconds to answer, the cooldown did not start, a refusal did not give the daily
  cap back, and an approved call stayed `confirmation_in_use`. The time for this work now starts when
  the call is over. A store that fails then is logged as `a call was not settled`.

## [0.5.1] - 2026-12-16

A bug fix release. Gateway pods that start together no longer restart when Redis or Postgres is
not reachable for their first seconds: the gateway retries both within `--startup-wait` (default
30s) instead of exiting after one try. Upgrading: nothing to do. The new flag has a safe default
and `--startup-wait=0` keeps the old behavior. No manifest, signed request or store changes.

### Fixed

- The gateway retries Redis and Postgres at startup instead of exiting after one try. New pods
  could fail to reach a ready Service for their first seconds: the 5 second Redis ping timed out,
  the gateway exited, and Kubernetes counted a restart (tutorial 9 on kind failed 2 of 6 runs this
  way). `--startup-wait` (default 30s, one budget for both) sets how long it keeps trying, with
  backoff and a `waiting for redis` or `waiting for postgres` warning per retry. Connecting,
  waiting for the migration lock and migrating are one attempt, so a replica waiting for another's
  migration no longer fails at a fixed 10 seconds. A store that never answers still stops the
  gateway. `--startup-wait=0` keeps the old single try.
- Tutorial 9's restart check prints the restarted pods' last log lines instead of blaming
  schema migrations.

## [0.5.0] - 2026-12-16

A security release with one dev-only addition. Go moves to 1.26.12 and `golang.org/x/net` to
v0.64.0, clearing five standard library advisories in `net/http` and `mime/multipart` (one is
reachable from the OAuth token endpoint), and every open Dependabot alert is cleared. Also new: a
`demo` image for MCP directory listings, and CI on pull requests that skips the Go jobs a change
does not need. Upgrading: nothing to do beyond the new images or binaries. The Unity client's
default name is 0.5. No manifest, signed request or store changes.

### Added

- A `demo` Docker target and `glama.json` for MCP directories such as Glama. The image runs
  the example city backend, the gateway (dev auth, in-memory stores) and `gwbridge` in one
  container and serves MCP over stdio: `docker build --target demo -t gamewarden-demo .` then
  `docker run -i --rm gamewarden-demo`. Dev only.

### Changed

- Dependencies: go-sdk v1.9.1, go-oidc v3.22.0, coder/websocket v1.8.16, OpenTelemetry v1.48.0,
  the CodeQL actions 4.39.6, busybox 1.38 in the `demo` image, and Astro 7.5.1 and Starlight
  0.43.3 for the site. Licenses unchanged (`docs/THIRD-PARTY-LICENSES.md` regenerated).
- CI on pull requests runs `lint`, `govulncheck` and CodeQL only when Go code, `go.mod`, `go.sum`
  or their config changes, and `test` only when something the Go tests read changes (Go code,
  `docs/`, `examples/`, root Markdown). `scripts/ci-changes.sh` holds the rules. Pushes to `main`,
  the weekly vulnerability scan and manual runs still run every job.

### Security

- Go toolchain go1.26.11 to go1.26.12 (GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051,
  GO-2026-7052 in `net/http` and `mime/multipart`). govulncheck traced the OAuth token endpoint's
  form parsing to one of them.
- `golang.org/x/net` v0.62.0 to v0.64.0 (GO-2026-7051, GO-2026-7052).
- Site tooling only, nothing in the gateway: `dompurify` 3.4.18 to 3.5.1 (via mermaid), and
  `css-what` 7.0.0 to 8.1.0 through an npm override in `site/package.json`, because `svgo` 4.1.0
  still asks for `^7`. Drop the override once `svgo` allows 8. Clears Dependabot alerts 16, 17 and 18.

## [0.4.0] - 2026-12-02

Linked confirmation traces (ask, decision and retried call in one walkable chain), go-sdk
v1.9.0, every open Dependabot alert cleared, a docs review that brings the guides and tutorials up
to 0.3.0's features, and a "Road to 1.0" section in the roadmap. Upgrading: stores written outside
this repository must follow the `confirm.Store` change below (`Gate`, `Approve` and `Deny` take a
`traceparent`). The Postgres confirmation table gains two nullable columns, added by the migration
on start. The Unity client's default name is 0.4. No manifest or signed request changes.

### Added

- Linked confirmation traces: with tracing on, the approve and deny endpoints (dev API and
  studio-signed) get a `gamewarden.confirm.approve` or `gamewarden.confirm.deny` span linked to
  the call that asked, and the retried call's `gamewarden.confirm` span links to the asking call
  and to the decision, so a trace backend can walk ask, decision, retried call. The confirmation
  stores keep the two span contexts only when tracing recorded them (Postgres: two nullable
  columns, added by the migration on start) and never show them in the confirmation JSON.
  `confirm.Store` changes for out of tree stores: `Gate`, `Approve` and `Deny` take a
  `traceparent`, and `Approve` and `Deny` return the confirmation.
- Audit table baseline under the retention prune: `AUDIT_RETENTION=1h AUDIT_SAMPLE=1
  scripts/soak.sh` samples the table, its indexes, autovacuum and latency around each hourly
  prune, and the hand-started `soak-audit` workflow runs it on a hosted runner. A 3.5 hour run at
  100 calls per second levelled off at 224 MiB with every prune's dead rows vacuumed within
  36 seconds, so audit table partitioning is closed as not needed yet
  (`docs/design/audit-partitioning.md`). `scripts/soak.sh` also takes `SOAK_PROJECT`,
  `GAMEWARDEN_OPS_PORT` and `SOAK_COMPOSE_FILES`; its defaults are unchanged.
- `LOGOUT=self` and `LOGOUT=self-hint` in `scripts/oidc-keycloak-check.sh`: the player logs out
  at Keycloak's end-session endpoint (with the session cookie and Keycloak's confirmation page, or
  with a game client's `id_token_hint` and `post_logout_redirect_uri`), and the back-channel logout
  token revokes the OIDC grant. The example realm gains that `game` client. The runbook says what
  Keycloak needs for this: *Front channel logout* off on the gateway's client.

### Changed

- go-sdk v1.8.0 to v1.9.0 (no new protocol revision). Among its changes: idle SSE response streams
  get a keep-alive comment every 30 seconds, numbers in structured tool results decode exactly,
  and clients on protocol 2026-07-28 can no longer `ping`. The gateway and `gwbridge` need no code
  change; a bridge test that used `ping` now makes a second call instead.

### Security

- `golang.org/x/net` v0.60.0 to v0.62.0 (GO-2026-6860, GO-2026-6866). govulncheck found no
  call path from the gateway to either; the bump clears them anyway.
- Cleared every open Dependabot alert (15, all in npm tooling; nothing in the gateway or its
  images). The docs site moves to Mermaid 12.4.1, which brings KaTeX 0.18.10 and drops the
  vulnerable lodash-es and uuid copies. The site's accessibility audit and the Unity WebGL test
  driver move to Playwright 1.65.2 (browser image `mcr.microsoft.com/playwright:v1.65.2-noble`).
  Dependabot now also watches these three npm projects. Mermaid 12's on-demand chunks are over
  Vite's 500 kB warning, so the site allows chunks up to 1600 kB.

### Docs and examples

- Docs review after 0.3.0. The README, `FEATURES.md`, the site's landing page, the FAQ, best
  practices, troubleshooting and tutorials 6 and 8 now cover what 0.3.0 added: shared limits and
  caches across replicas, the live client cap, OpenTelemetry tracing, OIDC back-channel logout and
  WebGL. Fixed stale claims: the client cap described as per process, grants described as memory
  only, the kill switch API described as not built, confirmations tied to the wrong tier, and the
  release named in the FAQ. Every tutorial is verified again. `LAUNCH-CHECKLIST.md`,
  `OPEN-SOURCE-PLAN.md` and `AUDIT-REPORT.md` are marked historical, and M13 is planned.

## [0.3.0] - 2026-12-01

Running several gateway replicas is now safe: the studio replay cache, the link code and
registration limits, and the OAuth client cap are shared through Redis or Postgres. Distributed
tracing with OpenTelemetry (off by default, hardened so agents cannot steer sampling), OIDC
back-channel logout (a player's agents are revoked when their identity provider session ends), and
the Unity relay client in WebGL players. Signature verifiers in eleven languages and pet shop
backends in ten. Studio-facing changes: `--max-clients` now counts live clients across replicas,
and the Unity client's default name is 0.3. No manifest or signed request changes.

### Changed

- `--max-clients` is a shared cap on live OAuth clients. It used to count the clients one process
  had registered, so each replica allowed the full cap and a restart reset it. It now counts, in
  the auth store, the clients that have an active grant or were registered less than
  `--client-grace` ago (new flag, default `24h`), so every replica on one Postgres shares one cap.
  Concurrent registrations cannot overshoot it (a transaction scoped advisory lock in Postgres).
  The hourly auth prune deletes clients older than the grace period with no active grant, also
  for the memory store, so clients that never link free their slot. A store error on
  registration answers `503`. `auth.Store` gains `RegisterClientCapped`, `CountLiveClients` and
  `Prune`; stores must pass the extended `authtest.Run`. See [docs/DECISIONS.md](docs/DECISIONS.md),
  "A shared client cap from live clients".

### Added

- Helm value `otel.trustTraceparent` (default `false`) for `--otel-trust-traceparent`.
- OIDC back-channel logout (OpenID Connect Back-Channel Logout 1.0), off by default:
  `--oidc-backchannel-logout` (Helm `oidc.backchannelLogout`) serves
  `POST /authorize/oidc/backchannel-logout`. A logout token from the identity provider, verified
  against its JWKS and every claim rule of the spec, revokes the grants that account consented
  through OIDC sign-in (all of them by `sub`, or one session's by `sid`); link code grants are never
  touched. Each `jti` is accepted once, across replicas with `--redis-addr`; replay cache and store
  errors fail closed. OIDC sign-in now records the ID token's `iss`, `sub` and `sid` with the grant
  (new Postgres table `oauth_grant_oidc`) and refuses an ID token without `sub`. `auth.Store` gains
  `LinkOIDC` and `RevokeOIDC`. `scripts/oidc-keycloak-check.sh` proves it against Keycloak and takes
  `KC_PROJECT`, `KC_PORT`, `KC_GW_PORT` and `KC_OPS_PORT`. See [docs/DECISIONS.md](docs/DECISIONS.md),
  "OIDC back-channel logout".
- A Dart pet shop backend (`examples/pet-backend-dart`) on `dart:io`'s `HttpServer`. It checks
  calls with `examples/signing/dart`, used unchanged as a path dependency, so `crypto` is its only
  package. The image is a compiled executable on `scratch`. Tutorial 3 runs it.
- A Ruby pet shop backend (`examples/pet-backend-ruby`) on the `webrick` gem, pinned in a
  `Gemfile.lock`, and nothing else. It checks calls with `examples/signing/ruby/sigverify.rb`, and
  tutorial 3 runs it.
- A Rust pet shop backend (`examples/pet-backend-rust`) on `tiny_http`. It checks calls with the
  verifier crate in `examples/signing/rust`, reads and writes its JSON by hand, pins every crate in
  `Cargo.lock`, and tutorial 3 runs it.
- `--otel-trust-traceparent` (`GAMEWARDEN_OTEL_TRUST_TRACEPARENT`). By default an incoming
  `traceparent` no longer becomes the parent: each request starts a new trace that links to the
  caller's span, so an agent cannot force its calls to be traced or choose sampled trace ids.
- Helm value `config.clientGrace` (default `24h`) for `--client-grace`.
- Distributed tracing with OpenTelemetry, off by default. `--otel`, or the standard
  `OTEL_EXPORTER_OTLP_ENDPOINT`, exports spans with OTLP over HTTP: a server span for `/mcp`
  and the dev API (joining an incoming `traceparent`), one `gamewarden.call` span per tool call
  with a child per pipeline stage, a client span for the signed backend request (which carries
  `traceparent`; the signature is unchanged) and a span for relay calls. Spans never hold
  arguments, results or secrets; a test enforces it. New dependencies: `go.opentelemetry.io/otel`,
  `otel/sdk` and `otel/exporters/otlp/otlptrace/otlptracehttp` (v1.47.0). The Helm chart has
  optional `otel` values. `examples/tracing/` runs the stack with Jaeger.
- Shared link code and registration limits. With `--redis-addr`, every gateway replica counts
  against one budget per client address, instead of one budget per replica. A limiter error fails
  closed with `503`. Without Redis nothing changes. New limiters must pass `limittest.Run`.
- The Unity relay client works in WebGL players. Under `UNITY_WEBGL` it uses the browser's
  WebSocket through `Runtime/Plugins/WebGL/RelaySocket.jslib`, sends the ticket as `?ticket=`,
  and runs on the one thread a page has (no `Task.Run`, timers on `setTimeout`). Other platforms
  keep `ClientWebSocket` unchanged. The Basic sample fetches its ticket with `UnityWebRequest` on
  WebGL. `examples/unity-relay-client/E2E~/unity/webgl.sh` builds it for WebGL and runs it in
  headless Chromium against the real gateway.
- `--relay-allowed-origins` (or `GAMEWARDEN_RELAY_ALLOWED_ORIGINS`): the browser origins allowed to
  open the relay socket. Other origins get `403`; native clients send no origin and are not
  affected. Empty (the default) keeps same origin only. No protocol change: see
  [docs/DECISIONS.md](docs/DECISIONS.md), "The relay in the browser".

- A shared replay cache for studio-signed and admin-signed requests. With `--redis-addr`, every
  gateway replica on that Redis refuses a captured request another replica already accepted.
  A Redis error fails closed with `503`. Without Redis nothing changes. New replay stores must
  pass `replaytest.Run`.
- An Elixir pet shop backend (`examples/pet-backend-elixir`) on OTP's built-in `:httpd`, with no
  Mix dependencies. It checks calls with `examples/signing/elixir/sigverify.ex`, and tutorial 3
  runs it.
- An Elixir signature verifier example (`sig-elixir`), Erlang/OTP only, with an ExUnit test.
  Tutorial 3 runs it.
- A Rust signature verifier example (`sig-rust`, `examples/signing/rust`). Rust's standard library
  has no HMAC, so it uses the `hmac` and `sha2` crates, pinned in `Cargo.lock`. Tutorial 3 runs it.
- A Dart signature verifier example (`sig-dart`, `examples/signing/dart`). Dart's core libraries
  have no HMAC, so it uses `package:crypto`, pinned in `pubspec.lock`, and compares in constant
  time itself. Tutorial 3 runs it.
- A Swift signature verifier example (`sig-swift`, `examples/signing/swift`). CryptoKit is
  Apple-only, so it uses `swift-crypto`, pinned in `Package.resolved`, and runs on Linux.
  Tutorial 3 runs it.
- A standalone player test for the Unity relay client: `examples/unity-relay-client/E2E~/unity/player.sh`
  builds the Basic sample into a macOS player with Mono or IL2CPP and runs it against the real
  gateway. Both pass in Unity 6000.3.23f1 with default stripping and no `link.xml`.
- A C# pet shop backend (`examples/pet-backend-csharp`): an ASP.NET Core minimal API on .NET 8
  that compiles in `examples/signing/csharp/SigVerify.cs`. Tutorial 3 runs it.
- A `k8s` tools container (Dockerfile target `k8s`: kind, kubectl, helm) and `make k8s-shell`.
  `make k8s-tutorial-check` now creates its own kind cluster (`gamewarden-t09`, or
  `KIND_CLUSTER`), runs tutorial 9 against it and deletes it, with nothing but Docker on the host.

### Docs and examples

- Tutorial 9 (Helm chart on kind) has been run end to end and passes on kind v0.33.0, Kubernetes
  v1.37.0 and Docker 29.9.3. It is verified against v0.2.0.

### Fixed

- `TestKeyRotation` no longer fails about once in 300 runs. go-oidc releases a waiting verify
  before it stores a refreshed key set, so the test now allows that moment. In production the
  effect is at most one failed sign-in at the instant of a provider key rotation.
- `make licenses` works again. `segmentio/asm` v1.2.1 is MIT No Attribution, which go-licenses
  reports as unknown. The script now reads that module's own license and accepts it only if it
  really is MIT-0. The page also lists the OpenTelemetry modules now.

## [0.2.0] - 2026-11-30

The Unity relay client becomes a package you can install from a git URL, and its sample runs in
the Unity editor. Signature verifier examples now cover seven languages and pet shop backends
five. No manifest, signed request or policy changes.

### Added

- A Ruby signature verifier example (`sig-ruby`), and Java and PHP pet shop backends
  (`examples/pet-backend-java`, `examples/pet-backend-php`). Tutorial 3 runs all of them.
- A Unity editor test for the relay client: `examples/unity-relay-client/E2E~/unity/run.sh`
  creates a fresh project, installs the package and runs the Basic sample in play mode against the
  real gateway. It passes in Unity 6.3 (6000.3.23f1) on macOS, from a checkout and from the git URL.
- Signature verifier examples in Java and PHP (`sig-java`, `sig-php`), and a TypeScript pet shop
  backend (`examples/pet-backend-typescript`). Tutorial 3 runs all of them.
- Guide: add your manifest to the gateway (startup file, upload, the seed rule).
- Tutorial 12: connect Claude Desktop to a game, written for players, with a script that plays
  the connector's part.
- Local HTTPS for the compose stack: an nginx `https` service on `https://gamewarden.test` (port
  443, `GAMEWARDEN_HTTPS_PORT`) with a self-signed certificate from the `tls-cert` service
  (`GAMEWARDEN_TLS_DOMAIN`), and a guide on the local domain, copying and trusting the
  certificate, and reaching it from containers.

### Changed

- Unity relay client 0.2.0: JSON moved from `System.Text.Json`, which Unity does not ship, to
  Newtonsoft.Json (`com.unity.nuget.newtonsoft-json`, declared in `package.json`). Breaking:
  `CallRequest.Args` is now a `JObject`, and `CallResult.Success(object)` serializes with
  Newtonsoft. Date-like argument strings stay strings.
- The README opens with what an agent cannot talk its way past: attempts that count before
  validation, failed calls that release their caps, player confirmations, kill switches, and an
  audit log that keeps only a hash of the arguments.

### Fixed

- The MCP endpoint and `gwbridge` report the release version to MCP clients. Both said `0.1.0`
  whatever the build.
- The `dev` image marks `/src` as a safe git directory, so `go build` can stamp VCS info when
  the mounted source belongs to another user. In CI this broke six tutorial scripts.
- Tutorial 6 runs its gateway and fake backend as the owner of its key files (`KEYS_UID`,
  `KEYS_GID`). On Linux the gateway stopped with "permission denied" on its `chmod 600` keys.
- Unity relay client: installed from a git URL, Unity ignored every file in the package because
  none had a `.meta`. The package now ships them, and moves its tests, console game and end to end
  script into `Tests~`, `ConsoleGame~` and `E2E~` so Unity skips them. The Basic sample fetches its
  ticket from `ticketUrl` instead of throwing.

## [0.1.0] - 2026-11-29

First public release.

### Gateway and policy

- Call pipeline: lookup, rate limit, validation, confirmation, reserve, signed backend call,
  settle, audit. Rate limits count every attempt, caps reserve before the call, a failed call
  releases its reservation, and policy outages fail closed.
- Manifest in YAML or JSON with strict validation that reports every problem at once, and the
  `gwctl` CLI. Tools per tier (read, safe, medium, sensitive), caps, cooldowns and `confirm`.
- MCP endpoint (stateless streamable HTTP) and the `gwbridge` stdio bridge for desktop clients.
- Redis policy store shared across replicas, with kill switches. Memory store for one process.
- `--max-scope coach|operator` caps every grant at read only for a first pilot.
- `--max-body` limits request bodies at the front door (`413 too_large`), and the server sets
  read, write and idle timeouts.
- SSRF-safe backend connector: no loopback, private or metadata addresses unless
  `--backend-allow-private`, no redirects.
- `pkg/agentsig`, the public request signing library, with a published test vector.

### Players and studios

- OAuth 2.1 resource server with an embedded authorization server: PKCE, dynamic client
  registration, link tickets, consent with coach or operator scope, rotating refresh tokens.
- Optional OIDC sign-in at consent (`--oidc-issuer`), verified with go-oidc and go-jose, tested
  against Dex and Keycloak (`scripts/oidc-keycloak-check.sh`). `--oidc-public-client` (Helm:
  `oidc.publicClient`) registers the gateway without a client secret, PKCE only.
- Player confirmations for tools marked `confirm`.
- Studio APIs signed with `agentsig`: grants, confirmations, activity feed (player and admin),
  manifest upload, list and rollback, kill switches (`/v1/studio/switches`), relay tickets.
- Rotate the studio, admin and backend signing keys without a restart (key files and SIGHUP,
  `--studio-keys-only`, `--admin-keys-only`, `--backend-key-file`).

### Relay for client-authoritative games

- WebSocket relay with signed tickets and routing across replicas through Redis.
- Protocol v1.1, backward compatible: limits in the hello, `deadline_ms`, `retry_after_ms`,
  `bye`, an in-flight cap (`client_busy`) and a frame rate limit.
- `examples/relayclient` (Go) and `examples/unity-relay-client` (C#, with a Unity package layout).

### Operations

- Metrics, `/healthz` and `/readyz` on a separate ops listener (`--ops-addr`), including pgx and
  Redis pool and Go runtime metrics.
- Helm chart, Grafana dashboard, Prometheus alert rules and a runbook.
- Optional batched audit writes (`--audit-queue`), off by default. A 15 minute soak with it
  (`AUDIT_QUEUE=1 scripts/soak.sh`) dropped no event.
- Load tool and a repeatable soak script. A one hour run at 100 calls per second held p99 at
  6.5 ms with flat memory (see the runbook).
- `scripts/bench-overhead.sh` measures what the gateway adds to a call by sending the same signed
  request to the backend directly and through the gateway. The homepage shows the result.
- Schema migrations run under a Postgres advisory lock, so replicas that start together (a
  rollout or autoscale event) do not race.
- The connector keeps up to 100 idle connections to the backend, so high load does not exhaust
  ports.
- Signed multi-arch images on GHCR, binaries for six platforms, SBOMs and build provenance.

### Docs and examples

- A project site with a landing page, concepts, generated reference (manifest, flags, error codes,
  audit events, OpenAPI for the studio API), and eleven tutorials. CI runs the scripts of the
  ones that need no Kubernetes cluster. Tutorials 9 (kind) and 11 (Docker Desktop) install the
  Helm chart on a local cluster, and tutorial 10 connects a Unity game through the relay.
- Best practices, a cookbook, troubleshooting by result code and an FAQ.
- Signing examples in Go, Python, TypeScript and C#, and two pet-shop backends.

### Known limits

- Before 1.0: the manifest format, the signed request and some protocol details may change in
  a minor release. Every change has an entry in `docs/DECISIONS.md`.
- The Unity package has not been run inside Unity. The relay was tried with the C# reference
  client and a Go client.
- Tutorial 11 has been run on a real cluster. Tutorial 9 (kind) has not been run yet.
- OIDC has not been tried against a hosted identity provider.
- Audit retention prunes with an hourly `DELETE`. Partitioning is a design note
  (`docs/design/audit-partitioning.md`), not built.
- Kill switches live in Redis, so without `--redis-addr` they are per process.
- No hosted offering.

[Unreleased]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.8.0...HEAD
[0.8.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/Moustafa-Elgammal/gamewarden/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/Moustafa-Elgammal/gamewarden/releases/tag/v0.1.0
