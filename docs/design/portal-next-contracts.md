# Design: pilot preflight, portal operations, limit preview

Status: A and B are built. C follows.

- **A**: check a studio's setup before its first pilot.
- **B**: operate the portal: replace its secret, manage open links, watch it with metrics.
- **C**: show what a draft's limits would have refused, before it is published.

For all three: no new dependency, and nothing logs, prints, labels or stores in clear a secret, key, token, link code or its hash, sealed value or call argument. An error does not quote an address that can hold a password.

## A. Pilot readiness

### Scope of A

What exists: `gwctl validate` checks a manifest. `make golive-check` reads a Helm values file. `test/conformance` checks a running backend and gateway, but needs the repository and `go test`. Nothing checks a studio's running setup with one command.

- `gwctl preflight`: one command that checks the running setup from outside, read only.
- The backend checks move out of `test/conformance/external_test.go` into `internal/preflight`. The conformance test calls them there, so they exist once.
- `docs/guides/first-pilot.md`: one page that starts read only.
- Two additions to `deploy/golive`.

Not in scope: calls that change a game, a tool list check with a player's token (the conformance test does it), reading Helm values in `gwctl` (`golive-check` does it), a published image, a release.

Still blocked on access that this repository does not have, and the guide says so:

- OIDC against a hosted identity provider. Preflight checks discovery and keys. It cannot sign a person in.
- The Unity relay client in Windows and Android players. It needs Unity build modules and a device.

### Command

```text
gwctl preflight [flags] <manifest>
```

| Flag | Default | Meaning |
|---|---|---|
| `--backend-url` | none | the game backend |
| `--backend-allow-private` | false | allow a loopback or private backend address |
| `--key-id` | `dev-1` | key id for signed backend calls |
| `--player` | `preflight` | test player id sent to the backend |
| `--read-tool` | first `read` tool without required arguments | the tool used for backend calls. Anything but tier `read` with method `GET` is a usage error |
| `--public-url` | none | the gateway's public address |
| `--max-scope` | `coach` | the scope the gateway should offer at most: `coach` or `operator` |
| `--oidc-issuer` | none | identity provider |
| `--oidc-algs` | `RS256,ES256` | accepted signature algorithms |
| `--redis-addr`, `--redis-username`, `--redis-tls`, `--redis-tls-ca-file` | none | as for the gateway |
| `--replicas` | 0 (not told) | how many gateway replicas will run |
| `--client-ip-header` | none | what the gateway's flag of the same name is set to |
| `--timeout` | `60s` | for the whole run |

Secrets come only from the environment: `GAMEWARDEN_SIGNING_SECRET`, `GAMEWARDEN_REDIS_PASSWORD`. There is no flag for them.

Exit codes: 0 when nothing is `fix`, 1 when something is, 2 for wrong usage. The last line counts each status and the checks that did not run. A usage error names the flag and does not repeat its value.

```go
package preflight // internal/preflight

type Status string

const (
	Pass   Status = "pass"
	Fix    Status = "fix"    // must be repaired before a pilot
	Review Status = "review" // a person must look, or the check could not run
)

type Finding struct {
	Area   string // "manifest", "backend", "gateway", "identity", "redis", "settings"
	Check  string // what was checked, one sentence
	Status Status
	Detail string // what was seen. Never a secret, a body or a full address
	Remedy string // what to do. Set unless Status is Pass
	NotRun bool   // nothing was checked. Never with Pass
}

type Options struct{ /* one field per flag, plus SigningSecret and RedisPassword */ }

// Run does every check that o allows, in a fixed order. It never returns early: a check that could
// not run is a finding with NotRun that says what was missing. It is Review, except the first one of
// an area whose address was given: that is Fix.
func Run(ctx context.Context, o Options) []Finding

type Backend struct {
	URL, KeyID, Player, ReadPath string
	Secret                       []byte
	Client                       *http.Client
}

type BackendCheck struct {
	Name string // the names used by the conformance test today, unchanged
	Run  func(context.Context) error
}

// BackendChecks is shared with test/conformance.
func BackendChecks(b Backend) []BackendCheck
```

### Checks

| Area | Check | Result when it does not hold |
|---|---|---|
| manifest | loads and is valid | fix, and the backend checks are review |
| manifest | has at least one `read` tool | fix |
| backend | the eight checks of the conformance test: valid signature accepted; no signature, wrong secret, old time, future time, changed query, changed player, no player refused | fix |
| backend | the same read, sent twice with one idempotency key, gives the same answer | review. See below |
| gateway | `https`, valid certificate, no redirect | fix |
| gateway | protected resource metadata names `<public-url>/mcp`, and its server metadata names the public address as issuer | fix |
| gateway | `/mcp` without a token answers 401 | fix |
| gateway | `/mcp` with only `X-Dev-Player` answers 401 | fix |
| gateway | `scopes_supported` in both documents is within `--max-scope` | fix |
| identity | discovery works, the issuer matches, S256 is offered (review when the provider announces nothing, because the gateway accepts that), an accepted algorithm is offered, the key set loads and has a key that fits an accepted algorithm, read as the gateway's verifier reads it | fix |
| redis | answers `PING` | fix |
| redis | `INFO persistence`: append only file on | review when only snapshots or nothing is on: a restart loses caps, and stops too unless the gateway records them in Postgres |
| redis | `INFO memory`: policy is `noeviction` | fix |
| settings | `--replicas` above 1 with no `--redis-addr` | fix: each replica would count alone. With Redis it passes only after `PING` passed |
| settings | `--client-ip-header` is set for an `https` gateway | review, also when it is set: nobody can see from outside whether the proxy overwrites the header or only appends to it |

- `docs/PROTOCOL.md` says that a repeated idempotency key returns the stored result. It does not say that the request is refused. A read cannot prove this for actions, so even the good case prints the reminder to test one action by hand. The guide shows how. Preflight never sends an action.
- A check that ran and got no answer is `fix`. A check that did not run, because a flag, a secret or an earlier result is missing, is `review`.
- What was asked for must not be skipped and still end with exit code 0. When `--backend-url`, `--public-url`, `--oidc-issuer` or `--redis-addr` is given and its checks cannot start or finish (a secret is missing, the address is private without `--backend-allow-private` or cannot be used, the CA file cannot be read, the time is over), one check of that area is `fix`: the first that did not run, unless the area has a `fix` already.

### Security of A

- Read only: `GET` for `read` tools, public metadata, one unauthenticated `POST /mcp`, and `PING` and `INFO` on Redis.
- It calls only addresses that were given, and those that the gateway's and provider's own metadata name on the same rules. Redirects are not followed. The backend dialer refuses `connector.BlockedIP` addresses unless `--backend-allow-private`. The provider must be `https`, or `http` on loopback.
- Responses are read up to 1 MiB and never printed. Output names a setting, never its value, and does not show the read tool's path. Nothing that a library logs by itself reaches the terminal. Transport errors are reduced to a fixed set: refused, timed out, name not found, certificate, other.

### Additions to golive-check

- `fix` when more than one replica (or autoscaling) is set without `config.redisAddr`. The message says that each pod counts alone. It replaces the present Redis message in that case.
- `review` when `config.clientIPHeader` is empty and the chart's Ingress is off.

### The guide

`docs/guides/first-pilot.md`, at most about 120 lines: who takes part, start with `--max-scope=coach`, run `golive-check` and `preflight`, invite a few players, what to watch each day, how to stop everything, when to raise the scope, what is not proven yet. It links to the checklist and the runbook and does not repeat them.

### What must hold for A

- Against the compose stack with the city backend, the backend checks pass, and the `X-Dev-Player` check is `fix`, because that stack uses `--dev-auth`.
- A test backend for each broken behavior gives exactly that `fix`.
- A skipped check is never `pass`. A run without flags has no `pass` outside the manifest.
- A test puts marker secrets in every variable and in the user part of every address, and finds none in the output, for success and for failure.
- A test backend records its requests: only `GET` on the read tool's path.
- Tutorial 07 still passes, and `TestExternalBackend` runs the shared checks under the same names.
- There is a `gwctl` target in the `Dockerfile`, so nobody needs Go. It is not published.

## B. Operating the portal

### B1. Replace the portal's secret

`GAMEWARDEN_PORTAL_SECRET` covers four things. All of them survive a replacement:

| What | Where | How |
|---|---|---|
| games' admin keys | `portal_games.sealed_key` | re-encrypted |
| authenticator secrets | `portal_credentials.secret` | re-encrypted |
| half-finished account setup (30 minutes) | in the browser | opens with either secret |
| sign-in cookie of the identity provider (10 minutes) | in the browser | opens with either secret |

Sessions do not depend on the secret, so nobody is signed out.

**Settings.** The portal reads with `GAMEWARDEN_PORTAL_SECRET` and with the new `GAMEWARDEN_PORTAL_SECOND_SECRET`, which is optional, at least 32 bytes and different from the first. It writes with the one that the database names (`write_key`, below) if it has it, and with the first otherwise. So a replica can store during every step. One value is enough: a replacement is finished or rolled back before the next one starts.

**Stored format.** New values are `"gwv\x01"` (4 bytes), key id (8 bytes), nonce (12 bytes), ciphertext. The additional data is the first 12 bytes followed by the name used today. The key id is the first 8 bytes of `sha256("gamewarden-portal-key-id\x00" + derived key)`. A value without the prefix, or whose tagged form does not open, is tried in the old form with each key. So values stored before this change keep working and need no migration.

```go
// internal/portal/vault.go
func NewVault(secret []byte, second ...[]byte) (*Vault, error) // present callers still compile
func (v *Vault) KeyID() string                                 // hex, of the key that writes
func (v *Vault) State(name string, sealed []byte) SealState    // opens it to find out

type SealState string

const (
	SealCurrent    SealState = "current"    // tagged, and opens with the key that writes
	SealOld        SealState = "old"        // opens, but with the second key or without a key id
	SealUnreadable SealState = "unreadable"
)

// SealedKeyID returns the key id in a stored value, or "" for the old form.
func SealedKeyID(sealed []byte) string

// internal/portal/reseal.go
type Sealed struct {
	Kind  string // "game" or "credential"
	ID    string // game id or staff id
	Name  string // additional data: the game id, or "totp:" and the subject
	Value []byte
}
type ResealReport struct{ Changed, Current, Retry int; Unreadable []string } // "game city", "staff 1a2b"
func Reseal(ctx context.Context, s Store, v *Vault) (ResealReport, error)
func CountSealed(ctx context.Context, s Store, v *Vault) (map[SealState]int, error)

// internal/portal/store.go, at the end of Store
	// SetWriteKey makes keyID the only key that new sealed values may carry. From its return on,
	// every write of another one gives ErrOldKey, on any replica.
	SetWriteKey(ctx context.Context, keyID string) error
	WriteKey(ctx context.Context) (string, error) // "" before the first replacement
	ListSealed(ctx context.Context) ([]Sealed, error)
	// ReplaceSealed stores value if the row still holds old.Value, and reports whether it did.
	ReplaceSealed(ctx context.Context, old Sealed, value []byte) (bool, error)
```

**No replica keeps writing with the old key.** The database holds the id of the key that may write. Schema addition, at the end of `Schema`:

```sql
CREATE TABLE IF NOT EXISTS portal_settings (name text PRIMARY KEY, value text NOT NULL);
INSERT INTO portal_settings (name, value) VALUES ('write_key', '') ON CONFLICT DO NOTHING;
```

Every statement that stores a sealed value (`CreateGame`, `UpdateGame` with a key, `Bootstrap`, `Redeem`, `UseReset`) first reads that row `FOR SHARE` in the same transaction. If the row is not empty and differs from `SealedKeyID(value)`, it returns `ErrOldKey` and stores nothing. `SetWriteKey` updates the row, so it waits for writes that are under way. `storeErr` maps `ErrOldKey` to 503 `portal_key_replaced`. `ReplaceSealed` checks the row as well.

`UpdateGame` with a nil `SealedKey` leaves the stored key as it is. `updateGame` passes nil when no new key was entered, so an edit cannot undo a re-encryption.

**Command.** `portal --reseal` needs only the database address and the two secrets. It calls `SetWriteKey(v.KeyID())`, then goes over `ListSealed` until nothing is left to change, at most 5 times. It prints counts and the unreadable items by game id or staff id, writes the staff log entry, and exits 1 if anything is unreadable or left. When a value is unreadable at the start, it lists it and stops before `SetWriteKey`: enter that game's key again, or reset that person, then run it again. When the secret of those values is lost for good, `--accept-unreadable=N` goes on without them. N must be their exact number, and they stay as they are. Running it again is safe and changes nothing.

**Steps for the runbook.** Each step is a complete rollout. Secrets go into the Kubernetes Secret or an environment file, never on a command line.

| Step | `SECRET` | `SECOND_SECRET` | Back out |
|---|---|---|---|
| 0. All replicas run a build with this feature | old | | |
| 1. Teach every replica the new secret | old | new | remove the second |
| 2. Put the new one first | new | old | go to step 1 |
| 3. `portal --reseal`, until it exits 0 | new | old | swap the two, roll out, run `--reseal` |
| 4. Remove the old one | new | | add it back as the second |

- Interrupted at any point: every value opens with one of the two secrets. Repeat the step.
- Until step 3, every replica writes with the old secret if the database names it, or with its first one. From step 3 on, all write with the new one. A replica that does not have it gets `portal_key_replaced` for new keys and accounts. Reading goes on.
- Keep the old secret as long as you keep database backups from before step 3.
- After a leak of the secret, the replacement is not enough. Rotate every game's admin key at its gateway too, enter the new ones, and reset the second factor of the people with local accounts. The runbook says this at the top of the section.

At start and once an hour, each replica counts the states with `CountSealed`, sets a metric, and logs a warning when something is unreadable or when its key is not the write key.

**Sign-in cookie.** The flow in `internal/auth/oidc` stays as it is. Only `ErrCode` is new there, for the metrics: the provider refused the authorization code. `internal/portal/signinpair.go` has `func SignInPair(first, second SignIn) SignIn`. `Begin` uses the first. `Complete` uses the first, and the second only when the first returns `oidc.ErrSession`. `cmd/portal` builds one flow per secret over one shared verifier.

### B2. Open links

| Route | Permission | Answer |
|---|---|---|
| `GET /api/invites` | `PermManageStaff` | 200, below |
| `DELETE /api/invites/{id}` | `PermManageStaff` | 204; 404 `not_found`; 403 `above_you` |
| `DELETE /api/staff/{id}/reset` | `PermManageStaff` | 204; 404 `not_found`; 403 `above_you` |

```json
{
  "invites": [{"id": "9f2c41d07be6a853", "access": {"city": "viewer"}, "by": "ada@example.com", "expires": "2026-01-02T15:04:05Z", "works": true}],
  "resets": [{"staff": "1a2b3c4d5e6f7a8b", "login": "bo@example.com", "by": "operator", "expires": "2026-01-02T15:04:05Z", "works": true}],
  "hidden": 0
}
```

- `id` is `Hash("invite-id\x00" + stored hash)[:16]`. It is not the code or the stored hash, and neither of those can be made from it. No answer, log or page has the code or its hash. The link is shown once, when it is made, as today.
- `works` is false when the maker may no longer give this access. Redemption keeps its `MayStillGive` check.
- The list holds only links that the person `Covers`: the invite's access, or the access of the person to reset. `hidden` in the answer counts the others. Cancelling checks `MayStillGive` inside the transaction, as `UpdateStaff` does.
- Links stay as they are: only a hash is stored, they work once, they expire, and the code is in the URL fragment.

```go
// internal/portal/store.go, at the end of Store
	ListInvites(ctx context.Context, now time.Time) ([]Invite, error) // not expired, first to expire first
	// DeleteInvite cancels an invite. ErrNotFound when it is gone, ErrAbove when by may not give its access.
	DeleteInvite(ctx context.Context, by, hash string) error
	ListResets(ctx context.Context, now time.Time) ([]Reset, error)
	DeleteReset(ctx context.Context, by, staffID string) error // the same rules

type Reset struct{ StaffID, CreatedBy string; Expires time.Time }
```

There is no schema change. The page is a new `web/portal/src/Links.tsx`, shown on the staff page under the table. Cancelling asks first.

### B3. Metrics

`--ops-addr`, default `127.0.0.1:9091`, empty turns it off. It serves `obs.Ops`: `/metrics`, `/healthz`, `/readyz`. It is a separate listener. The start fails when it equals `--addr`. `/metrics` on the public address stays 404. `/healthz` and `/readyz` stay there too, because the chart probes them.

All in `internal/portal/metrics.go`. Label values are constants in that file. There is no label for a game, person, address or free text.

| Metric | Type | Labels |
|---|---|---|
| `portal_http_requests_total` | counter | `route` (the pattern, or `unmatched`), `code` |
| `portal_sign_ins_total` | counter | `way`: `sso`, `password`. `result`: `ok`, `failed`, `locked`, `busy`, `unavailable` |
| `portal_links_used_total` | counter | `kind`: `setup`, `invite`, `reset`. `result`: `ok`, `failed` |
| `portal_gateway_requests_total` | counter | `result`: `ok`, `refused`, `key_refused`, `busy`, `unreachable`, `error` |
| `portal_refusals_total` | counter | `reason`: `slow_down`, `busy`, `too_many_drafts` |
| `portal_staff_log_failures_total` | counter | |
| `portal_sealed_values` | gauge | `state`: `current`, `old`, `unreadable` |

Also `obs.RegisterRuntime` and `obs.RegisterPgxPool`. Every fixed label combination starts at 0, so that `increase` sees the first failure. `Config` gets `Metrics *Metrics`; nil counts nothing.

`unreachable` counts a gateway that gave no answer. The log line `gateway call` names the game, and the alert text points to it. A browser that left early is not counted.

Alerts, a new group `gamewarden-portal` in `deploy/prometheus/alerts.yaml`:

| Alert | When | Severity |
|---|---|---|
| `GamewardenPortalDown` | `up` is 0 for 3 minutes | page |
| `GamewardenPortalSignInFailures` | more than 20 `failed` or `locked` in 10 minutes | warn |
| `GamewardenPortalSignInUnavailable` | any `unavailable` for 5 minutes | warn |
| `GamewardenPortalGatewayUnreachable` | at least 3 `unreachable` or `key_refused` in 10 minutes | warn |
| `GamewardenPortalStaffLogFailing` | any failure in 10 minutes | page |
| `GamewardenPortalSecretUnreadable` | `portal_sealed_values{state="unreadable"}` above 0 for 10 minutes | warn |

`GamewardenReplicaDown` and `GamewardenReplicasNotReady` get `!~".*portal.*"`, so the portal does not raise the gateway's alerts. A second replicas rule covers the portal.

Chart `gamewarden-portal`: `ops.port` 9091 (container argument `--ops-addr=:9091`), `serviceMonitor.enabled` false, `networkPolicy.opsFrom` empty, which lets nobody in. The ops port gets its own Service and is never in the Ingress. `GAMEWARDEN_PORTAL_SECOND_SECRET` comes from the key `portal-second-secret` of the same Secret, marked optional.

### Staff log and limits of B

| Action | Detail |
|---|---|
| `secret.reseal` | by the operator: how many values, and the key id |
| `staff.invite_cancel` | the access it gave |
| `staff.reset_cancel` | the login of the person it was for |

The new routes are ordinary database reads and writes under the existing session, origin and size checks.

### What must hold for B

- A value stored by the present code opens after the change. The test holds such a value as a fixture.
- A test walks steps 1 to 4 with two portals over one database, creating a game and signing in with a password at every step. A second test goes back from step 3.
- Reseal stopped after any row and run again ends with everything `current`.
- After `SetWriteKey`, a portal with the old key cannot store a key, an account or a reset, on Postgres, with writes running at the same time.
- An edit of a game's name during a reseal does not bring the old value back.
- A sign-in through the provider that starts before a step and ends after it succeeds.
- Someone with `staff.manage` but less access than a link neither sees nor cancels it. A cancelled link does not work. A cancel that races with its use has one winner.
- No answer of the new routes contains a code or a stored hash.
- `/metrics` is 404 on the public listener. A test drives failures with marker emails, games and players and finds none of them in `/metrics`.
- `make deploy-check` passes, with a rule test for each new alert if the present setup has them.
- `docs/RUNBOOK.md` has the steps, and no longer says that the secret cannot be replaced.

## C. Preview of a draft's limits

### Scope of C

A draft page shows, for each tool whose calls a day or cooldown differ from the live version, how many recorded calls and players the draft's limits would have refused.

Not in scope, and said on the page:

- Amounts a day. The audit store keeps a hash of the arguments, so the amounts are not known. That rule stays. Nothing more is stored for this feature.
- The rate limit, stops and scopes.
- What players would have done instead. The preview replays what happened.

### Gateway endpoint

`POST /v1/studio/admin/limits/preview`, signed with the admin key like the other admin endpoints. It changes nothing, so it uses `Verifier.VerifyRead`. The tenant is the gateway's own and is not a parameter.

```json
{"days": 7, "tools": [{"name": "collect_taxes", "per_day_calls": 5, "cooldown_seconds": 60}]}
```

- `days`: 1 to 7. The window starts at midnight UTC, `days - 1` days before today, and ends now. So every counted day is counted from its start.
- `tools`: 1 to 20, names unique and valid (`manifest.NamePattern`). Limits from 0 to 1,000,000,000. 0 means no limit.
- Body at most 16 KiB. An unknown field is an error.

```json
{
  "from": "2026-01-01T00:00:00Z", "to": "2026-01-07T10:20:30Z",
  "complete": true, "stopped": "",
  "first_call": "2026-01-01T06:12:00Z",
  "players_refused": 12,
  "tools": [{"name": "collect_taxes", "calls": 4100, "players": 310, "refused_cooldown": 40, "refused_day": 7, "players_refused": 12, "refused_before": 9}]
}
```

| Field | Meaning |
|---|---|
| `calls`, `players` | calls that were judged, and the players who made them |
| `refused_cooldown`, `refused_day` | judged calls that the new limits refuse, by the first rule that does |
| `players_refused` | players with at least one of those. At the top: across all tools, each counted once |
| `refused_before` | calls that the limits of that time refused. Not judged: nobody knows if they would have succeeded |
| `first_call` | the oldest call found, or null. Later than `from` when audit events are kept for a shorter time |
| `complete`, `stopped` | false with `time` or `players` when a bound was reached. `to` is then the time of the last call judged, and the numbers are right up to there |

Tools come back in the order asked, with zeros when there are no calls. The answer holds totals only, never a player.

| Status | Code | When |
|---|---|---|
| 200 | | also when `complete` is false |
| 400 | as the other admin endpoints | a bad value |
| 401 | as the other admin endpoints | signature |
| 503 | as the other admin endpoints | store not available, or another preview is running |

An older gateway answers 404.

### Rules of the replay

The package is `internal/limitpreview`. It imports `internal/audit`, not `internal/policy`.

```go
type Limit struct{ Tool string; PerDayCalls, CooldownSeconds int }

// KeepsReservation reports whether a recorded call kept its place in the caps and started the
// cooldown. It is the only place that knows this. It must agree with internal/gateway.
func KeepsReservation(outcome, code string) bool

type Replay struct{ /* unexported */ }
func New(limits []Limit, maxPairs int) *Replay
func (r *Replay) Add(c audit.Call) bool // oldest first. false: the bound is reached, c is not counted
func (r *Replay) Result() Result
```

1. A call is judged when `KeepsReservation` is true. Today that is outcome `ok`. If the gateway changes so that a call with an unknown outcome keeps its cap and starts the cooldown, only this function changes.
2. Everything else uses nothing: calls stopped by the rate limit, validation, scope, a stop or a confirmation, and calls whose reservation was released.
3. For each player and tool, in order of time: refuse when the time is before the end of the cooldown. Otherwise refuse when the kept calls of that UTC day have reached the cap. Otherwise keep the call: add one to the day, and start the cooldown at its time. This is the order of `Reserve`.
4. A refused call uses nothing and does not start or extend a cooldown.

Known differences from the live check, all named in the guide:

- The event is written when the call ends. The live check takes the day when the call starts. A call over midnight can count for the next day.
- A cooldown from before the window is not known.
- A call without a recorded event (a crash, or a full audit queue) is not counted, so the numbers can be too low.
- Calls that overlapped are judged one after the other.

### Store and bounds

```go
// internal/audit/store.go, at the end of Store
	// Calls gives each one the recorded calls of tools in [from, to), oldest first, until each
	// returns false. Admin events are not calls.
	Calls(ctx context.Context, tenant string, tools []string, from, to time.Time, each func(Call) bool) error

type Call struct{ Player, Tool, Outcome, Code string; Time time.Time }
```

- `Ring`, `pgstore`, `Batcher` (flushes first) and `throttled` implement it. `throttled` must have its own method: without one the embedded store answers, and nothing limits it.
- Postgres reads in the order `time, id` and streams the rows. The transaction is read only, with `SET LOCAL enable_sort = off` and `max_parallel_workers_per_gather = 0`, so that it walks the existing index on `time` and needs no temporary files. No new index and no schema change.
- Bounds in the gateway: one preview at a time in each process (`turns.New(1)`, 503 for the next), the staff query turns, 15 seconds, 200,000 pairs of player and tool. When the time ends after the first call, the answer is what was judged so far, with `complete` false. Before that it is 503.

Measured in a container on 8.64 million events over two days, 2,000 players: ordering by player sorted 150 MB on disk for 3.1 million matching calls. Walking the index by time read the same calls in 3.6 seconds with 27 KiB of sort memory. `test/auditvolume` times the query.

### Portal

`GET /api/games/{id}/changes/{change}/preview?days=7`, `onGame(PermView, ...)`. Whoever may open the draft may see it, so the person who approves can see it too. It answers totals about players, and `PermView` shows more than that already. The handler is in a new file, `internal/portal/preview.go`.

- The portal compares the draft with the live version, takes the tools whose `per_day_calls` or `cooldown_seconds` differ, and sends the first 20 by name. A tool that only lost limits is sent too: the answer is zero refused, and `refused_before` is of interest.
- 200: the gateway's answer, checked against the types above, plus `"not_covered": [{"tool": "sell_goods", "why": "amount"}]`. `why` is `amount` for a changed amount a day, or `too_many` past 20 tools. With no tool to send, the gateway is not asked, and `tools` is empty.
- The existing codes for gateway calls stay. 404 `not_available` means that the gateway is too old. 409 `changed_meanwhile` when the change is no longer a draft. 429 `slow_down` past 20 previews an hour for one person.
- Reading is not written to the staff log, like other reads.

The page is a new `web/portal/src/Preview.tsx` in `DraftPage`, started with a button and a choice of 1, 3 or 7 days. It always says that amounts are not covered. For an old gateway: "This gateway is too old to show this. You can still publish." It never blocks publishing.

### What must hold for C

- A randomized test gives the same calls to `Replay` and to `policy.Memory` with a set clock, for kept calls. Every decision is equal, with days and cooldowns that cross midnight.
- A test runs the real gateway service with a backend that succeeds, refuses, fails and is cut off, and checks `KeepsReservation` against what the policy store kept. It fails when the gateway changes its rule.
- The suite `auditest` covers `Calls`: order, equal times, window edges, tenant, admin events, stopping early.
- A slow store cannot be asked by two previews at a time. The time bound gives a partial answer.
- A different tenant's events never count, and the request cannot name a tenant.
- An old gateway (404) shows the sentence above, and the draft can be published.
- `docs/openapi/studio.yaml`, tutorial 15 and `examples/portal/check.sh` cover it.
- `test/auditvolume` reports the time for 1 and 7 days.

## Compatibility

| Situation | Result |
|---|---|
| New portal, old gateway | everything works. The preview says that the gateway is too old |
| Old portal, new gateway | nothing changes. The endpoint is not used |
| Gateway replicas of both versions | a preview may get a 404 until the rollout ends. Nothing is stored |
| Portal replicas of both versions | an old replica cannot open a value that a new one stored: a game added or an account made during the rollout. It heals when the rollout ends |
| Portal back to an older build | values stored since then do not open there. Restore the database backup, or enter them again. The portal has not been in a release yet, so this concerns only builds from `main` |
| Database | only `portal_settings` is new. Old builds ignore it |

## Choices

| Question | Choice |
|---|---|
| Should the portal ask each gateway every minute, so that the alert also works when nobody has a page open? | No. The gateway has its own alerts, and polling adds signed requests |
| Should `/metrics` name the game whose gateway is unreachable? | No. Labels come from fixed lists. The log names it |
| May everybody who can open a draft see the preview? | Yes, `game.view`. The stricter choice is `tool.draft` or `tool.publish` |
| Is a week the right longest window? | Yes. At 100 calls a second it stops at the time bound and says so |
| Publish a `gwctl` image? | Not now, because no release is planned. The `Dockerfile` target is ready for it |
