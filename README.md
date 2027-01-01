# GameWarden

[![ci](https://github.com/Moustafa-Elgammal/gamewarden/actions/workflows/ci.yml/badge.svg)](https://github.com/Moustafa-Elgammal/gamewarden/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/Moustafa-Elgammal/gamewarden.svg)](https://pkg.go.dev/github.com/Moustafa-Elgammal/gamewarden)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/Moustafa-Elgammal/gamewarden?include_prereleases)](https://github.com/Moustafa-Elgammal/gamewarden/releases)
[![GameWarden MCP server on Glama](https://glama.ai/mcp/servers/Moustafa-Elgammal/gamewarden/badges/score.svg)](https://glama.ai/mcp/servers/Moustafa-Elgammal/gamewarden)

**An open-source gateway that lets a player's own AI agent act safely inside a game.**

Players are starting to bring their own AI agents. A studio that lets them in needs limits the
agent cannot talk its way past: caps, cooldowns, confirmations and an off switch. GameWarden puts
those limits in one place, in front of your existing backend, with no change to your game code.

A game studio describes its game actions in a manifest. The gateway turns them into
[MCP](https://modelcontextprotocol.io) tools, applies safety policy (tiers, rate limits,
daily caps, cooldowns, kill switches, player confirmations), calls the studio's backend with a
signed request, and records every attempt in an audit log. It works with any backend language,
because the contract is a manifest plus a signed HTTP request, not a library. Games whose logic
runs in the client can use a WebSocket relay instead.

![GameWarden demo: a sale succeeds, then a daily cap and a cooldown stop the agent](site/public/demo.gif)

## What an agent cannot talk its way past

- **Every attempt counts.** Rate limits run before argument checks, so an agent that keeps sending
  bad calls is throttled like any other.
- **Refusals cost nothing, hanging up does.** A call that never reached the game, or that the game
  refused, gives its cap back and starts no cooldown. A call that was cut off counts, because the game
  may have acted.
- **The player approves risky actions.** Tools marked `confirm: true` wait for the player.
- **The studio has an off switch.** Kill switches per tool, per player or for the whole game,
  signed with an admin key.
- **The whole game has a limit too.** All players together can have a daily limit, and daily totals show what agents bring into
  the economy or take out (after v0.7.0, [tutorial 19](docs/tutorials/19-see-and-limit-the-economy.md)).
- **The audit log keeps no arguments.** It stores a hash, so a log leak is not a data leak.

## A portal for your staff

The studio portal shows what agents do in each game. Staff stop a tool, change a limit, publish and roll back
in the browser, with a role for each person and game. It is a separate service, and optional. It ships since
v0.6.0.

[![The Tools page of the studio portal: four tools with their state, risk, limits, and calls in the last hour](docs/images/portal/tools.webp)](docs/tutorials/13-run-the-studio-portal.md)

Start with [run the studio portal](docs/tutorials/13-run-the-studio-portal.md), then
[handle an incident](docs/tutorials/14-handle-an-incident-in-the-portal.md),
[change tools](docs/tutorials/15-change-tools-in-the-portal.md),
[give staff the right access](docs/tutorials/16-give-staff-the-right-access.md) and
[connect it to your studio](docs/tutorials/17-connect-the-portal-to-your-studio.md).

## Two modes for players

- **Coach**: read-only. State, prices, advice.
- **Operator**: limited actions on the player's behalf, inside caps the studio controls.

A studio can start a pilot read only for everyone with `--max-scope coach`, then raise it to
operator later.

## Quickstart

You only need Docker with Compose v2.20 or newer. Nothing is installed on your machine. The
stack uses host ports 8080, 9091 and 443 on 127.0.0.1 (set `GAMEWARDEN_HTTP_PORT`,
`GAMEWARDEN_OPS_PORT` or `GAMEWARDEN_HTTPS_PORT` to move them). If another GameWarden checkout's stack is running, stop it
first (`docker compose down` there), or start this one with its own project name and ports:
`GAMEWARDEN_HTTP_PORT=18080 GAMEWARDEN_OPS_PORT=19091 GAMEWARDEN_HTTPS_PORT=18443 docker compose -p mygame up --build`.

```bash
git clone https://github.com/Moustafa-Elgammal/gamewarden && cd gamewarden
docker compose up --build        # gateway, Redis, Postgres and a fake city backend on 127.0.0.1:8080,
                                 # plus HTTPS on 127.0.0.1:443 (nginx)

# in another terminal: let a player "sell" some food through the gateway
curl -s -X POST -H 'X-Dev-Player: p1' \
  -d '{"arguments":{"resource":"food","quantity":50}}' \
  http://127.0.0.1:8080/v1/tools/sell_resource/call

# ask for more than the daily cap
curl -s -X POST -H 'X-Dev-Player: p1' \
  -d '{"arguments":{"resource":"water","quantity":400}}' \
  http://127.0.0.1:8080/v1/tools/sell_resource/call

docker compose down
```

The sale prints `{"ok":true,"data":{"coins":600,"earned":100}}`. The second call prints
`{"ok":false,"code":"daily_amount_cap","message":"sell_resource: 400 needed, 250 left today"}`.
The demo city has 60 of each resource, shared by all players, so run the sale once. A second sale
gets `not_enough_food`; `docker compose down -v` resets the city. To watch it happen in about a
minute, run `scripts/demo.sh` (how to record it: [docs/DEMO.md](docs/DEMO.md)).

An expected failure comes back as a result with a machine-readable `code` and a `message` the
agent can act on, for example `invalid_arguments`, `rate_limited`, `daily_amount_cap`,
`cooldown` or `switched_off`. The agent can read it and correct itself. The demo runs with
`--dev-auth`, which trusts a header and must stay on loopback. Real deployments use OAuth (see the docs).

The same stack also serves HTTPS on `https://gamewarden.test` and `https://localhost`
(port 443; set `GAMEWARDEN_HTTPS_PORT` to use another host port). Point the domain at your machine
with a `127.0.0.1 gamewarden.test` line in `/etc/hosts`, or pick another name with
`GAMEWARDEN_TLS_DOMAIN`. An nginx service (`https`, config in `deploy/nginx/gateway.conf`)
terminates TLS with a self-signed certificate that the `tls-cert` service creates in the
`tls-certs` volume, and creates again when the domain changes. Use `curl -k`, or export the
certificate with `docker compose cp https:/etc/nginx/certs/tls.crt ./gamewarden-dev.crt` and
trust it. A container, such as the MCP bridge, can mount the volume and set
`SSL_CERT_FILE=/certs/tls.crt`. Step by step: [docs/guides/local-https.md](docs/guides/local-https.md).

Run the tests: `docker compose run --rm dev make test`. To connect Claude Desktop, see
[docs/CLAUDE-DESKTOP.md](docs/CLAUDE-DESKTOP.md).

## Status and compatibility

Version `0.7` (before 1.0; latest release `v0.7.0`, see the [CHANGELOG](CHANGELOG.md) and the [road to 1.0](docs/ROADMAP.md#road-to-10)). The pipeline, MCP endpoint, OAuth 2.1, Redis and Postgres stores, confirmations,
manifest upload and rollback, activity feed, relay, metrics, a Helm chart, optional OIDC sign-in
at consent, the studio portal, the project site and twenty-one tutorials are built. The tutorial scripts run in CI,
except the three Kubernetes ones: tutorial 11 (Docker Desktop) has been run against a real cluster,
and tutorials 9 and 18 pass with `make k8s-tutorial-check` and `make k8s-portal-check` on kind v0.33.0 (Kubernetes v1.37.0, Docker
29.10.1), with kind, kubectl and helm in a container. OIDC sign-in and back-channel logout have
been run against Dex and Keycloak. The relay client's Unity sample runs in the editor, in Mono and
IL2CPP macOS players and in WebGL. Not yet: a hosted offering, a hosted identity provider, and Unity
players on Windows and Android (see [docs/ROADMAP.md](docs/ROADMAP.md), M13).

Before 1.0, the manifest format, the signed request and some protocol details
may still change. Every such change is recorded in [docs/DECISIONS.md](docs/DECISIONS.md) and
the [CHANGELOG](CHANGELOG.md). Pin a version if you build on it.

## Features

- A manifest, written in YAML (JSON also works), becomes MCP tools. Strict validation reports every problem at once.
- Policy: rate limits counted before validation, daily caps with reserve and settle, cooldowns,
  tiers, kill switches. Policy outages fail closed.
- Signed backend calls (HMAC-SHA256, timestamp, idempotency key). Go backends can import
  [`pkg/agentsig`](pkg/agentsig); other languages follow [docs/PROTOCOL.md](docs/PROTOCOL.md).
- Player confirmations for tools marked `confirm`, and players link their agents through an
  embedded OAuth 2.1 server.
- Versioned manifests with upload, rollback and hot swap, no restart. Key rotation.
- Activity feed for players and studios. Audit stores hashes of arguments, never the arguments.
- Relay for client-authoritative games, across several gateway replicas.
- Sign-in with your own identity provider at consent (OIDC, confidential or public client), and
  back-channel logout: when a player's session ends there, the agents they linked are revoked.
- Safe to run as several replicas: with Redis and Postgres, limits, caps, the replay cache of
  signed requests and the OAuth client cap are shared, and store errors fail closed.
- Distributed tracing with OpenTelemetry, off by default: a span per pipeline stage, linked
  confirmations, no arguments or secrets in spans, and agents cannot force their calls to be traced.
- A Unity relay client (git URL package) that runs in the editor, macOS players and WebGL.
- Signature verifier examples in eleven languages and example backends in ten.
- A studio portal for staff: monitoring, stops, drafts, rollback, roles and a log.
- Metrics, health checks, an SSRF-safe connector, a Helm chart and a runbook.
- Measured, not claimed: a 1 hour soak and an overhead benchmark you can repeat
  ([results](https://elgx.me/gamewarden/project/performance/)).

The full component list is in [docs/FEATURES.md](docs/FEATURES.md).

## Design rules

1. The agent plays by the same rules as a human. No side doors around game logic.
2. Every attempt counts against rate limits, valid or not.
3. Caps reserve first and settle after, so concurrent calls cannot exceed them.
4. Policy outage means action tiers fail closed.
5. Backend results are untrusted data, never instructions.
6. The audit log stores hashes of arguments, not game data.

## Docs

- New here? [Overview](docs/get-started/overview.md), [quickstart](docs/get-started/quickstart.md), [connect an agent](docs/get-started/connect-an-agent.md) and the [glossary](docs/get-started/glossary.md)
- Guides: [all tutorials](docs/guides/index.md), [best practices](docs/guides/best-practices.md), [cookbook](docs/guides/cookbook.md), [troubleshooting](docs/guides/troubleshooting.md), [FAQ](docs/guides/faq.md)
- Concepts: [how a call flows](docs/concepts/pipeline.md), [tiers and policy](docs/concepts/tiers-and-policy.md), [players, grants and confirmations](docs/concepts/players-grants-confirmations.md)
- [Architecture](docs/ARCHITECTURE.md) and [features](docs/FEATURES.md)
- [Manifest](docs/MANIFEST.md)
- [Signed request protocol](docs/PROTOCOL.md)
- [Security model](docs/SECURITY-MODEL.md)
- [Runbook](docs/RUNBOOK.md) and [releasing](docs/RELEASING.md)
- [Roadmap](docs/ROADMAP.md), [decisions](docs/DECISIONS.md)

## Contributing and security

Small, focused pull requests are easiest to review. Read
[CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md). Report vulnerabilities privately,
see [SECURITY.md](SECURITY.md).

This is an independent project. It contains no code, data or API details from any employer or
real game. The example game is fictional.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE). Contributions are accepted under
Apache-2.0.
