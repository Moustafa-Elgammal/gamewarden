# FAQ

## The basics

### How is this different from letting the agent call my REST API?

The agent would hold credentials and act with no limits. With the gateway the agent holds a token
for one player, sees only the tools you list, and every call passes tiers, rate limits, caps,
cooldowns and optional player approval before your backend sees a signed request. Your backend
never has to trust an agent. See [how a call flows](../concepts/pipeline.md).

### Does my backend need new code?

For a REST game, no new endpoints: the manifest maps tools onto the endpoints you have. You must
verify the signature the gateway adds, so your backend knows the call came from the gateway and
which player it is for. Go backends can import `pkg/agentsig`. Other languages follow
[PROTOCOL.md](../PROTOCOL.md), which is a few lines of HMAC.

### What does the agent see?

A list of tools with names, descriptions and parameter types, taken from your manifest, and results
with a machine-readable `code` when something fails. Coach grants see read tools only.

### Which agents work?

Any MCP client that speaks streamable HTTP and OAuth 2.1 can connect to `/mcp`. Desktop clients that
only run local stdio servers use the `gwbridge` stdio bridge. See
[connect an agent](../get-started/connect-an-agent.md).

## Safety

### Can the agent bypass the gateway?

Not through the gateway's design. The agent only has a token that works at `/mcp`. Your backend
accepts a call only with a valid signature, a fresh timestamp and a one-time idempotency key, and
the signing key is not in the agent's hands. Keep your backend closed to unsigned callers, or this
stops being true.

### What if Redis is down?

Policy checks fail closed: every call, reads included, gets `policy_unavailable` and nothing reaches
your backend. See [tiers and policy](../concepts/tiers-and-policy.md).

### What if Postgres is down?

Calls to tools with `confirm: true` fail closed with `confirmation_unavailable`. OAuth token
checks fail, so MCP calls are refused, and studio endpoints answer 503. The [runbook](../RUNBOOK.md)
lists what each outage does.

### Can a player's chat text steer another player's agent?

Only if your backend echoes it in a tool result. Backend output is data, but a model may still
follow instructions in it. Do not return other players' free text. See
[best practices](best-practices.md).

### What stops a runaway agent?

Every attempt counts against a per-player rate limit, valid or not. Cooldowns and daily caps bound
what it can change. A player can revoke the agent at once. Your studio can remove a tool by
uploading a manifest without it.

### What stops ten thousand agents that each keep their limits?

A limit for the whole game: `game_per_day_calls` and `game_per_day_amount` count all players together. When it is used up, the tool
is refused for every agent until midnight UTC. An alert tells you at 80 percent. It needs a gateway from v0.8.0 on. See
[tutorial 19](../tutorials/19-see-and-limit-the-economy.md).

### Does the gateway know how much players spend?

No. It adds up what its own tools did, for each tool and day, without players. `gwctl compare` can compare the spending of players with
and without an agent. It does that on your computer, without a key and without the network. Your payments are never sent to the gateway. See
[tutorial 21](../tutorials/21-compare-players-with-and-without-an-agent.md).

### Is there a panic button?

Yes. In the [studio portal](../tutorials/14-handle-an-incident-in-the-portal.md) it is the button **Stop**.
Without the portal, the kill switch endpoints (`PUT /v1/studio/switches`, signed with the admin key) turn a tool,
a player or the whole game off, and the next call on every replica is refused with `switched_off`.
Turn it back on the same way. See [PROTOCOL.md](../PROTOCOL.md#studio-kill-switch-endpoints) and
[tutorial 6](../tutorials/06-go-live.md). Uploading or rolling back a manifest, or revoking grants,
also work without a restart.

### What is in the audit log?

One event per attempt: time, tenant, player, tool, tier, outcome, code and a SHA-256 hash of the
arguments. The arguments themselves are never stored. See [audit events](../reference/audit-events.md).

### Can I trace a call through the gateway?

Yes, with OpenTelemetry, off by default. Set `OTEL_EXPORTER_OTLP_ENDPOINT` (or `--otel`) and each
call gets a span per pipeline stage, the signed request to your backend carries `traceparent`, and a
confirmation's ask, approval and retried call are linked. Spans hold the tool, tier, tenant, player,
outcome and argument hash, like the audit log, never the arguments, results or secrets. An agent's
own `traceparent` is only linked, so it cannot make the gateway trace its calls. See the runbook,
[Tracing](../RUNBOOK.md#tracing).

### What happens when a player logs out of our identity provider?

With OIDC sign-in and `--oidc-backchannel-logout`, the provider tells the gateway, and the agents the
player linked through sign-in are revoked. Without it, those agents keep working until the player or
the studio revokes them. See
[tutorial 8](../tutorials/08-sign-in-with-your-identity-provider.md#when-the-player-logs-out-back-channel-logout).

### How long are events kept?

`--audit-retention` sets it, 30 days by default, and `0` keeps them forever. The gateway also logs
each event to stdout as JSON.

## Running it

### Is it multi-tenant?

A gateway process serves one tenant, set by `--tenant`. Tenant isolation with row-level security in
Postgres is planned, not built. Run one deployment per studio for now.

### Is there a hosted version?

No. You run it. Hosting is an open question in [DECISIONS.md](../DECISIONS.md).

### How do I run more than one replica?

Configure Redis and Postgres first. With them every replica shares the limits and caps, the replay
cache of signed studio requests, the link code and registration limits and the OAuth client cap.
Without them each replica keeps its own, and a player could get the budget twice. The Helm chart in `deploy/helm/gamewarden` runs several ([tutorial 9](../tutorials/09-run-it-on-kubernetes.md)).

### What does it cost to run?

The gateway is one small static Go binary. It needs Redis (6.2 or later) and Postgres for production use. The
repository has load test tooling (`test/load`) so you can measure your own numbers.

### Can I change the rate limits?

Not by flag. They are fixed at 120 reads and 30 actions per player per minute. Use caps and
cooldowns in the manifest to shape behavior.

### Can I update tools without a restart?

Yes. Upload a manifest with the admin key, and roll back to any earlier version. Replicas pick up the
change within `--manifest-poll`.

## Games

### My game logic runs in the client, for example in Unity. Can I use it?

Yes, with the relay. Mark tools `"backend": "relay"` and the game client opens an outbound WebSocket
with a ticket your backend mints. Calls go down that socket. See the relay section of
[PROTOCOL.md](../PROTOCOL.md) and [tutorial 10](../tutorials/10-connect-a-unity-game-through-the-relay.md).
There is a C# client packaged for the Unity Package Manager (install it from the git URL in its
README), with a sample that runs against the real gateway in the Unity 6.3 editor and in Mono and
IL2CPP macOS players, and in a WebGL player in headless Chromium (list your page's origin in
`--relay-allowed-origins`). Mobile and Windows players have not been tried yet.

### Which backend languages are supported?

Any. The contract is a manifest plus a signed HTTP request. Go has a library, and
[`examples/signing`](https://github.com/Moustafa-Elgammal/gamewarden/tree/main/examples/signing)
has a short verifier with tests in eleven languages (Go, Python, TypeScript, C#, Java, PHP, Ruby,
Elixir, Rust, Dart and Swift). [Tutorial 3](../tutorials/03-accept-signed-calls.md) runs them all
and puts ten of them in front of the same example backend.

### Can the agent do things a player cannot?

It should not. The backend stays authoritative for energy, cooldowns and the economy, and the
agent gets no side door.

### Is there a safe test game?

Yes. `examples/city` is a fake backend that runs with `docker compose up`, and the separate
`tinycity-mock` repository is a fictional game for testing.

## Project

### Is it production ready?

It is a `0.8` release, before 1.0 (see the [road to 1.0](../ROADMAP.md#road-to-10)). The manifest format, the signed request and some protocol details may still
change, and each change has an entry in [DECISIONS.md](../DECISIONS.md) and the changelog. Pin a
version.

### How do I report a security problem?

Privately, see [SECURITY.md](../../SECURITY.md). Do not open a public issue.

### How do I contribute?

Read [CONTRIBUTING.md](../../CONTRIBUTING.md). Add tests for behavior changes and
put compatibility changes in `docs/DECISIONS.md` first.

## Limits for some players

These need a gateway from v0.8.0 on.

### Can new accounts get less, or subscribers more?

Yes. Put the strict limit into `caps`, which holds for everybody, and give groups such as `established` and `subscriber` a higher
one. Your backend says who is in a group. See
[tutorial 20](../tutorials/20-limits-for-groups-and-seasons.md).

### Should we sell higher limits?

Not in a game where players compete. An agent that may do more for money is pay to win. See the
[best practices](best-practices.md#the-whole-game-know-the-largest-effect-of-one-day).

### Does a group change at once?

Within 15 seconds on every replica.

### Can an agent find out its group, or change it?

No. Only a request signed with your studio key sets a group. It is not in the tool list and not in a refusal. An agent can see how
much its player has left today, as before.

### Do agents make players stay longer?

`gwctl compare` shows both groups next to each other. It is a comparison, not a proof, because keen players are more likely to link
an agent. A fair test gives the feature to a random half.

## Studio portal

### Do we need the portal?

No. The gateway does not depend on it. Without it, your staff use the signed admin endpoints, `gwctl` and
your own tools. With it, they need only a browser. When the portal is down, players notice nothing.

### Can one portal manage several games?

Yes. Each game has its own gateway and its own admin key, and each person has a role for each game. See
[give staff the right access](../tutorials/16-give-staff-the-right-access.md).

### Do we need an identity provider?

No. The portal can keep accounts with a password and an authenticator app. If you have a provider that supports
OpenID Connect, use it: people who leave the studio then lose their sign-in in one place. See
[connect the portal to your studio](../tutorials/17-connect-the-portal-to-your-studio.md).

### Which release has the portal?

v0.6.0 and later. The image is `ghcr.io/moustafa-elgammal/gamewarden-portal`.
