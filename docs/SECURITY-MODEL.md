# Security model

The gateway sits between an AI agent and a game economy. The main threats are untrusted
text steering the agent, a backend reached where it should not be, one studio touching
another's data, and runaway agents.

## Tiers

| Tier | Examples | Controls | v1 |
|---|---|---|---|
| read | state, inventory, prices | rate limit | enabled |
| safe | collect, repair, plant | rate limit, cooldown | enabled |
| medium | build, buy, sell | rate limit, cooldown, daily caps | enabled |
| sensitive | gifts, paid currency, deletion | human confirmation | disabled |

## Rules

1. **Same rules as a player.** The backend stays authoritative for energy, cooldowns and
   the economy. The agent never gets a side door.
2. **Every attempt counts.** Rate limits are charged before validation.
3. **Reserve, then settle.** Caps are claimed before the call and released only if the game certainly
   did not act. A call that was cut off counts: its cap is kept, its approval is used and its cooldown
   starts ([table](PROTOCOL.md#when-a-call-counts)).
4. **Fail closed.** If the policy store is unavailable, calls are refused.
5. **Static tool descriptions.** They come from the uploaded manifest, never from runtime data.
6. **Untrusted results.** Backend output and player-written text are data, size-limited
   and never copied into instructions.
7. **Signed requests.** The backend only trusts `X-AG-Player` after verifying the signature.
8. **The studio says who a player is.** Only a request signed with the studio key can put a player into a group with other
   limits. The agent and the game client never send a group.
9. **Hashed audit.** Events store a SHA-256 of the arguments, not the arguments.

## Implemented in M0

Rules 1 to 4, 7 and 9 are implemented and tested since M0. Rules 5 and 6 came with the MCP layer (M1), rule 8 after v0.7.0.

## Kill switches (M2)

A `policy.Switch` turns off everything matching a tenant, tool and player (empty fields are
wildcards). It is checked first in `Admit` and again in `Reserve`, answers `switched_off`, and
is not charged to the rate limit. A switch blocks every tier it matches, reads included. If the
switch store errors, `Admit` fails closed. Denials are audited like any other. The studio sets
switches through `/v1/studio/switches`, signed with the admin key (never the player key). Every
change is an audit event with the acting admin, and a failed store write is a `503`, not a
silent success.

## OAuth and grants (M3)

The gateway is an OAuth 2.1 resource server with an embedded authorization server (decisions in
`docs/DECISIONS.md`, "Auth (M3)"). Without `--dev-auth`, `/mcp` accepts only bearer tokens and the
header-trusting dev API is not mounted.

- Tokens are opaque and stored as SHA-256. Access tokens last 15 minutes, refresh tokens rotate, and
  replaying a rotated refresh token revokes the whole grant.
- An authorization code belongs to the grant of the consent and never makes a new one. When the grant is
  revoked, a code that was not redeemed yet is worth nothing.
- PKCE S256 is mandatory. Codes are single use, last 60 seconds, and are bound to client,
  redirect URI and challenge. A failed exchange still burns the code.
- Audience binding: `resource` must equal the gateway's MCP URL at authorize and token time, and
  the resource server rejects any token whose grant has another resource or tenant.
- Revocation is per grant and immediate, because every request looks the token up.
- Redirect URIs: https, or http on literal loopback (any port). Errors before the client and
  redirect URI are verified are shown to the player and never redirected. Later errors redirect
  with `state` and `iss` (RFC 9207, mix-up defence).
- Consent page: the client name is HTML escaped, the page sets `X-Frame-Options: DENY`,
  `frame-ancestors 'none'`, a CSP with no scripts, `form-action` limited to the page and the
  client's redirect origin, `no-store` and a `same-origin` referrer policy. A missing or unknown
  decision is a denial. A browser can send the form only from this page: the two form posts
  (`/authorize` and `/authorize/oidc`) answer `403` when `Sec-Fetch-Site` or `Origin` names another site.
- Link tickets (`XXXX-XXXX`, 40 bits, 5 minutes, single use) are minted by the studio backend
  with a signed request (`agentsig`, replays refused). Guessing is limited to 10 attempts a minute
  per address, and every failure looks the same.
- Studio-signed requests (link tickets, grants, confirmations) share one verifier
  (`internal/studiosig`). It checks the signature, requires a player, and accepts each
  (key id, idempotency key) pair once for twice the skew window, on every method and every
  endpoint. A pair is recorded only after the signature verified, so an attacker without the
  key cannot fill or poison the cache. The in-memory cache is capped; at the cap it fails closed
  (503) and never evicts early. With `--redis-addr` the pairs live in Redis, shared by every
  replica, and a Redis error fails closed (503). A captured approve, deny or revoke cannot be
  replayed, on any replica.
- OIDC back-channel logout (`--oidc-backchannel-logout`, off by default): the identity provider
  POSTs a logout token to `/authorize/oidc/backchannel-logout`, an unauthenticated endpoint. The
  token is trusted only after the go-oidc adapter verified its signature against the provider's
  JWKS (the asymmetric `--oidc-algs` only, never `none` or HS) and every claim rule of Back-Channel
  Logout 1.0 section 2.6 passed: issuer, audience, `iat` at most 5 minutes old, the logout event,
  `sub` or `sid`, and no `nonce` (so an ID token cannot be posted instead). Its `jti` is accepted
  once, in Redis across replicas when `--redis-addr` is set, and claimed before anything is
  revoked, so a replay revokes nothing. A valid token revokes the grants recorded at OIDC sign-in
  for that IdP account (by `sub`, or by `sid` when the token has no `sub`); link code grants are
  never touched. A replay cache or store error answers 400 and accepts nothing. Refused tokens are
  counted per address (20 a minute per process, then 429 without verifying), so forged tokens with
  unknown key ids cannot turn the endpoint into a flood of JWKS fetches at the IdP.
- Known limits: the authorization server state is in memory (lost on restart) unless it uses
  Postgres, and dynamic client registration is unauthenticated (rate limited and capped, see
  below). The link code limiter and the registration rate limit are per client address; with
  `--redis-addr` they are counted in Redis, so every replica shares one budget. The client cap
  (`--max-clients`) counts live clients in the auth store (an active grant, or registered less
  than `--client-grace` ago), so with Postgres every replica shares it and a restart does not
  reset it; the hourly prune frees clients that never linked. It bounds registration only: a
  pruned but old client that a player links again can take the live count over the cap until
  clients are pruned. With the memory store the cap is per process.

## Manifest uploads (M4)

- Manifest upload, list and activate are signed with a separate admin key, never the player-call
  key, and go through their own replay checked verifier. Without `GAMEWARDEN_ADMIN_SECRET` they are not mounted.
- Uploads are validated before they are stored. Rollback validates again. A failure changes nothing.
- Every version records the signed actor and a hash. Every upload and every rollback is an audit event
  with the acting admin, so each change to what agents can call is attributable.
- Studio and admin keys rotate without downtime: the verifier accepts a set of keys, loaded from
  key files and reloaded on SIGHUP. A failed reload keeps the keys in use. Secrets are never
  logged; a reload logs the key ids added and removed. The replay cache survives a rotation.
  With `--studio-keys-only` and `--admin-keys-only` the key from the environment is retired too, and
  `--backend-key-file` rotates the key that signs calls to the backend, so no key needs a restart.

## Activity feed (M4)

- The player feed is signed with the studio key and filtered to the signed player and the gateway
  tenant on the server. Query parameters cannot change either. The admin feed needs the admin
  key, so a leaked studio key cannot read other players' activity.
- Rows hold the argument hash, never the arguments, and no tenant. Replays are refused and
  responses are `no-store`.
- The log holds who allowed what, not only what agents did: each approval and denial, each new link and
  each end of one is an event with the tier `player` (`TestDecisionsAreRecorded`, `TestLinksAreRecorded`).
  They hold no link code, token or argument.
- Every attempt is counted and recorded, also for a tool that does not exist, is disabled or is outside
  the grant (`TestEveryAttemptIsCountedAndRecorded`). The name an agent makes up is not stored: events and
  metrics say `(unknown)`, which no manifest can use as a name.
- Events are deleted after `--audit-retention`. The in memory store holds only the newest 10000.

## Staff endpoints (M14)

- `/v1/studio/admin/*` needs the admin key. It shows every player of the gateway's tenant: linked
  agents, recent activity, connected game clients and calls per tool. Never arguments, tokens or
  their hashes.
- The gateway knows one admin key, not people. `X-AG-Player` is the name the caller gives for the
  acting admin. Whoever holds the key can put any name there, so a portal that signs for its staff
  must check who they are and what they may do first.
- Revoking an agent needs the player and the grant id, and is an audit event (`admin.grant.revoke`).

## The game's economy (M20)

| Threat | Control |
|---|---|
| The effect of all players together | A limit for the whole game, claimed in the same atomic step as the player's |
| A few players who use up the day for everybody | The limit for the game is at least 10 times the one for a player, for every group and season |
| A limit for everybody that depends on a player's client | Limits for the game and `result_field` are not allowed on `relay` tools |
| A call whose agent leaves | For tools with a limit for the game the gateway finishes the call, and the game's answer decides |
| Numbers that are too large to count | Every limit and the sum for the game have a highest value, and sums never wrap around |
| Who is in a group | Only a request with the studio key says it. No tool list and no refusal names a group |
| A player the gateway was not told about | Gets `caps`, which is the place for the strict limit |
| A store that fails | Calls of tools with `caps_by_group` are refused until the group is known |
| Persons in the statistics | No player is stored in the daily totals, and amounts never go into the audit log |
| Payments | `gwctl compare` needs no key and no network, and its output has no player id |

What stays with you:

- Redis with persistence, when you rely on a limit for the whole game. A Redis that lost its data starts the day again.
- The alert at 80 percent: when the limit is used up, the tool is refused for every agent until midnight UTC.
- The file that `gwctl agent-players` writes. It holds player ids. It is readable only by you: keep it on one computer, do not mail it,
  and delete it after use.
- The access log of your proxy. Requests of staff name a player in the query, so leave the query of `/v1/studio/` out of that log.

## Studio portal (M15 to M19)

The portal turns one admin key per game into people with roles. It is meant for a private network. The
decisions are in [DECISIONS.md](DECISIONS.md#portal-sign-in-provider-accounts-invites-and-sealed-keys).

| Threat | Control | Test |
|---|---|---|
| Somebody without an account | Every route but sign-in asks for a session. Joining needs a one-time link | `examples/portal/check.sh`, "from outside" |
| A stolen database | Admin keys and authenticator secrets are encrypted under a secret that is not in it. Sessions and links are stored as hashes, passwords as PBKDF2 | `internal/portal/portal_test.go`, `password_test.go` |
| Guessing passwords | A second factor for everybody, a lock after five tries, one answer for every failure | `internal/portal/local_test.go` |
| Staff who give themselves more | Nobody can give, change or reset more than they have, and links are checked again when used | `TestCustomRoles`, `TestResetLinkDoesNotOutliveAPromotion` |
| Using a stored admin key through another host | A new gateway address needs the key again, and redirects are not followed | `internal/portal/handler_test.go` |
| Another website using a signed-in browser | Cross-site requests are refused, SameSite cookie, no framing | `examples/portal/check.sh` |
| Text from players or agents that runs as code | React escapes it, the policy allows no inline script, and exports escape formulas | `internal/portal/monitor_test.go` |
| A flood of sign-ins | Hashing takes at most half of the processors, and sign-ins that fail take no room | `scripts/portal-load.sh`, `TestFailedSignInsTakeNoPlace` |
| Somebody who was just blocked | Access is read for every request, and again before every change, whatever it waited for | `TestBlockedWhileTheRequestWaits` |
| A change that leaves no trace | A change goes on when the browser leaves, and is in the staff log. When the gateway gives no clear answer, the log says so | `TestTheBrowserLeaves`, `TestNothingIsStoredWithoutALogEntry` |
| One person or one gateway that takes the stop button from everybody | Limits for each person, and turns for large documents. Stopping a tool needs no turn | `TestTooManyCalls`, `TestStoppingNeedsNoPlace` |
| A strange answer from a gateway | A size limit, and one broken part of a page leaves the others | `TestReadAnswer`, `examples/portal/check.sh browser` |
| Links in an access log | The codes of invites and reset links are never in an address that a server sees | `TestInvitesStayOutOfAddresses` |
| A leaked portal secret | It can be replaced in place, and a replica with the old one cannot store. The admin keys must be rotated at the gateways too | `TestReplaceTheSecret`, `TestSetWriteKeyWaitsForWritesUnderWay` |
| A lost portal secret, or `--reseal` with a wrong one | Unreadable values are never deleted. Going on without them needs their exact number, and is in the staff log | `TestTheSecretIsLost`, `TestAcceptedByMistake` |
| A link sent to the wrong person | Staff who may give the same access can remove it. The list has no code and no hash | `TestOpenLinks` |
| Names in metrics | Labels are fixed words, routes and status codes, on a listener of their own | `TestMetrics` |
| A limit preview that shows players or slows the game | Totals only, never a player, and nothing new is stored. The tenant is the gateway's own. One at a time in each gateway process, 15 seconds, 200,000 pairs of player and tool, 20 an hour for each person. Everybody who can see the game can use it | `internal/adminapi/preview_test.go`, `TestWhoMayPreview` |
| Made-up sign-in codes | They count as failed sign-ins, not as a provider that is down | `TestSignInFailuresOfTheProvider` |

What stays with you:

- TLS, the private network, a rate limit per address, and blocking people who leave.
- A person who manages games chooses which addresses the portal calls. Give that right only to people you
  trust with the network it is in.
- A second person to publish is a check among colleagues. Somebody who manages games can turn it off, and
  somebody who manages staff can invite another account for themselves. Both are in the staff log.
- A restored backup brings back the people, sessions and links of its time. See the
  [runbook](RUNBOOK.md#back-up-the-portal).

## Backend calls and argument injection (M6)

The connector sends signed requests to the studio's backend. Arguments come from an agent, so
they are untrusted. What the gateway does:

- **SSRF-safe dialer.** The connector refuses to connect to loopback, private (RFC 1918, unique
  local), link-local (including the 169.254.169.254 metadata address), multicast, unspecified,
  carrier-grade NAT and other special-purpose ranges. IPv4-mapped IPv6 forms are judged as the
  IPv4 address. The check runs on the address being connected to, after DNS resolution, so DNS
  rebinding cannot slip past it. The environment proxy is never used.
  `--backend-allow-private` turns the check off for a backend on a private network (the compose
  demo does). Keep it off in production unless the backend host is yours.
- **No redirects.** A 3xx from the backend is not followed, so a signed request cannot be bounced
  to another host. The call ends as `outcome_unknown`.
- **Path placeholders.** Values are percent encoded as one path segment. Empty, `.` and `..`
  values are refused, because encoding leaves dots alone and they would move the request.
- **Query and body.** Values are encoded or JSON encoded, never concatenated.
- **Signed headers.** The player and call identifiers must be printable ASCII, 1 to 128 bytes.
  Anything else is refused before signing, so CR, LF and NUL cannot reach a header.
- **Argument checks.** Exactly one JSON object (extra data after it is refused), known
  parameters only, integers compared as integers (no float rounding at the bounds), numbers
  that do not fit are refused, strings are exact matches against enums and at most 4096 bytes.
  A duplicate key resolves to the last value, and that value is the one validated and forwarded.

| Threat | Control | Test |
|---|---|---|
| Agent makes the gateway call an internal service or the cloud metadata address | Dialer refuses blocked ranges, no redirects, no proxy | `internal/connector/ssrf_test.go` |
| Argument rewrites the request path (`../`, `%2f`, `.`) | Segment encoding, dot and empty values refused | `internal/connector/inject_test.go` |
| Argument adds query parameters or headers | Query encoding, identifier check before signing | `internal/connector/inject_test.go` |
| Oversized, nested or odd JSON | Strict decode, string limit, integer range in int64 | `internal/gateway/validate_inject_test.go` |
| Duplicate or trailing JSON that shows the validator one thing and the backend another | Extra data refused, last duplicate wins for both | `internal/gateway/validate_inject_test.go` |
| Oversized request body | Front door cap before any handler reads (1 MiB, 64 KiB for OAuth and studio, manifest upload its own), clean 413 | `internal/bodylimit` tests |
| Many large requests from anybody | Headers up to 32 KiB. Bodies above 64 KiB take turns: eight at a time, and four manifests, only for a key id that exists | `TestLargeBodiesTakeTurns`, `TestLargeBodiesBeforeTheSignature`, `TestServerRefusesHugeHeaders` |
| A small manifest that is huge once it is read | Limits on YAML aliases, nesting and values, one manifest at a time | `internal/manifest/hostile_test.go` |
| A stopped tool that starts by itself | Kill switches are recorded in Postgres. When Redis loses them, calls wait until they are back | `TestSwitchesOutliveRedis`, `TestRecordDown` |
| Staff who read too much | Their queries take turns and leave most database connections to players' calls. Reads leave room for the kill switch | `internal/audit/throttled_test.go`, `TestReadsLeaveRoomForChanges` |
| An action whose result is not known | A call that may have reached the game counts | `TestWhatCountsWhenTheGameFails` |
| A pilot that must not act yet | `--max-scope coach` caps every grant at read only, at the consent page, token issue and call time | `internal/auth/maxscope_test.go`, `internal/mcpserver` |

Not covered here: a circuit breaker per backend.

## Preflight (`gwctl preflight`)

- It sends `GET` for one read tool, reads public metadata, posts an empty object to `/mcp` without a token,
  and sends `PING` and `INFO` to Redis after signing in. It never calls a tool that acts.
- It follows no redirect and uses no proxy. It calls private backend addresses only when told to, and reads at
  most 1 MiB of an answer.
- Its output holds no secret, response body, address or path of the read tool, and what libraries log by
  themselves is dropped. Secrets come only from the environment.

Tests: `internal/preflight/preflight_test.go`, `cmd/gwctl/preflight_test.go`.

## Planned

Tenant isolation with row-level security, envelope encryption for signing secrets, circuit
breaker per backend.

## Reporting

See [SECURITY.md](../SECURITY.md).

## Public OAuth endpoint hardening (M3)

- `POST /register` is limited to 10 registrations per hour per address (every attempt counts),
  and at most 10000 live clients are registered (`--max-clients`, counted in the auth store and
  shared by every replica with Postgres; see "Known limits" above). Redirect URIs must be unique and at most 2048 bytes, and
  `client_name` must be printable text.
- **Client address behind a proxy.** The ticket limiter and the registration limiter key on the
  connection's address by default, so behind a reverse proxy every player shares one budget. The
  `ClientIPHeader` setting makes them use the first value of a header such as `X-Forwarded-For`.
  Set it ONLY when the proxy overwrites that header on every request and clients cannot reach the
  gateway directly. Otherwise any client can choose its own address and evade the limits entirely.
  A missing or unparsable header falls back to the connection address.
- An IPv6 address counts as its /64 network, because one customer has at least that many addresses.
- CORS (`Access-Control-Allow-Origin: *`, no credentials) exists only on the discovery metadata,
  `/register` and `/token`. `/authorize`, `/v1/studio/*` and `/mcp` send no CORS headers.
