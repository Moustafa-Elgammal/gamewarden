# Roadmap

Technical milestones only. Each one ends with something demonstrable. Dates are not set: this is a
solo, spare-time project. Milestone numbers are kept as they were, so references in
[DECISIONS.md](DECISIONS.md) and the code still point at the right place. Releasing, repository
settings, documentation and launch tasks are not milestones: they are in
[LAUNCH-CHECKLIST.md](LAUNCH-CHECKLIST.md) and [RELEASING.md](RELEASING.md).

| Milestone | Deliverables | Exit criterion | Status |
|---|---|---|---|
| M0 Foundations | Core types, manifest validator, in-memory policy, signing, REST connector, audit, pipeline, dev API | An end-to-end call through a signed backend with caps, cooldown and audit | Done |
| M1 MCP transport | Official Go SDK, runtime tool registration from the manifest, streamable HTTP, YAML manifests, conformance suite | An MCP client lists and calls tools through the gateway | Done |
| M2 Policy engine | Redis-backed policy, concurrency tests, confirmations in Postgres, kill switches | Concurrent reserves never exceed a cap; Redis-down behavior matches the spec | Done |
| M3 Auth | Protected resource metadata, token validation, authorization server with link tickets and consent, grants and revocation, OIDC login at consent | A scripted PKCE client completes the flow; wrong-audience and revoked tokens are rejected | Done. OIDC is tested against a fake provider, Dex (tutorial 8) and Keycloak (`scripts/oidc-keycloak-check.sh`), not yet against a hosted provider |
| M4 Studio and player APIs | Manifest upload and rollback, key rotation, grant list and revoke, activity feed | A studio onboards with a manifest and no backend code | Done |
| M5 Relay | WebSocket hub, signed tickets, multi-replica routing over Redis, wire protocol v1.1, C# reference client | A sample game is played by an agent through the relay | Done. The C# client's Basic sample runs in the Unity editor against the real gateway (`E2E~/unity/run.sh`); tutorial 10 walks the flow with the console sample |
| M6 Hardening | Metrics and ops listener, SSRF-safe connector and injection tests, Helm chart, Grafana dashboard, alerts, runbook, load and soak tools | Pilot-ready in Coach mode | Done. A 1 hour soak: 359,763 calls at 99.9 per second, p99 6.5 ms, 1 failure, flat memory, Redis keys and Postgres connections |
| M10 Pilot controls | Studio-signed kill switch API, `--max-scope` coach cap, request body limits, server timeouts, key rotation without restart | A pilot runs in Coach mode with a kill switch the studio can reach, then Operator mode by raising one flag | Done |
| M12 Audit and integration hardening | Audit batching writer proven in a 15 minute soak (done), audit table partitioning with a retention job ([design](design/audit-partitioning.md)), OIDC against Keycloak and a public-client mode (both done), the Helm chart run on a real cluster (done on Docker Desktop, which found and fixed a migration race, and on kind v0.33.0 with Kubernetes v1.37.0), the C# relay client run in Unity and packaged for the Unity Package Manager | A pilot can run for weeks without Postgres bloat, with a common identity provider, and a Unity developer can install the client from a package | Done. The audit batching soak and the audit table baseline (3.5 hours with the hourly prune: the table levels off and vacuum keeps up) are in the runbook, so partitioning is closed as not needed yet (`docs/design/audit-partitioning.md`; a longer run is one click with the `soak-audit` workflow). OIDC runs against Dex and Keycloak, including back-channel logout. The Helm chart runs on Docker Desktop and kind. The Unity relay client installs from a git URL and runs in the editor, in Mono and IL2CPP macOS players and in WebGL |
| M13 Pilot readiness on real infrastructure | OIDC against one hosted identity provider; the Unity relay client in Windows and Android players; the audit prune at a 30-day volume on a clean runner; a one page go-live checklist | A studio can run a pilot on its own identity provider and players, with every setting it needs on one page and the long-run cost of the audit table measured | In progress: the checklist and the audit prune are done. See "M13 notes" below |
| M14 Gateway admin API | Signed endpoints for staff: linked agents, active players, connected game clients, calls per tool, any manifest version, manifest check without publishing | A signed script can fetch the data of every portal screen (tutorial 6, step 8c) | Done |
| M15 Portal base | `cmd/portal` service with its own database, sign-in through the studio's identity provider, roles, several games, Docker and Helm | Two roles see different things across two games | Done |
| M16 Portal monitoring | Overview, tools, activity, and the three player views | A team lead finds who used a tool today | Done |
| M17 Portal tool management | Stop and start, upload, form editor, compare, publish, rollback, optional second approval | A tool is changed and rolled back without a command line | Done |
| M18 Portal local accounts | Email and password with required two-factor, reset links made by an admin, custom roles | A studio without an identity provider can run the portal | Done |
| M19 Portal hardening | Security review, accessibility audit, load test, tutorial, runbook | The portal ships in a release | Done, ships since v0.6.0 |
| M20 Game economy | Limits for the whole game, daily totals, limits for groups of players and for a season, a comparison of players with and without an agent, and all of it in the portal ([design](design/game-economy.md), [second part](design/groups-seasons-comparison.md)) | A studio can say what agents did to its economy on a day, and what the most is that they can do | Built, ships in the release after v0.7.0 |

## M13 notes

In progress. Items 1 and 2 need access (a provider tenant, Unity build
modules and a device) before they can start.

**Why this milestone.** M0 to M12 built and tested the gateway against local stand-ins: Dex and
Keycloak, Unity on a Mac, a laptop soak. A pilot runs on the studio's own identity provider and
players, and for weeks. These four items close the gaps that only real infrastructure shows.

- **OIDC against one hosted identity provider** (Google, Microsoft Entra ID or Okta, whichever a
  pilot studio uses). The design note names this as the one untested part: a vendor can differ in
  which claim carries a stable player id, how it rotates keys, and whether it sends back-channel
  logout. Needs a tenant at that provider. Exit: tutorial 8's flow and the back-channel logout
  check pass against it, and the runbook has its notes.
- **Unity players on Windows and Android.** The client runs in the editor, in macOS players (Mono
  and IL2CPP) and in WebGL. Windows and Android need their Unity build modules and a machine or
  device to run on. Exit: `E2E~/unity/player.sh` (or a sibling) passes on both.
- **The audit prune at a 30-day volume.** Done: at 260 million rows the hourly prune takes under a
  second and partitioning is still not needed. A backlog of several days made some inserts too slow
  and lost events, so the gateway now prunes in portions. Numbers and limits are in the
  [design note](design/audit-partitioning.md).
- **A one page go-live checklist.** Done: [guides/go-live-checklist.md](guides/go-live-checklist.md),
  linked from the chart's README, with a sample production values file and
  `make golive-check VALUES=...`, which checks a values file against it.
- **A check of the running setup, and a guide for the first pilot.** Done: `gwctl preflight` checks
  a setup from outside, and [guides/first-pilot.md](guides/first-pilot.md) starts read only. They do not
  replace the two open items above: preflight checks the identity provider's discovery and keys, but
  cannot sign anybody in.

**Not in M13.** A hosted offering: whether to run GameWarden for studios is a product decision,
not an engineering milestone.

## Portal notes (M14 to M19)

The portal goes ahead while the two M13 items that need outside access wait. Why it is a separate
service: [DECISIONS.md](DECISIONS.md#studio-portal-a-separate-service-on-the-admin-api). Local
passwords come late on purpose: they are the riskiest part, and sign-in through an identity provider
covers most studios.

Operating the portal is done: its secret can be replaced in place, staff see and remove open links, and it
has metrics with alerts. The preview of a draft's limits is done too. The design is in
[portal-next-contracts.md](design/portal-next-contracts.md).

## Road to 1.0

Version 1.0 is a promise, not a grade: from 1.0 on, the manifest format, the signed request, the
studio and admin APIs and the store interfaces change only in a new major version. Until then a
minor release may change them, with an entry in [DECISIONS.md](DECISIONS.md) and the
[changelog](../CHANGELOG.md). 1.0 is tagged when all four of these hold:

1. **M13 is done**, including OIDC sign-in and back-channel logout against at least one hosted
   identity provider.
2. **One pilot studio has run it in production for a few weeks**, on its own identity provider
   and players, and what it found is fixed or recorded.
3. **One or two minor releases in a row ship with no breaking change** to the manifest, the signed
   request, the studio and admin APIs, or the store interfaces (`policy`, `confirm`, the auth
   store, `studiosig.ReplayStore`, `auth.RateLimiter`).
4. **[RELEASING.md](RELEASING.md) has a compatibility and deprecation policy**: what 1.x
   promises, which surfaces it covers, and how a change is announced before anything is removed.
