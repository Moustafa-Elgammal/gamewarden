# Tutorial 20: Limits for groups of players and for a season

Verified against GameWarden main, because it needs a version after v0.7.0 (see the
[changelog](../../CHANGELOG.md)). About 20 minutes. The script
[`20-limits-for-groups-and-seasons.sh`](20-limits-for-groups-and-seasons.sh) does the same steps, and CI runs it.

Until now every player had the same limits. In this tutorial everybody starts with a strict limit. Dave has played for a long time and
may sell more, and Erin has a subscription and may sell even more. Carol is new. Then a festival begins, and after it a shortage, and
you see which limit counts for whom.

## Before you start

You need the studio of [tutorial 13](13-run-the-studio-portal.md): you as the admin, and the game Tiny City. If you removed it, do its
steps 1 to 3 again. Two helpers make the commands shorter:

```bash
as_agent() { docker compose -f examples/portal/compose.yml exec player bash examples/portal/agent.sh "$@"; }
studio() { docker compose -f examples/portal/compose.yml exec player \
  /tmp/bin/studiocall --url http://gateway-city:8080 --player billing "$@"; }
```

The gateway of this studio runs as a real one does: agents sign in with OAuth, and the groups are in Postgres. Groups need both. With
`--dev-auth`, as in tutorial 1, the gateway has no endpoint to set a group.

Did you do tutorial 19 today? Then Carol, Dave and Erin have sold 2 units already, and every number below is 2 lower for you.

`as_agent` plays the agent of a player. `studio` plays your backend: it signs a request with the studio key.

## 1. Publish limits for groups

The file `examples/tutorials/city-groups.yaml` names two groups, and gives `sell_resource` other limits for them:

```yaml
groups: [established, subscriber]
tools:
  - name: sell_resource
    caps: {per_day_amount: 50, amount_param: quantity, game_per_day_amount: 2000000}
    caps_by_group:
      established: {per_day_amount: 300}
      subscriber: {per_day_amount: 600}
    seasons:
      - name: winter-market   # it is over, so it does nothing
        from: 2026-12-01T00:00:00Z
        to: 2026-12-10T00:00:00Z
        caps: {per_day_amount: 400}
```

1. In the portal, open **Changes** and click **Upload a file**. Choose `examples/tutorials/city-groups.yaml`.
2. Read the difference, and click **Publish**.

You can also fill this in by hand. Click **Add groups** in a draft, and then **Edit** next to a tool. The limits for groups are in a part that
you open:

![The form of sell_resource: 2,000,000 units for all players together, 300 for the group established and 600 for subscriber](../images/portal/edit-tool-groups.webp)

**The strict limit is in `caps`, and the groups raise it.** The gateway cannot tell a new player from one that it was not told about. This
way a new account has the strict limit from its first call, also when your backend's request is late.

## 2. See a limit without using it

Ask for far too much. The refusal says how much is left, and nothing is sold:

```bash
as_agent carol sell_resource '{"resource":"food","quantity":1000}'
```

```text
{"code":"daily_amount_cap","message":"sell_resource: 1000 needed, 50 left today","ok":false}
```

Carol has no group, so the limit of 50 counts. The winter market would have given everybody 400, but it is over. A season that
is over may stay in the manifest. It does nothing.

## 3. Say who is in a group

Only your backend can do this. It knows who has played for weeks and who paid:

```bash
studio --body '{"players":["dave"],"group":"established"}' PUT /v1/studio/player-groups
studio --body '{"players":["erin"],"group":"subscriber"}' PUT /v1/studio/player-groups
```

Ask for 1000 again, as Dave and as Erin:

```bash
as_agent dave sell_resource '{"resource":"food","quantity":1000}'
as_agent erin sell_resource '{"resource":"food","quantity":1000}'
```

Dave has 300 left, and Erin has 600. A change can take 15 seconds, because each gateway remembers the answer that long.

The refusal does not say that Dave is in a group. Neither does the tool list, and no agent can choose a group.

A name that the manifest does not have is refused with `422`, so a typo cannot go unnoticed:

```bash
studio --body '{"players":["erin"],"group":"subscribers"}' PUT /v1/studio/player-groups
```

### Let it end by itself

For a subscription, send the end of the paid time as `until`:

```json
{"players":["erin"],"group":"subscriber","until":"2027-02-01T00:00:00Z"}
```

Afterwards the player has no group, and the limit in `caps` counts again. Nobody has to take anybody out. To do it by hand, send an
empty `group`.

## 4. Look it up in the portal

When Erin writes to your support, they want to know which limits hold. Open **Players** and search for `erin`. The page shows the
group and until when. Staff can see it, and cannot change it.

![The Players page after a search for erin: the group is subscriber, until a date, with the limits that hold for Erin](../images/portal/player-group.webp)

## 5. Start a festival

Make a draft in **Changes** and click **Edit as text**. Add this season below the winter market. Set `from` to today and `to` to a
week from now:

```yaml
      - name: harvest-festival
        from: 2027-01-01T00:00:00Z
        to: 2027-01-08T00:00:00Z
        caps: {per_day_amount: 100, game_per_day_amount: 5000000}
        caps_by_group: {subscriber: {per_day_amount: 900}}
```

Click **Save to draft**, then **Publish**. The **Tools** page now shows the festival, and when it ends.

The form can do this too, under **Other limits for a season**. You enter the times in your own time zone, and the form shows them in UTC:

![The form of sell_resource with a season: its name, when it begins and ends, and the amount a day](../images/portal/edit-tool-season.webp)

Ask for 1000 as all three:

```bash
as_agent carol sell_resource '{"resource":"food","quantity":1000}'
as_agent dave sell_resource '{"resource":"food","quantity":1000}'
as_agent erin sell_resource '{"resource":"food","quantity":1000}'
```

| | Without a season | In the festival | Why |
|---|---|---|---|
| Carol, no group | 50 | 100 | The festival raises the limit in `caps` |
| Dave, `established` | 300 | 300 | The group has its own limit, and the festival does not name the group |
| Erin, `subscriber` | 600 | 900 | The festival names the group |

The more specific limit counts. For each number, the gateway takes the first of these that is set:

1. the season, for the player's group
2. the tool, for the player's group (or the season, when it is a shortage, see step 6)
3. the season
4. the tool

If you want more for Dave too, name `established` in the season.

## 6. Turn it into a shortage

Food is short, and agents should sell less for a week. Change the season in another draft: call it `shortage`, and give it only this:

```yaml
        caps: {per_day_amount: 20}
```

Publish it, and ask for 1000 as all three again. Everybody has 20 left. A season that **lowers** a limit holds for groups too, unless it
names them. One that **raises** it does not. So neither can surprise you: to give a group more, you always name it.

## 7. When it ends

Nothing to do. After `to`, the old limits are back. What a player sold that day stays counted, so let an event begin and end at
midnight UTC.

Do you want to end it early? Roll back to the version before, or publish one with an earlier `to`.

## Clean up

Keep the studio if you go on with [tutorial 21](21-compare-players-with-and-without-an-agent.md). Otherwise:

```bash
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## What you learned

- The manifest says what a group may do. Your backend says who is in it.
- The strict limit belongs in `caps`, and groups raise it.
- The more specific limit counts. A season raises the limit only of groups that it names, and lowers it for all others.
- Seasons and `until` end by themselves.
- Do not sell higher limits in a game where players compete. The
  [best practices](../guides/best-practices.md#the-whole-game-know-the-largest-effect-of-one-day) say why.

Next: [compare players with and without an agent](21-compare-players-with-and-without-an-agent.md).
