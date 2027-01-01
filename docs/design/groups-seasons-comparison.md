# Design note: limits by group, limits for a season, and the comparison report

Status: accepted, in progress. It builds on [limits for the whole game](game-economy.md).

## Problem

1. Every player has the same limits. A new account gets the same as a subscriber.
2. A limit for an event has to be changed by hand, and changed back by hand.
3. Nobody can say whether players with an agent stay longer or spend more.

## Not in scope

Selling a group (that is the studio's shop), deciding by itself who is a new player, and sending data about
payments to the gateway.

## 1. Groups of players

```yaml
groups: [established, subscriber]
tools:
  - name: sell_resource
    caps: {per_day_amount: 50, amount_param: quantity}   # everybody the studio said nothing about
    caps_by_group:
      established: {per_day_amount: 300}
      subscriber: {per_day_amount: 600}
```

**The strict limit belongs in `caps`, and groups raise it.** The gateway cannot tell a player who is not new from one it was
not told about. So a new account has the strict limit from its first call, also when the studio's request is late or fails.

- `groups` names them: at most 20, each like a tool name. `caps_by_group` may use only these names.
- It can set `per_day_calls`, `per_day_amount` and `cooldown_seconds`. What it leaves out stays as in `caps`. 0 means
  "left out", so a group cannot remove a limit by mistake.
- It can change only a limit that `caps` has. So a player without a group always has a limit too.
- A group that is stricter than `caps` is allowed. `gwctl validate` and the portal warn about it.

**Who is in which group** is said only by the studio's server, signed with the studio key:

`PUT /v1/studio/player-groups` with `{"players": ["p1", "p2"], "group": "subscriber", "until": "2027-02-01T00:00:00Z"}`

- 1 to 1000 players, and at most 64 KiB like every request of the studio. An empty `group` takes them out. `until` is optional, for a subscription that ends.
  Afterwards the player has no group.
- A group that the active manifest does not name is refused with 422. All players of a request are changed, or none.
- `GET /v1/studio/admin/player-groups?player=p1` with the admin key tells staff the group. Staff cannot change it.
- The agent and the player's client never send a group. It is not in the tool list and not in a refusal.

Package `internal/groups`, with `Memory` and `groups/pgstore`, and a contract suite `groupstest.Run`:

```go
type Member struct{ Player, Group string; Until time.Time } // zero Until: no end
type Store interface {
	Set(ctx context.Context, tenant, group string, until time.Time, players []string) error
	Get(ctx context.Context, tenant, player string) (Member, error) // zero Group: none
	Prune(ctx context.Context, now time.Time) (int64, error)          // deletes members whose Until is over
}
```

- The gateway asks for action tools that have `caps_by_group`, and no others. Each replica keeps an answer for at most
  15 seconds, in a cache with a fixed size. Reading the group takes at most 3 seconds, then the call is refused.
- **When the store fails, the call is refused** with `policy_unavailable`. A group may be stricter than `caps`.
- Groups need Postgres. Only with `--dev-auth` they are kept in memory. Otherwise a gateway without `--postgres-url` treats
  the store as failing: `PUT` answers 503, and tools with `caps_by_group` are refused. The log and the output of `/readyz`
  say why. The gateway stays ready, because every other tool works.
- Memberships are deleted once `until` is over, by the same hourly job as other old rows.
- The group is read after the arguments were checked and before the approval is used. `until` is compared with the clock on
  every call, also for an answer from the cache.
- The change is one audit event with the signed name and the group, without a list of players.
- A group that the manifest no longer names is like no group.

## 2. Limits for a season

```yaml
    seasons:
      - name: winter-event
        from: 2027-01-10T00:00:00Z
        to: 2027-01-20T00:00:00Z
        caps: {per_day_amount: 900, game_per_day_amount: 5000000}
        caps_by_group: {subscriber: {per_day_amount: 1500}}
```

- It begins and ends by itself. `from` is included, `to` is not. Times need a zone.
- At most 20 for a tool, each at most 92 days, with a name of 1 to 64 characters, and two of one tool never overlap.
- `caps` can set every number of `caps`, and only a limit that `caps` has. `amount_param` stays.
- What was used today stays counted when a season begins or ends.
- A season that is over may stay in the manifest. It does nothing.
- The time is the gateway's clock.
- No cooldown is above 10 years. For `caps` that is a rule that came later: a manifest in use goes on, and a longer one counts as
  10 years.
- If a manifest in use had seasons that cannot be read or that overlap, the strictest of the possible limits would count.

## Which limit counts

One function decides, and everything uses it, also the portal's texts:

```go
// CapsAt is what limits a player of group at a time. group "" means none.
func (t Tool) CapsAt(group string, now time.Time) Caps
```

For each number on its own, the first of these that is set:

1. the season's `caps_by_group` for the group
2. the tool's `caps_by_group` for the group. When the season's `caps` set a stricter limit than the tool's `caps`, the
   stricter one of the group's and the season's
3. the season's `caps`
4. the tool's `caps`

So a group keeps its own limit in a season, unless the season names the group. **This is on purpose:** a season that
raises a limit for everybody does not raise it for a group. A season that lowers a limit holds for groups too, unless the
season names the group. For a cooldown the longer one is the stricter.

The gateway gives the policy store a tool whose `Caps` are the result. The stores do not know groups or seasons.
The rule "the limit for the game is at least 10 times the limit per player" must hold for every combination.

The check of past calls in the portal (`limitpreview`) knows neither group nor season of a past call. It uses `caps`
and says for which tools that is not the whole answer.

## 3. The comparison report

```text
gwctl agent-players --gateway-url https://gw.example.com --from 2027-01-01 --to 2027-01-28 --out agents.json   # needs the admin key
gwctl compare --players players.csv --agents agents.json                  # needs no key and no network
```

Two commands, because the person who compares payments should not need the key that publishes manifests. The key comes
from the environment or a file, never from a flag. It goes only to https or loopback, and redirects are not followed.

The studio exports one line for each player: `player,group_date,active_days_before,active_days_after,spend_before,spend_after`.
"Before" and "after" are equally long periods around the day in `group_date`. The agents file says which of these players
used an agent. `gwctl compare` prints the two groups next to each other.

A player who used an agent before their `group_date` is in neither group, and the report says how many they are: their time
before is not one without an agent. To find them, `agent-players` also searches the 92 days before `--from`. When the audit log does
not reach back that far, the report says that earlier use cannot be seen and that some players may be in the wrong group.

- **Payments never leave the studio's computer.** The gateway gets only a time range. `gwctl` joins on the computer and
  writes no player id to the output.
- The agents file is JSON with the range and the answer of the endpoint. It holds player ids, so it is created with mode 0600 and never
  written over a file that exists. Delete it after use.
- An error about the CSV names the line, never its text. A `group_date` outside the range is an error.
- A request of the endpoint covers at most 31 days, and a run at most 92 and the 92 before. `gwctl` asks day by day. A file has at most
  2 million players and 256 MiB.
- New admin endpoint: `GET /v1/studio/admin/agent-players?from=&to=&after=&limit=`, by player id in pages of at most 1000, with the
  time of the first and last successful call and their number. `from` and `to` are UTC days, both included. Only calls of tools count,
  not the events of players and staff in the same log. It takes turns with the other queries of staff. It reaches back as far as `--audit-retention`.
- The report shows for each group: players, players who stayed active, active days and spend before and after, and the
  difference of the changes with a 95 percent range.
- A group with fewer than 30 players gets no numbers, only its size.
- **It always says in words that this is a comparison, not a proof:** players who link an agent are often the keener ones.
  Comparing the change, not the level, helps and is not enough. A fair test gives the feature to a random half.
- Output as text and, with `--json`, as JSON.

## Portal

- The form of a tool has the limits by group and the seasons. The comparison of a draft shows them in words.
- The Tools page shows a running season with its name and end, and the next one.
- Searching a player shows the group and until when.

## Who changes what

| Branch | Owns |
|---|---|
| `economy/variants` | `internal/groups/...`, `CapsAt` and its manifest rules, its use in `internal/gateway`, the studio endpoint, wiring in `cmd/gateway` |
| `economy/compare` | `cmd/gwctl`, `internal/compare`, the `agent-players` endpoint and its query |
| `economy/portal`, `economy/docs`, `economy/all` | as in [game-economy.md](game-economy.md) |
