# Tutorial 21: Compare players with and without an agent

Verified against GameWarden main, because it needs a version after v0.7.0 (see the
[changelog](../../CHANGELOG.md)). About 15 minutes. The script
[`21-compare-players-with-and-without-an-agent.sh`](21-compare-players-with-and-without-an-agent.sh) does the same steps, and CI
runs it.

Do players with an agent stay longer? Do they spend more? Your game knows who played and who paid. The gateway knows who used an
agent. In this tutorial you put the two together on your own computer, with made-up players, and read the result with care.

## Who sees what

| | Needs the admin key | Needs the network | Sees payments |
|---|---|---|---|
| `gwctl agent-players` asks the gateway who used an agent | yes | yes | no |
| `gwctl compare` joins that with your numbers | no | no | yes |

They are two commands, so the person who looks at payments does not need the key that can change your tools. The payments never leave
the computer.

## 1. Start a game and give it some players

You need the gateway of [tutorial 13](13-run-the-studio-portal.md), without the portal:

```bash
docker compose -f examples/portal/compose.yml up -d --build gateway-city
docker build --target gwctl -t gamewarden-gwctl .
```

The demo has no month of players. So write made-up calls into its audit log, for 47 players. Do this only in a demo:

```bash
docker compose -f examples/portal/compose.yml exec postgres psql -U demo -d city -c "
  INSERT INTO audit_events (tenant, player, tool, tier, outcome, code, args_sha, time)
  SELECT 'city', 'player-' || lpad(n::text, 3, '0'), 'get_city_state', 'read', 'ok', '', '',
    CASE WHEN n > 45 THEN timestamptz '2026-11-20 12:00Z' ELSE timestamptz '2026-12-21 12:00Z' + (n % 7) * interval '1 day' END
  FROM generate_series(1, 47) AS n"
```

45 players used their agent for the first time in the last third of December 2026. Two had one already in November. Do the next step within an hour: these
calls are old, and the gateway deletes old calls every hour.

## 2. Write down who used an agent

Make a directory that only you can read, and ask the gateway about December 2026. Both days are
included, in UTC:

```bash
mkdir -m 700 compare-demo
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/compare-demo:/work" -w /work \
  --network "container:$(docker compose -f examples/portal/compose.yml ps -q gateway-city)" \
  -e GAMEWARDEN_ADMIN_SECRET=demo-admin-key-city \
  gamewarden-gwctl agent-players --gateway-url http://127.0.0.1:8080 --from 2026-12-01 --to 2026-12-28 --out agents.json
```

```text
47 players used an agent from 2026-08-31 to 2026-12-28. The file holds their ids: delete it after use.
```

The command also looks at the 92 days before, to find the players who had an agent already.

- The key comes from the environment or a file, never from a flag. It goes only to an `https` address or to your own computer. That is
  why the command joins the network of the gateway here. Your real gateway has an `https` address.
- The audit log keeps 30 days by default (`--audit-retention`). Earlier use of an agent cannot be seen, so some players may be in
  the wrong group. Keep the log longer before you start: at least your range and the 92 days before it. The report says what the
  oldest call was.

**`agents.json` holds player ids.** Only you can read the file. Keep it on one computer, do not mail it, and delete it after use. The
command never writes over a file that exists.

## 3. Export your own numbers

Your game's database has the other half. Export one line for each player, with and without an agent:

```text
player,group_date,active_days_before,active_days_after,spend_before,spend_after
```

| Column | Meaning |
|---|---|
| `player` | The same player id that your backend gives to the gateway |
| `group_date` | For a player with an agent, the day it was linked. For the others, a day chosen in the same way for all, such as the day of a similar player with an agent. It is between `--from` and `--to` |
| `active_days_before`, `active_days_after` | Days on which the person played, in the 28 days before and after that day |
| `spend_before`, `spend_after` | What the person spent in the same days |

"Before" and "after" must be equally long. 28 days are good, because every weekday is in them four times.

A made-up export with 120 players is ready:

```bash
cp examples/tutorials/compare/players.csv compare-demo/
```

## 4. Compare

This command gets no key, and `--network none` shows that it needs no network:

```bash
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/compare-demo:/work:ro" -w /work --network none \
  gamewarden-gwctl compare --players players.csv --agents agents.json
```

```text
                                 with an agent             without
players                                     45                  73
active before                               45                  73
  and stayed active                 42 (93.3%)          57 (78.1%)
active days, before                      15.22               10.84
active days, after                       15.64                7.78
active days, change                      +0.42               -3.05
spend, before                             5.00                5.07
spend, after                              5.56                4.59
spend, change                            +0.56               -0.48
...
Difference of the changes, with an agent minus without, and its 95 percent range:
active days                              +3.48  +1.26 to +5.69
spend                                    +1.04  -0.22 to +2.29 (it includes 0, so there may be no difference)

* This is a comparison, not a proof. Players who link an agent are often the keener ones, and would
  perhaps have stayed longer and spent more without it. Comparing the change and not the level
  helps, and is not enough.
...
* The gateway's oldest event is of 2026-11-20 12:00 UTC, and not of 2026-08-31, where the search
  began. Earlier use of an agent cannot be seen, so some players may be in the wrong group. Events
  are kept for --audit-retention, 30 days if nobody changed it.
```

So players with an agent kept their active days, and the others lost three. For the spending, these numbers show no difference.

The two players from November are in neither group. Their time "before" was not a time without an agent.

Add `--json` to use the result in another program.

## 5. Read it with care

- **Look at the change, not at the level.** Players with an agent played 15 days already before they had one, the others 11. That says who links an
  agent, not what the agent does.
- **Look at the range.** The report shows the difference of the changes with a 95 percent range. When 0 is inside it, these numbers do
  not show a difference.
- **It is a comparison, not a proof.** The report says so every time. Somebody who links an agent in May may be somebody who has
  more time in May.
- **For a proof, draw lots.** Offer the agent to a random half of your players, and compare the halves. Count everybody who got the
  offer, not only those who took it.
- **Small groups get no numbers.** With fewer than 30 players in a group, the report shows only how many there are. A few players who
  spend much would decide the result, and you might recognize them.

Did your spending go up? Check also if other players are still happy. More income in the first month can cost you players in the
third.

## Clean up

```bash
rm -r compare-demo
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## What you learned

- The gateway tells who used an agent. Your export tells who played and paid. They meet only on your computer.
- The person who compares needs no key.
- A difference between the groups is a reason for a fair test, not the end of one.

Next: the [best practices](../guides/best-practices.md) for limits and events.
