# Tutorial 14: Handle an incident in the portal

Verified against GameWarden v0.7.0 (see the [changelog](../../CHANGELOG.md)). About 15 minutes. The script
[`14-handle-an-incident-in-the-portal.sh`](14-handle-an-incident-in-the-portal.sh) does the same steps, and
CI runs it.

It is 14:00 and food sells at ten times its price. Agents have noticed. In this tutorial you find out who
is involved, stop only what has to stop, and bring it back when the game is fixed.

[![Video, 18 seconds: a team lead stops sell_resource with a reason, sees it on the overview, and starts it again](../images/portal/stopped.webp)](../images/portal/stop-a-tool.mp4)

## Before you start

You need the studio of [tutorial 13](13-run-the-studio-portal.md): you as the admin, Lee as the team lead,
and the game Tiny City. If you removed it, do its steps 1 to 4 again.

This helper makes one call as a player's agent, so that you can see what an agent sees:

```bash
as_agent() { docker compose -f examples/portal/compose.yml exec player bash examples/portal/agent.sh "$@"; }
as_agent alice sell_resource '{"resource":"food","quantity":10}'
```

## Which stop do you need?

Take the smallest one that solves the problem. All of them work from the next call on.

| What is wrong | What to stop | Who can do it |
|---|---|---|
| One tool has a bug | That tool, for everybody | Team lead, tech manager, admin |
| One tool is abused by one player | That tool, for one player | Team lead, tech manager, admin |
| One player cheats, or their account was stolen | Every tool, for that player | Team lead, tech manager, admin |
| One agent misbehaves, the player is fine | Cut off the agent. The player can link it again | Tech manager, admin |
| You do not know yet, and it is bad | Every tool, for everybody | Team lead, tech manager, admin |

No stop waits for a second person, also when publishing does.

## 1. Find out what happens

As Lee, open Tiny City.

1. **Overview** has the calls of the last hour. Many failed calls mean that the game does not answer as it
   should. Many refused calls mean that a limit is doing its work.
2. Open **Tools** and click `sell_resource`. The page **Activity** shows who used it, and why a call was
   refused.
3. Narrow it down with a player, a result or a time, and click **Show**.

![The Activity page, filtered by sell_resource: one successful call by alice, and one that was refused with invalid_arguments](../images/portal/activity.webp)

The portal shows who called which tool and when. It does not show what the agent sent, because the gateway
keeps only a fingerprint of that.

## 2. Stop the tool

1. Open **Tools** and click **Stop** next to `sell_resource`.
2. Leave **Only for one player** empty. Write a **Reason** that a colleague understands tomorrow.
3. Click **Stop now**.

![The dialog that stops sell_resource, with the reason "Wrong price since 14:00"](../images/portal/stop.webp)

Try it as Alice's agent:

```bash
as_agent alice sell_resource '{"resource":"food","quantity":10}'
```

The answer has the code `switched_off` and tells the agent not to retry until the game turns the tool back
on. Every other tool still works. The stop is on the overview, where everybody on the team sees it.

![The overview with a red line: sell_resource is stopped for everybody, and a button to start it again](../images/portal/stopped.webp)

## 3. Stop one player

Bob was reported for selling all day. Open **Players** and click **Stop** next to `bob`. This stops every
tool for Bob's agents, reading included. Bob can still play the game by hand: the portal never touches the
game itself.

![The dialog that stops all tools for bob](../images/portal/stop-player.webp)

To stop only one tool for one player, use **Stop** on the **Tools** page and enter the player's id under
**Only for one player**.

## 4. Cut off an agent

Sign in as yourself, because a team lead cannot do this. Open **Players**, find Bob's agent under **Linked
agents**, and click **Cut off**.

![The dialog that cuts off Bob's agent. It says that the player can link it again](../images/portal/cut-off.webp)

The agent loses its access with the next call. It is the right answer for a lost laptop or an agent that
the player no longer controls. It does not keep a cheater out, because the player can link a new agent.
Stop the player's tools for that.

## 5. Stop everything

When you do not know yet what is wrong, click **Stop every tool**, at the top of every page of the game. Agents
then cannot do anything in this game, not even look. Players who play by hand notice nothing.

## 6. Start again

The overview lists every stop under **Stopped now**. Click **Start again** next to each one, as soon as its
reason is gone. The stops are independent: ending "every tool" does not end the stop of `sell_resource`.

A tool also stays stopped when you publish or roll back tools, so a fix cannot start it by accident.

## 7. Write it down

- On **Activity**, filter by the tool and the time, and click **Export CSV**. The file has the newest 5,000
  calls that match.
- As the admin, open **Log**. It has every stop and start, with the person, the time and the reason.

![The staff log: who stopped, started, drafted, published and rolled back, with the time and details](../images/portal/log.webp)

## If the portal is down

Agents and players do not depend on the portal, and neither do the stops: they stay as they are. To stop a
tool without the portal, call the gateway with the admin key. The runbook has the
[commands](../RUNBOOK.md#kill-switches-and-revoking-access). Try them once before you need them.

## What you learned

- Stop the smallest thing that solves the problem, and give a reason.
- Stopping a player's tools keeps a person out. Cutting off an agent does not.
- Every stop stays until somebody ends it, and the log knows who did what.

Next: [change tools in the portal](15-change-tools-in-the-portal.md).
