# Design note: limits for the whole game, and what agents do to its economy

Status: accepted, in progress. The decision is in [DECISIONS.md](../DECISIONS.md).

## Problem

Every daily cap is per player. In the city example a player may sell 300 units a day. With 10,000 players that is
3 million units, and nobody broke a rule. A studio needs two things that the gateway does not have:

1. **A limit for the whole game**, so the largest possible effect of one tool on one day is known.
2. **Numbers about amounts.** The audit log knows calls. It does not know how much was sold or earned.

## Not in scope

Limits by kind of player, limits that end by themselves, comparing players with and without an agent, and sending
alerts by mail or chat. Alerts go through Prometheus as today.

## 1. Limits for the whole game

```yaml
caps:
  per_day_amount: 300
  amount_param: quantity
  game_per_day_amount: 2000000   # all players together
```

| Field | Meaning |
|---|---|
| `game_per_day_calls` | calls a UTC day, all players of the game together |
| `game_per_day_amount` | sum of `amount_param` a UTC day, all players together |

Rules of the manifest:

- Each needs the limit per player of the same kind, and is at least 10 times as large, for every combination of
  [group and season](groups-seasons-comparison.md). So a few players cannot use up the day for everybody. `gwctl validate` and
  the portal say how many players can: the limit for the game divided by the largest limit per player, rounded up.
- `game_per_day_amount` needs `amount_param`, like `per_day_amount`.
- Not on tools of the tier `read`, and not on `relay` tools, also not in a season. There the player's own client says what
  happened, and a limit for everybody needs the word of the game's server.
- No limit is above 9007199254740991. Up to there every store counts exactly. For the limits per player that is a rule that
  came later, so a manifest in use may still break it.

How it is counted:

- `Reserve` checks and claims it in the same atomic step as the limits per player: under the same lock in memory,
  in the same Lua script in Redis. The order is switches, cooldown, limits per player, limits for the game.
- `Settle(false)` gives it back together with the claim of the player. "When a call counts" in `PROTOCOL.md` holds
  for both. A claim is given back on the day it was made on.
- A release never takes a counter below 0, of a player or of the game. So a claim from before Redis lost its data
  makes no room.
- With a limit for the game, a call is finished when the agent leaves: from `Reserve` on, each step has its own time and not
  the agent's, 10 seconds for the call to the game. A gateway that stops waits for it. It is settled and audited with the game's answer. If the agent left before the
  request was sent, nothing is sent and the claim is given back. Tools without such a limit work as before.
- The counter also knows how much of it is from calls with `outcome_unknown`. The gateway sets `Unknown` on the
  `Reservation` before `Settle(true)`. The interface `Policy` stays as it is.
- Every action tool is counted, also without such a limit. So a limit that is set at noon knows the morning.
  The amount is counted when the tool has `amount_param`, also without `per_day_amount`. Without a limit an argument
  that is missing or below 0 counts as 0 and is not refused, as before.
- The sum for the game stops at 9007199254740991 and the claim remembers what it really added. So no single player can
  break the counter of everybody with one huge number.
- A store that fails refuses the call, as today. A Redis that lost its data starts the day again at zero. That is
  already so for the limits per player. For the limit of the game it means that the whole game gets the limit of a day once more.
- During a rolling update, replicas of the earlier version do not count. The limit is exact from the next UTC
  day after the update.

New result codes: `game_daily_call_cap` and `game_daily_amount_cap`. The message names the tool and says that the
limit of the game is reached. It never says how much is used or left: that is about other players. An agent
can find out the rest by trying smaller amounts once the rest is below its own limit. That is a sum and no player, and is accepted.

Metric: `gamewarden_game_cap_used_ratio{tool,kind}`, `kind` is `calls` or `amount`, from 0 to 1. Only tools with a
limit for the game have it, and it goes when the limit goes. It comes from the last `Reserve` this replica saw, and is 0 once that day is over. Alerts
use `max by (tool, kind)`: a warning from 0.8, and another one when it is used up.

## 2. Daily totals

```yaml
economy: {flow: in, unit: coins, result_field: earned}
```

| Field | Meaning |
|---|---|
| `flow` | `in`: the tool brings something into the game's economy. `out`: it takes something out. Required |
| `unit` | what is counted, such as `coins`. 1 to 32 characters. Required |
| `result_field` | a whole number at the top level of the game's answer. Without it the total is the sum of `amount_param` |

Rules: only on action tools. Either `result_field` or `amount_param` is there. No `result_field` on a `relay` tool,
because that answer comes from the player's own client, and a player could write any number into the statistics.

`economy` without `result_field` needs the same of `amount_param` as `per_day_amount` does: an integer param with `min` of 0
or more that is not optional. A call belongs to the day on which its limits were claimed.

An answer without the field, or with something that is not a whole number from 0 to 9007199254740991 in plain digits
(`120`, not `"120"`, `120.0` or `1.2e2`), does not change the call. It counts as `unmeasured`.

What is stored is one row for each game, tool, unit, flow and UTC day:

| Column | |
|---|---|
| `calls`, `total` | calls that succeeded, and their sum |
| `unknown_calls` | calls with `outcome_unknown`. Nobody knows their value, so it is not in `total` |
| `unmeasured` | calls that succeeded without a usable number |

- **No player is stored in it.** The audit log stays as it is: a hash, never the arguments.
- It is for people to look at. No limit depends on it, so a failure never stops a call. It is logged and counted in
  `gamewarden_economy_dropped_total`.
- Each replica adds up in memory and writes every 5 seconds and at shutdown. A crash loses at most that.
- Sums stop at the largest 64 bit number. They never wrap around.
- Postgres with `--postgres-url`, otherwise memory. `--economy-retention` (default `9600h`, 400 days; `0` keeps all)
  deletes old rows. A row is small: 50 tools for 400 days are 20,000 rows.

Package `internal/economy`:

```go
type Key struct{ Tenant, Tool, Unit, Flow, Day string } // Day is 2006-01-02, UTC
type Totals struct{ Calls, Total, UnknownCalls, Unmeasured int64 }
type Row struct { Key; Totals }
type Store interface {
	Add(ctx context.Context, rows []Row) error                          // adds to what is there, all rows or none
	Days(ctx context.Context, tenant, from, to string) ([]Row, error)   // both days included, by day, then tool
	Prune(ctx context.Context, before string) (int64, error)
}
```

Implementations: `Memory` and `economy/pgstore`. Both pass `economytest.Run`. `Recorder` does the adding up.

After a write that timed out nobody knows whether it worked. So the recorder uses a second interface, and sends a batch
again with the same number until the store has it:

```go
type Writer interface {
	AddOnce(ctx context.Context, writer string, seq int64, rows []Row) error // adds nothing when seq is not above the last one of writer
}
```

In Postgres the last number of each run of a gateway is in the table `economy_writers`, in the same statement as the
totals. Numbers that are 30 days old are deleted.

## 3. Admin API

`GET /v1/studio/admin/economy?days=30` with the admin signature. `days` is 1 to 90, default 30, today included. More than 90
is taken as 90.

```json
{
  "from": "2027-01-01", "to": "2027-01-30",
  "rows": [{"day": "2027-01-30", "tool": "sell_resource", "unit": "coins", "flow": "in",
            "calls": 120, "total": 24000, "unknown_calls": 1, "unmeasured": 0}],
  "today": [{"tool": "sell_resource", "calls": 121, "amount": 12100, "unknown_calls": 1, "unknown_amount": 100,
             "calls_cap": 0, "amount_cap": 2000000}]
}
```

`today` has every action tool of the active manifest, also those of the tier `sensitive`, with what the limits have counted. 0 as a cap means no limit. The
limits are those of now for a player without a group, so a running season is in them. It
comes from the policy store through an optional interface:

```go
// GameUsage is what all players together used of a tool on a UTC day.
// The unknown ones are part of Calls and Amount: nobody knows whether the game did them.
type GameUsage struct{ Calls, Amount, UnknownCalls, UnknownAmount int64 }
type GameUsageReader interface {
	GameUsage(ctx context.Context, tenant string, tools []string) (map[string]GameUsage, error)
}
```

The endpoint takes turns with the other queries of staff. When the policy store fails,
the answer is 503. A day without calls has no row. A gateway of an earlier version answers 404, and the portal says so.

## 4. Portal

- A new part **Economy** of a game, for everybody who may view the game (`PermView`), through
  `GET /api/games/{id}/read/economy?days=30`.
- On top, today against the limits for the game, each with a bar. From 80% it says so in words, not only in color.
- Below, for each unit: in, out and the difference for the period, a small chart by day, and the same as a table.
  Units are never added to each other.
- Calls that are unknown or unmeasured are shown next to the totals, because the totals are too low by them.
- The form of a tool and the text editor can set the new fields. The comparison of a draft shows them.
- A field that the portal does not know is shown by its name and value in the form and the comparison, and no form drops it.
- The form says how many players can use up a limit for the game, and today shows how much is from unknown outcomes.
- The check of past calls does not cover limits for the game, and says so.
- No new npm packages. The chart is SVG.

## Order of an update

First every gateway, then the portal, then the first manifest with new fields. Going back is the other way round: first a
manifest without the new fields, then the portal, then the gateways. A portal of an earlier version does not show the new fields, and its
form drops them.

## Who changes what

| Branch | Owns |
|---|---|
| `economy/caps` | `internal/policy/...`, `internal/manifest`, `internal/limitpreview`, metric and alert of the limit, `docs/reference` |
| `economy/totals` | `internal/economy/...`, recording in `internal/gateway`, `internal/adminapi`, flags and wiring in `cmd/gateway`, chart values for the flag |
| `economy/portal` | `web/portal`, `internal/portal`, `examples/portal` |
| `economy/docs` | tutorials, guides, `MANIFEST.md`, `PROTOCOL.md`, `RUNBOOK.md`, `SECURITY-MODEL.md`, `FEATURES.md`, `ROADMAP.md`, `AGENTS.md`, `CHANGELOG.md`, `site/nav.mjs`, `examples/city` |
| `economy/all` | everything together, by the manager |
