# Tutorial 19: See and limit what agents do to your economy

Verified against GameWarden main, because it needs a version after v0.7.0 (see the
[changelog](../../CHANGELOG.md)). About 20 minutes. The script
[`19-see-and-limit-the-economy.sh`](19-see-and-limit-the-economy.sh) does the same steps, and CI runs it.

Every player of Tiny City may sell 300 units a day. That sounds small. With 10,000 players it is 3 million units, and nobody
broke a rule. In this tutorial you see what agents bring into the game, set a limit for all players together, and run into it.

## Before you start

You need the studio of [tutorial 13](13-run-the-studio-portal.md): you as the admin, and the game Tiny City. If you removed it, do its
steps 1 to 3 again.

Do you have a studio from v0.7.0 or earlier? Update the gateway first, then the portal. An older gateway refuses the new fields, and
an older portal drops them.

A small helper lets you play an agent of any player:

```bash
as_agent() { docker compose -f examples/portal/compose.yml exec player bash examples/portal/agent.sh "$@"; }
```

## 1. Two lines in the manifest

Open `examples/city/manifest.yaml`. The tool `sell_resource` has these lines:

```yaml
caps: {per_day_amount: 300, amount_param: quantity, game_per_day_amount: 2000000}
economy: {flow: in, unit: coins, result_field: earned}
```

| | What it says |
|---|---|
| `per_day_amount: 300` | One player sells at most 300 units a day |
| `game_per_day_amount: 2000000` | All players together sell at most 2 million units a day |
| `flow: in`, `unit: coins` | A sale brings coins into the game |
| `result_field: earned` | The game answers `{"earned": 20, ...}`. That is the number to add up |

The limit counts **units**, because the gateway must know the amount before the call. The total counts **coins**, because the
game's answer tells them after it.

## 2. Open the Economy page

In the portal, open Tiny City, then **Economy**.

- On top is today, against the limit for the game. Alice's agent sold 10 units, of 2 million.
- Below are the coins of each day: what came in, what went out, and the difference. Alice's 10 units of food earned 20 coins.

Your page is almost empty. After a busy month it looks like this (the numbers are made up):

![The Economy page: today 1,730,220 of 2,000,000 units are sold, with the note Almost used up. Below are the coins that came in and went out, and a chart by day](../images/portal/economy.webp)

New numbers need up to 5 seconds. The page has no players. To see who used a tool, open **Activity**.

## 3. Set a small limit

Two million is too much to reach by hand, so make the game tiny. As yourself:

1. Open **Changes**, click **New draft**, and call it `A tiny economy`. Click **Make draft**.
2. Click **Edit as text**. Change `per_day_amount` of `sell_resource` from 300 to 2, and `game_per_day_amount` from 2000000 to 20.
3. Click **Save to draft**, read the difference, and click **Publish**.

The form has these limits too: click **Edit** next to `sell_resource`, and open **Limits for all players together**.

The limit for the game must be at least 10 times the one for a player. Try 10 for the game, and the gateway refuses the draft. Otherwise
a few players could use up the day for everybody.

## 4. Run into it

Alice sold 10 units before the change, so she is over her own limit:

```bash
as_agent alice sell_resource '{"resource":"water","quantity":1}'
```

The call is refused with `daily_amount_cap`. That is her limit as one player.

The game has room for 10 more units. Five other players sell 2 each. Their agents link by themselves:

```bash
for player in carol dave erin frank grace; do
  as_agent $player sell_resource '{"resource":"water","quantity":2}'
done
```

All five sales work. Now Henry comes. He has sold nothing today, and still:

```bash
as_agent henry sell_resource '{"resource":"water","quantity":2}'
```

```text
{"code":"game_daily_amount_cap","message":"sell_resource: this does not fit into the game's limit for today","ok":false}
```

The agent reads that the game's limit is the reason. The message does not say how much is used.

The day is used up. Every sale by an agent is refused until midnight UTC. Players who play the game themselves notice nothing.

Alice's 10 units counted, although you set the limit after she sold them. The gateway counts from the first call of the day, also
before there is a limit.

## 5. Read the day

Look at **Economy** again. Today has 20 of 20 units used, and 30 coins came in: 20 from Alice's food and 10 from the water.

Calls that were refused are not in the totals. Two other kinds are shown next to them, because the true total can be higher:

| | What happened |
|---|---|
| Unknown | The call was cut off, so nobody knows if the game paid (`outcome_unknown`). It uses up the limit, and the page shows how much of the limit that is |
| Unmeasured | The sale worked, but the game's answer had no usable number. It must be in plain digits: `120`, not `"120"` or `120.0` |

## 6. Get told before it happens

Nobody looks at a page all day. The gateway has a metric for each limit of the game, from 0 to 1:

```bash
docker run --rm --network "container:$(docker compose -f examples/portal/compose.yml ps -q gateway-city)" \
  postgres:17-alpine wget -qO- http://127.0.0.1:9090/metrics | grep '^gamewarden_game_cap_used_ratio'
```

It says 1 for `sell_resource`: everything is used. (The command borrows a container that has `wget`, because the gateway's
own has no tools in it.)

The [alert rules](../../deploy/prometheus/alerts.yaml) warn you from 0.8, and again when a limit is used up. What to do then is in the
[runbook](../RUNBOOK.md#limits-for-the-whole-game).

## 7. Open the market again

Open **Changes** and click **Roll back** next to version 1. Henry can sell at once:

```bash
as_agent henry sell_resource '{"resource":"water","quantity":2}'
```

What was sold today stays counted. Only the limit changed. Do the same after an outage of your game, when calls with an unknown outcome
used up the day: raise the limit, and there is nothing to reset.

## 8. Choose your own number

Do not guess. Add `economy` first, without a limit for the game, and watch for two weeks. Then take the busiest normal day, times
three. The [best practices](../guides/best-practices.md#the-whole-game-know-the-largest-effect-of-one-day) explain why.

## Clean up

Keep the studio if you go on with [tutorial 20](20-limits-for-groups-and-seasons.md). Otherwise:

```bash
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## What you learned

- A limit for each player does not bound the game. `game_per_day_amount` and `game_per_day_calls` do.
- `economy` adds up what a tool brings in or takes out, without players.
- The limit stops calls. The total only tells you, and never stops anything.
- A limit that you set today counts the whole day.
- The limit is counted in Redis. In your real setup, give Redis persistence: one that lost its data starts the day again. This demo
  counts in the gateway's memory.

Next: [limits for groups of players and for a season](20-limits-for-groups-and-seasons.md).
