# GameWarden: contributor guide

The name people read is **GameWarden**: in text, headings and titles. Code keeps `gamewarden`: the repository, module, images,
charts, commands, metrics, settings and addresses.

Works for people and for coding agents. Claude Code reads it through `CLAUDE.md`.

Go gateway between a player's AI agent and a game backend. See `README.md` and `docs/`.

## Docker first

Always run toolchain commands inside containers. Do not install Go, golangci-lint or
govulncheck on the host, and do not run `go` or `make` directly on the host.

```bash
docker compose run --rm dev make test      # go test -race -count=1 ./...
docker compose run --rm dev make vet fmt
docker compose run --rm dev go test -race -count=1 -run TestName ./internal/policy/...   # one test or package
docker compose run --rm dev make all       # fmt vet test build (binaries land in bin/)
docker compose run --rm dev make lint      # golangci-lint
docker compose run --rm dev make vuln      # govulncheck
docker compose run --rm dev bash           # shell in the toolchain container
docker compose run --rm dev go run ./cmd/gwctl validate examples/city/manifest.yaml

docker compose run --rm site check          # project site (site/): build, warnings are errors, link check
docker compose run --rm site dev            # preview at http://127.0.0.1:4321/gamewarden/
docker compose up --build                  # gateway (dev API on 127.0.0.1:8080) + fake city backend
docker compose down
docker compose run --rm dev make docs-gen   # regenerate docs/reference from code (a test fails when stale)
```

The compose stack also serves HTTPS on `https://gamewarden.test` and `https://localhost` (nginx
`https` service, self-signed cert from `tls-cert`; needs `127.0.0.1 gamewarden.test` in `/etc/hosts`).

Binaries in `cmd/`: `gateway` (the server), `gwctl` (validate and list manifest tools, `preflight`), `gwbridge`
(stdio MCP to the gateway's `/mcp` for stdio-only desktop clients; logic in `internal/bridge`, holds no
policy), `portal` (studio staff portal, logic in `internal/portal`; pages in `web/portal`, React, read
`.claude/skills/portal-ui/SKILL.md` before you change them;
`examples/portal/check.sh [browser]` runs it end to end, `scripts/portal-load.sh` loads it), `docgen` (writes `docs/reference`). Non-unit tests live in `test/`: `conformance`, `docs`
(manifest fences and guide checks), `load`.

Guides: `docs/guides/` (index, best practices, cookbook, troubleshooting, FAQ) and `docs/tutorials/NN-slug.md` with a matching `NN-slug.sh` holding the commands CI runs. `make guides-lint` checks the Markdown (tutorial pairs, a `Verified against` line, links, manifest blocks, one troubleshooting heading per result code in `core.Codes`). `make guides-check` runs every tutorial script against the compose stack (`docs/tutorials/run-all.sh`, `--only NN` for one, `make guides-check PART=1/3` for a part). The portal tutorials share `docs/tutorials/portal-lib.sh`. Change behavior, change the guide.

Docs quality: `make docs-quality` runs every gate in containers: `site-dashes` (no em dashes), `site-lint` (markdownlint-cli2, `.markdownlint-cli2.jsonc`), `site-spell` (codespell, `.codespell-ignore.txt` for project words), `site-check` (build and links), `site-ui` (every page like a visitor sees it: styles in use, no control that is tiny, empty, covered or off the screen, no cut text, code boxes and a press on every copy button, search, theme, menu, tabs; `PAGE=guides/18` for some pages) and `site-a11y` (axe WCAG 2 A and AA, horizontal scroll, console errors, light and dark, 1280 and 390 px, screenshots in `site/audit/out/`; Starlight-owned findings go in `site/audit/known-issues.json` with a reason). The rules of `site-ui` are in
`site/audit/ui-rules.mjs`, and the portal's browser check uses them too. A bug that you can see gets a rule there, and a case in `ui-rules.test.mjs` that breaks a page on purpose. CI runs it as `.github/workflows/docs-quality.yml`.

CI on pull requests: `test`, `lint`, `govulncheck` and CodeQL run only when the paths they depend on change. `scripts/ci-changes.sh` holds the path rules (a test reads a new kind of file: add it there). When only docs changed, `test` runs only the packages that read them, `test/docs` and `internal/docgen`: a test that reads the docs belongs there. The tutorials run in three parts side by side. Required jobs are skipped with `if`, never a `paths` filter, or the merge blocks.

Site: `site/` is Astro Starlight and reads `docs/` (`site/scripts/sync-docs.mjs`); never edit `site/src/content/docs/` except `index.mdx`, `404.md`, `project/performance.mdx` and `project/soak-history.mdx`. A new tutorial or guide needs a line in `site/nav.mjs`. Pictures go in `docs/images/` (`NAME-dark.webp` next to `NAME.webp` for the dark theme); `examples/portal/media.sh` records the portal's pictures and videos. Manifest examples in docs use a ```` ```json manifest ```` fence and are validated by `go test ./test/docs`. `make site-build site-check site-dev`.

Shortcuts: `make docker-test`, `docker-vet`, `docker-fmt`, `docker-lint`, `docker-vuln`,
`docker-shell`, `up`, `down` (these call the compose commands above).

Images (see `Dockerfile`; every `FROM` has a digest, and Go tools of the dev image are pinned in `tools/go.mod`): `dev` (golang + gcc for -race + govulncheck + golangci-lint),
`gateway`, `bridge` (gwbridge), `portal` and `city-backend` (distroless, non-root, static binaries), `k8s` (kind,
kubectl, helm for the Kubernetes tutorials) and `demo` (backend, gateway and gwbridge in one container,
MCP over stdio, for directory listings via `glama.json`; dev only). Source is mounted into
`dev`; module and build caches live in named volumes. Published ports bind to 127.0.0.1 only.
The signing secret comes from `GAMEWARDEN_SIGNING_SECRET` (default `dev-secret`, dev only).

Go 1.26 or later, built with 1.27 (see `go.mod`; the `toolchain` line pins the release CI uses. Bump it, and the golang image in the `Dockerfile`, when `make vuln` or CI reports a standard library fix). Module path: `github.com/Moustafa-Elgammal/gamewarden`.

Tests that need other services (Postgres, Redis in M2) get their own compose services; never
require a host install.

## Architecture in one minute

Call pipeline in `internal/gateway`: lookup -> Admit (rate limit, counts every attempt) ->
validate args -> confirmation gate (tools with `confirm`) -> Reserve (cooldown, daily caps of the player and of the game) -> connector call (signed) -> Settle
(keep or release) -> audit. Expected failures are `core.Result{OK:false, Code, Message}`,
never Go errors. Transport failures are Go errors so callers fail closed.

Packages: `core` (types), `manifest`, `policy`, `confirm`, `connector`, `audit`, `gateway`, `httpapi`
(dev only, trusts `X-Dev-Player`, loopback only), `auth` (OAuth, OIDC sign-in and back-channel logout,
rate limits: `redislimit`), `studiosig` (studio and admin signatures, replay cache: `redisreplay`),
`relay`, `tracing` (OpenTelemetry, off by default), `mcpserver` (the `/mcp` endpoint), `manifeststore`
(manifest versions, upload and rollback without restart), `switchapi` (studio kill switch, admin key),
`activity` (player and admin feeds read from audit), `adminapi` (staff view
across players, admin key), `limitpreview` (replays recorded calls against other limits; its
`KeepsReservation` must agree with `gateway`), `obs` (dependency-free Prometheus metrics),
`bodylimit` (what is taken in before anybody is known), `turns` (how many do something costly at a time),
`preflight` (checks of a running setup from outside, used by `gwctl preflight` and `test/conformance`),
`redisconf` (the `--redis-*` settings, shared by the gateway and gwctl), `economy` (daily totals without players; no limit
reads them), `groups` (which group a player is in, said only by the studio's backend), `compare` (the report of `gwctl compare`,
runs on the studio's computer), `pkg/agentsig` (public signing library).
Details: `docs/ARCHITECTURE.md`, protocol: `docs/PROTOCOL.md`, security: `docs/SECURITY-MODEL.md`.

`make fmt` only checks (fails if `gofmt -l` lists files); it does not rewrite. Fix with
`gofmt -w` inside the container. The `/check` slash command (format, vet, test in Docker) lives in `.claude/commands/` for Claude Code users.
The gateway is exercised end to end through the MCP endpoint (`/mcp`, `internal/mcpserver`) or the
dev HTTP API (`internal/httpapi`) against `examples/city/`. Both trust `X-Dev-Player`. The MCP
transport is stateless on purpose: identity is resolved per request, never carried by a session.

## Rules for changes

1. Behavior changes need tests. Policy and gateway tests are table-driven; keep them so.
2. Never move rate limiting after validation. Invalid attempts must count.
3. A call that certainly did not happen (nothing was sent, or the game refused it) must release its
   reservation and its approval, and must not start a cooldown. A call that may have happened (cut off,
   timed out, a cut answer, 5xx) keeps the daily cap, uses up the approval and starts the cooldown, with
   the code `outcome_unknown`. What is not certain is unknown. The table is in `docs/PROTOCOL.md`,
   "When a call counts". Read tools change nothing, so a failed read always releases.
4. Policy store errors fail closed.
5. Audit stores a hash of arguments, never the arguments.
6. Dependencies are kept minimal (today: `go-sdk`, `goccy/go-yaml`, `go-redis`, `pgx`, `coder/websocket`,
   `go-oidc` and `go-jose` for OIDC sign-in, and OpenTelemetry for tracing, off by default). Adding one needs a reason in
   the PR and an entry in `docs/DECISIONS.md`, and ask first.
7. Compatibility changes (manifest format, signed request, policy semantics) get an entry in
   `docs/DECISIONS.md` first.
8. No third-party or proprietary material anywhere (no real game, company or customer data).
9. Anything that needs a service or tool gets a Dockerfile target or compose service. Never ask
   the user to install it on the host.

## Current focus: M13 (pilot readiness)

Status and history for every milestone live in `docs/ROADMAP.md`; the latest release is v0.7.0. The studio
portal (M14 to M19) ships since v0.6.0. M12 is done: audit partitioning is closed as not needed yet (measured at 30 days in
`docs/design/audit-partitioning.md`; rerun it with the hand-started `audit-volume` workflow). M13: OIDC
against one hosted identity provider, the Unity relay client in Windows and Android players, the
audit prune at a 30-day volume, and a one page go-live checklist. The first two need access this
repository cannot provide (a provider tenant, Unity build modules and a device).

Standing rules from earlier milestones:

- New policy, confirmation or relay bus stores must pass their contract suite: `policytest.Run`,
  `confirmtest.Run`, `bustest`. Portal stores: `portaltest.Run`. Daily totals: `economytest.Run`. Groups: `groupstest.Run`.
- `Tool.CapsAt` in `core` alone decides which limit counts (season and group). Use it, never `Caps` of a tool from the manifest.
- Redis and Postgres tests read `GAMEWARDEN_TEST_REDIS_ADDR` and `GAMEWARDEN_TEST_POSTGRES_URL`
  (set by the `dev` service) and skip without them. CI runs them with service containers.
- `cmd/gateway` uses OAuth unless `--dev-auth` is set; compose keeps `--dev-auth` for the demo.
- Studio and admin endpoints are signed with separate keys (`GAMEWARDEN_SIGNING_SECRET`,
  `GAMEWARDEN_ADMIN_SECRET`), rotated by key files and SIGHUP. Replay checks use
  `studiosig.ReplayStore`: in memory per process, or Redis (`redisreplay`) shared by every replica
  when `--redis-addr` is set. New replay stores must pass `replaytest.Run`, and
  new `auth.RateLimiter`s (link code and registration limits; Redis: `redislimit`) `limittest.Run`.
- Check deploy files (`deploy/`, Helm, Grafana, alerts) with `make deploy-check`. Alert rules have tests in
  `deploy/prometheus/alerts_test.yaml`.

## Testing against a game

Use `examples/city/` (fake REST backend that verifies signatures, started by `docker compose up`)
or the separate `../tinycity-mock` MCP server (`docker compose up -d mock` from the workspace root).
Do not point the gateway at any real game.
