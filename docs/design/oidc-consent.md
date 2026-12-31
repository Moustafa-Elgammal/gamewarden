# Design: OIDC sign-in at the consent page

Status: **built** (M3). Option (i), the `go-oidc` verifier, was chosen; see "Decision". Run it with
the [runbook section](../RUNBOOK.md#sign-in-with-your-identity-provider-oidc). Back-channel logout
is built too (M12, opt in); see "OIDC Back-Channel Logout".

## What it is for

Today a player proves who they are at the consent page with a **link code**. The studio's
backend, which already has the player logged in, mints a single-use ticket through the signed
`POST /v1/studio/link-tickets` call and shows the code to the player (see
[players, grants and confirmations](../concepts/players-grants-confirmations.md)).

That works well when the studio has a web backend with a logged-in session. It works badly when:

- the studio has no website, only a game client, and cannot show a code at the right moment;
- the studio already runs single sign-on (an OIDC identity provider, "IdP") and wants players to
  use it, with no copy and paste.

OIDC at consent adds a second way in. The consent page gets a button, **Sign in with your game
account**. The player signs in at the studio's IdP, the IdP tells the gateway who they are, and
the gateway records the grant for that player. The link code stays. A studio can offer one or both.

If your backend can already mint link tickets, you do not need this.

## The flow

```mermaid
sequenceDiagram
  participant A as Agent (MCP client)
  participant B as Player's browser
  participant G as Gateway
  participant I as Studio IdP
  A->>B: open /authorize (PKCE, resource)
  B->>G: GET /authorize
  G-->>B: consent page (link code or "Sign in")
  B->>G: POST /authorize/oidc (client params, scope choice)
  G->>G: validate like a link code submit, seal a session cookie
  G-->>B: 303 to the IdP (code flow, PKCE, state, nonce)
  B->>I: sign in
  I-->>B: 302 to /authorize/oidc/callback?code&state
  B->>G: GET /authorize/oidc/callback (with the session cookie)
  G->>I: POST token endpoint (code, PKCE verifier, client secret)
  I-->>G: ID token
  G->>G: verify signature and claims, map the player
  G-->>B: 303 to the agent's redirect URI with a one use code
  B->>A: code, state
  A->>G: POST /token (PKCE), as before
```

Two PKCE legs are involved and they are independent: the agent's (agent to gateway, unchanged)
and the gateway's own (gateway to IdP, new).

## What the gateway trusts, and when

| Input | Trusted? | Why |
|---|---|---|
| The consent form fields | No | Validated exactly like a link code submit: client, redirect URI, PKCE, resource, scope, the coach cap, the rate limit |
| The session cookie | Yes, after decryption | AES-256-GCM sealed with a server secret. It holds the validated request, `state`, `nonce` and the gateway's PKCE verifier |
| `state` in the callback | Only if it equals the cookie's | Binds the callback to the browser that started it |
| The ID token | Only after the Verifier and `CheckClaims` | See below |
| `iss` in the callback | Checked when present | RFC 9207 mix-up defense |

The sealed cookie replaces server-side state. Nothing is stored for a sign-in that is never
finished, there is no table to prune, and any replica can finish a sign-in another one started,
as long as they share the session secret.

## ID token validation

Done in two layers, so a mistake in one does not open the door:

1. **The `Verifier`** (the interface this package is built around) authenticates the token: the
   signature against the IdP's keys (JWKS), with an algorithm allow-list (RS256 and ES256, never
   `none` and never a symmetric algorithm), key selection by `kid`, and JWKS caching with refresh
   when an unknown `kid` appears (key rotation). It also checks issuer, audience, `exp` and nonce.
2. **`CheckClaims`** (always run, standard library only) checks again:
   - `iss` equals the configured issuer exactly (no trailing slash tolerance);
   - the audience contains the client id, and with several audiences `azp` is present and equal
     to the client id (OIDC Core 3.1.3.7); an `azp` that names someone else is refused;
   - `nonce` equals the one this sign-in sent, compared in constant time, and is never empty;
   - `exp` has not passed, with 1 minute of clock skew; `nbf` has arrived; `iat` is not in the
     future and the token is no older than 10 minutes (so an old token cannot be replayed into a
     new sign-in).

The ID token is discarded after verification. Only the player claim is used. No access token or
refresh token from the IdP is stored, and the gateway asks the IdP for `openid` only unless
`--oidc-scopes` adds more.

## Mapping an IdP identity to a player id

The grant is stored for a **player id**, and that id is what the studio's backend sees in the
signed `X-AG-Player` header on every call. So the claim must be the studio's own player id.

- `--oidc-player-claim` names the claim. Default `sub`. A studio whose `sub` is not its player id
  asks its IdP to emit a custom claim (for example `player_id`) and names it here.
- The value must be a string or an integral number, 1 to 128 printable ASCII characters with no
  spaces. Anything else (missing, empty, fractional, an array, control characters, non-ASCII) is
  refused, not repaired. This is the same rule as every other player id the gateway signs.
- **It must be stable for ever.** An email address, a display name or a username changes, and a
  changed value is a different player: the old player's grants stay behind and the new player
  starts with none. Never map on those.

Edge cases:

| Case | What happens |
|---|---|
| Two IdP accounts for one player | The IdP must emit the same claim for both. The gateway does not merge players |
| The IdP reassigns a `sub` to someone else | They would inherit the old grants. Use a claim the studio controls |
| The player signs in with a different account than the one logged into the game | The grant goes to the claim's player. The studio's own UI shows the grant under that player |
| Same player, link code on one device, OIDC on another | One grant per (player, client, resource), as today: the second consent updates its scope |
| A banned player | The studio revokes with `DELETE /v1/studio/grants`. With back-channel logout on, ending the account's sessions at the IdP also revokes its OIDC grants (below) |

## Failure behavior: fail closed

Every failure ends without a grant. What the agent and the player see:

| Failure | Result |
|---|---|
| IdP unreachable when the consent page is drawn | The button is not shown. The link code still works |
| IdP unreachable when the player clicks | 503 page: use a link code or try later |
| The player refuses at the IdP | The agent's redirect URI gets `error=access_denied` |
| Token endpoint fails or answers without an `id_token` | `error=temporarily_unavailable` |
| Bad signature, wrong issuer, audience, nonce, expired token, missing player claim | `error=access_denied`, `sign-in failed`. The reason is for logs only and is never sent to the agent or shown to the player |
| No session cookie, tampered, expired, wrong `state`, replayed | An error page. **Nothing is redirected**, because nothing about who asked can be trusted |
| A flow that reports success with no player | Treated as a failure |

## CSRF, state, nonce, open redirects

- **Login CSRF.** The cookie is HttpOnly, `SameSite=Lax` (Strict would drop it on the IdP's
  redirect, which is a top level navigation), `Secure` and named `__Secure-agw_oidc` when the
  gateway is https, and sent only to the callback path. The callback requires the cookie and a
  matching `state`. An attacker cannot hand a victim a callback that finishes the attacker's
  own sign-in.
- **Replay.** A sign-in is single use: the cookie is cleared on the first callback, and once the
  IdP's token is verified the `state` is remembered for the session's lifetime, so a replayed
  callback is refused before it reaches the token endpoint. The memory is per process and bounded
  (full means refuse, not grow); the IdP's one-time authorization code is the backstop across
  replicas. A callback that fails is not remembered. Anybody can make those, and enough of them
  would fill the memory and keep everybody else from signing in.
- **Nonce.** 128 random bits per sign-in, sent to the IdP, compared with the token's. It ties
  the token to this sign-in.
- **PKCE** on the gateway-to-IdP leg: S256, a 256 bit verifier kept only in the sealed cookie.
- **Open redirect.** The gateway never redirects to a URL from the callback request. The IdP
  redirect URI is fixed configuration. The only redirect back to the agent is to a redirect URI
  registered by that client, and the stored request is validated **again** at the callback, so
  a session that outlived a client's registration redirects nowhere.
- **Form posts and CSP.** Browsers apply `form-action` to the redirect that answers a form post,
  so the consent page adds the IdP's origin to it, only when OIDC is on and the IdP answers.
- **No redirects followed** when the gateway calls the IdP, and discovery and token URLs must be
  https (plain http only for a loopback IdP, with an explicit opt-in, for tests and demos).
  A discovery document that names a different issuer is refused.

## Logout and revocation

The gateway keeps no IdP session and does not log the player out of the IdP. A grant is the
player's consent for an agent, and it lives until the player or the studio revokes it (`GET` and
`DELETE /v1/studio/grants`, or the game's own screen), or until the IdP ends the account's session
with **back-channel logout** (built, opt in, below).

### OIDC Back-Channel Logout

With `--oidc-backchannel-logout`, the gateway is a relying party for OpenID Connect Back-Channel
Logout 1.0. The IdP POSTs `logout_token=<JWT>` to `<public-url>/authorize/oidc/backchannel-logout`,
which the studio registers as the client's back-channel logout URI. Decision record:
[DECISIONS.md, "OIDC back-channel logout"](../DECISIONS.md#oidc-back-channel-logout).

```mermaid
sequenceDiagram
  participant I as Studio IdP
  participant G as Gateway
  participant S as Auth store
  participant A as Agent
  I->>G: POST /authorize/oidc/backchannel-logout (logout_token)
  G->>G: verify signature (JWKS) and claims
  G->>G: claim jti in the replay cache (Redis with --redis-addr)
  G->>S: RevokeOIDC(iss, sub or sid)
  G-->>I: 200 (Cache-Control: no-store)
  A->>G: next MCP request with its access token
  G-->>A: 401
```

**Mapping.** A logout token names the IdP account by `sub` and, or, `sid`, never by the player
claim. So every OIDC sign-in records the ID token's `iss`, `sub` and `sid` against the grant it
creates or updates (`Store.LinkOIDC`; table `oauth_grant_oidc` in Postgres). This happens whether or
not the flag is on. An ID token without `sub` is refused at sign-in.

**What is revoked.** With `sub` in the token: every grant linked to that `sub` at this issuer, from
any session, because a grant outlives the IdP session and an IdP sends nothing when a session only
times out. With only `sid`: the grants made in that session. Revoking is the ordinary revoke, so
the grant's tokens stop working on the next request. Grants consented with a link code have no IdP
identity and are never touched, even for the same player id. A grant that was consented with a
link code and later again through OIDC (same client and resource, so the same grant) is OIDC linked
from then on.

**Validation**, all before anything is revoked (spec section 2.6):

| Check | Rule |
|---|---|
| Signature | Against the IdP's JWKS through the same go-oidc adapter as ID tokens, with `--oidc-algs`; `none` and HS are refused |
| `iss` | Equals `--oidc-issuer` |
| `aud` | Contains the client id; an `azp` naming another client is refused |
| `iat` | Present, not in the future, at most 5 minutes old (1 minute of skew) |
| `exp` | Optional; when present it must not have passed |
| `jti` | Present (1 to 256 characters) and never seen before at this issuer |
| `events` | An object with the key `http://schemas.openid.net/event/backchannel-logout`, whose value is an object |
| `sub`, `sid` | At least one, as strings |
| `nonce` | Must be absent, so an ID token cannot be posted as a logout token |

**Replay.** The `jti` is claimed in a `studiosig.ReplayStore` for the acceptance window plus skew,
after every other check (a bad token cannot burn a good token's `jti`) and before the revoke (a
replay revokes nothing). With `--redis-addr` the store is Redis and shared by every replica.

**Answers.** `200` for a valid token, also when no grant matched. `400` with
`{"error":"invalid_request"}` for anything invalid or replayed, a missing `logout_token` or another
content type. `400` with `{"error":"temporarily_unavailable"}` when the replay cache or the store
failed: fail closed, nothing is accepted, the error is logged. Every answer is
`Cache-Control: no-store`. The handler fetches nothing but the JWKS, which go-oidc caches. After 20
refused tokens in a minute from one address (per process) the endpoint answers `429` without
verifying, so forged tokens with unknown key ids cannot make the gateway hammer the IdP's JWKS.

**Not built.** Front-channel logout and RP-initiated logout: the gateway has no IdP session to end.

## Configuration

These flags are built and checked at start (see "What is built"). The generated
[flags reference](../reference/flags.md) is the source of truth for their exact help text.

| Flag or variable | Meaning |
|---|---|
| `--oidc-issuer` | The IdP's issuer URL. Setting it turns the feature on. Not with `--dev-auth` |
| `--oidc-client-id` | The client id registered at the IdP |
| `GAMEWARDEN_OIDC_CLIENT_SECRET` | The client secret. Environment only, never a flag. Required unless `--oidc-public-client` |
| `--oidc-public-client` | Register as a public client: no client secret, PKCE only. The secret must then be unset |
| `GAMEWARDEN_OIDC_SESSION_SECRET` | At least 32 random bytes sealing the session cookie. Share it across replicas |
| `--oidc-player-claim` | The claim holding the player id. Default `sub`. It must be stable for a person for ever |
| `--oidc-scopes` | Scopes to request. `openid` is always included |
| `--oidc-algs` | Accepted ID token algorithms. Default `RS256,ES256`; `none` and the HS family are refused |
| `--oidc-allow-insecure-http` | Dev only: allow an `http` issuer on a loopback address |
| `--oidc-backchannel-logout` | Accept back-channel logout tokens. Off by default. Needs `--oidc-issuer` |

Register `<public-url>/authorize/oidc/callback` at the IdP as the redirect URI, and, with
back-channel logout, `<public-url>/authorize/oidc/backchannel-logout` as the back-channel logout URI.

## Implementation options

The signature check is the part where homegrown code goes wrong: algorithm confusion, trusting the token's own `kid` or `jwk`, tiny keys, bad curve points,
a JWKS cache that can be poisoned or never refreshes. Three ways to get it:

| | (i) `go-oidc` verifier | (ii) In-house verifier | (iii) Reverse proxy |
|---|---|---|---|
| What | `github.com/coreos/go-oidc/v3` for discovery, JWKS and signature checks, used through a ~40 line adapter | About 300 to 400 lines of standard library: JWT parsing, RS256 and ES256, JWKS fetch, cache and rotation | Put an OIDC-aware proxy (oauth2-proxy, Envoy and similar) in front of a studio login page that mints a link ticket |
| New dependencies | `go-oidc/v3` (Apache-2.0) and `github.com/go-jose/go-jose/v4` (Apache-2.0). It also links `golang.org/x/oauth2` (BSD-3-Clause), which is already an indirect dependency. The exact transitive set must be confirmed with `go get` and `go mod why` at adoption | None | None in the gateway |
| Who reviews the crypto | A widely used library, including in Kubernetes' OIDC authenticator | Only this project | The proxy's maintainers |
| Cost of being wrong | Low: upstream fixes arrive with a version bump | High: a verification bug is an authentication bypass | Low, but the gateway then sees only a ticket, not an IdP |
| Fits the "few dependencies" rule | Adds two, with a reason | Yes | Yes |
| Gives the player a sign-in button on the consent page | Yes | Yes | No, the flow lives in the studio's page |

### Decision

**Option (i), chosen.** Verifying a signature against rotating keys is exactly where a project should rely
on a reviewed library, and the two dependencies are permissively licensed. Everything else (flow,
state, nonce, PKCE, claim checks, player mapping, cookie, handlers) is already ours and tested, so
the library is confined to one small adapter:

The adapter is `internal/auth/oidc/verifier_goidc.go` (`NewGoOIDCVerifier`). It is a little larger
than the first sketch because it also pins the algorithm list, refuses redirects and plain http
issuers, and maps every library error to the flow's own error values.

`go-oidc` does not check the nonce itself; `CheckClaims` does. Option (iii) remains the right
answer for a studio that wants no IdP integration in the gateway at all.

## What is built

In `internal/auth/oidc`:

- `GoOIDCVerifier`, the go-oidc adapter: discovery, JWKS fetch and rotation, and the signature
  check against an allow-list of asymmetric algorithms. This is the only code that imports go-oidc.
- `Verifier` and `Config`; `CheckClaims`; `PlayerID`.
- `Flow` with `Begin` and `Complete`: discovery (cached, issuer checked), PKCE, `state` and
  `nonce`, the AES-GCM session cookie, the code exchange (client secret as Basic auth, no
  redirects followed), the replay cache.
- Tests for state mismatch, nonce mismatch, expired and too old tokens, wrong audience, wrong
  `azp`, wrong issuer, missing or bad player claim, a tampered, expired or foreign cookie, a
  replayed callback, token endpoint failures and redirects, and bad configuration.

In `internal/auth`:

- `ServerConfig.OIDC` (nil by default, so nothing changes), the `OIDCLogin` interface, the consent
  page button and form-action origin, `POST /authorize/oidc` and `GET /authorize/oidc/callback`.
- Tests with a fake flow for the consent page, open redirect, CSRF, replay, denial, scope under
  the coach cap, the rate limit, and an end to end sign-in that yields a grant and tokens.

In `cmd/gateway`:

- `buildOIDC` turns the `--oidc-*` flags and the two secrets into a `Flow` and checks everything
  at start (secrets present, algorithm list safe, provider reachable, issuer matches its own
  document). `RedirectURL` is the public URL plus `auth.OIDCCallbackPath`. The flow is passed as
  `auth.ServerConfig.OIDC`; with no `--oidc-issuer` it stays nil and the two routes answer 404.
- Tests: the start checks, and an end to end sign-in through `buildOIDC` against a fake provider
  with real RSA keys that checks the client secret and PKCE verifier at its token endpoint. It also
  covers a token signed by an unpublished key and a callback without the starting browser's cookie.

In the Helm chart: the `oidc` values, with both secrets read from `existingSecret`.

Back-channel logout:

- `internal/auth/oidc`: `BackchannelLogout` (`Validate`), `CheckLogoutClaims`, and
  `GoOIDCVerifier.VerifyLogout` (the go-oidc check with the expiry check off, since `exp` is
  optional). `Result` carries `Issuer`, `Subject` and `SessionID`.
- `internal/auth`: `ServerConfig.OIDCLogout`, `POST /authorize/oidc/backchannel-logout`, and
  `Store.LinkOIDC` and `Store.RevokeOIDC` in the memory and Postgres stores, with `authtest`
  contract cases.
- `cmd/gateway`: `--oidc-backchannel-logout`; the replay cache is Redis with `--redis-addr`.
- Tests: through `buildOIDC` with logout tokens signed by the fake provider's real RSA key, every
  validation rule answers 400 and revokes nothing; `sub` only, `sid` only and both revoke; a link code
  grant of the same player survives; a replayed token revokes nothing, also a grant made after the
  first logout; two replicas sharing Redis accept a token once; replay cache and store failures fail
  closed. Helm: `oidc.backchannelLogout`.
- Against Keycloak: `scripts/oidc-keycloak-check.sh` signs a player in, links a second agent with a
  link code, ends the player's Keycloak session, and checks that Keycloak's logout token (with the
  user's `sub` and the session's `sid`) revoked the OIDC grant (its token gets 401 at `/mcp`) while
  the link code agent keeps working. Three tested ways of ending the session, each with the
  confidential and the public client: an admin signs the user out (`LOGOUT=admin`, the default);
  the player logs out at Keycloak's end-session endpoint in the same browser with only the session
  cookie and confirms (`LOGOUT=self`); the game sends the player there with its own client's ID
  token as `id_token_hint` and a registered `post_logout_redirect_uri` (`LOGOUT=self-hint`). The
  gateway's client needs *Front channel logout* off; see the
  [runbook](../RUNBOOK.md#back-channel-logout-cut-agents-off-when-the-idp-session-ends).

## What is not built

- Tests against hosted providers (Google, Okta, Entra ID). The fake provider proves the protocol and
  the checks, and Dex (tutorial 8) and Keycloak (`scripts/oidc-keycloak-check.sh`) prove two real
  servers, but a vendor can still differ in which claim carries a stable player id or how it
  rotates keys.

`--oidc-public-client` registers the gateway without a client secret. The token request then sends
the client id and the PKCE verifier but no `Authorization` header (unit-tested), and
`PUBLIC_CLIENT=1 scripts/oidc-keycloak-check.sh` runs the full flow that way against Keycloak.

Keycloak notes from the check: set the player claim to `preferred_username` (Keycloak's ID token has
no `name` unless the user has a first and last name); the realm needs the exact callback as a
redirect URI; and `KC_HOSTNAME` must be the address the gateway uses for the issuer.
