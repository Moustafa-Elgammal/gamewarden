# Tutorial 15: Change tools in the portal

Verified against GameWarden v0.7.0 (see the [changelog](../../CHANGELOG.md)). About 20 minutes. The script
[`15-change-tools-in-the-portal.sh`](15-change-tools-in-the-portal.sh) does the same steps, and CI runs it.

Limits need tuning, and you do not want a deployment for each one. In this tutorial Lee prepares a change,
you publish it, and you take it back. You also see what happens when two people change tools at the same
time, and how to require a second person.

[![Video, 26 seconds: make a draft, change the daily limit, compare it with the live tools, publish it and roll back](../images/portal/draft.webp)](../images/portal/change-a-limit.mp4)

## Before you start

You need the studio of [tutorial 13](13-run-the-studio-portal.md): you as the admin, Lee as the team lead,
and the game Tiny City. If you removed it, do its steps 1 to 4 again.

## How a change goes live

| | What it is | Agents see it |
|---|---|---|
| Draft | A copy of the live tools that you edit. It can wait for days | No |
| Version | A published draft. The gateway keeps every one | Only the live version |
| Rollback | An older version, made live again | Within seconds |

## 1. Make a draft

As Lee, open Tiny City, then **Changes**.

1. Click **New draft**. Under **What changes?** write `Lower the daily sell limit`, and click
   **Make draft**.
2. Click **Edit** next to `sell_resource`, and set **Amount a day** to 200.
3. Click **Save to draft**.

![The form of sell_resource, with description, risk and limits. Four parts for other limits and for the economy are closed](../images/portal/edit-tool.webp)

The gateway checks every save with the same rules as `gwctl validate`. A mistake is explained in the form,
and nothing that you typed is lost.

After v0.7.0 the form also has limits for the whole game, for groups of players and for seasons, and what the tool does to the
economy. Update the gateways first and then the portal before you use them. Tutorials [19](19-see-and-limit-the-economy.md) and [20](20-limits-for-groups-and-seasons.md) use them.

In a hurry? **Edit** next to a tool on the **Tools** page makes the draft for you, and opens it when you save.

The draft page now shows the difference. Read it like a code review: it is exactly what will change for
players.

![The draft: amount a day was 300 and becomes 200. A note says that Lee's role cannot publish](../images/portal/draft.webp)

## 2. See what a limit would have refused

Is a limit too strict? Before you publish it, compare it with what players really did.

1. As Lee, make another draft: `Look less often`. Click **Edit** next to `get_city_state`, set
   **Seconds between calls** to 3600, and click **Save to draft**.
2. Under **What these limits would have refused**, choose **Last 7 days** and click **Check past calls**.

The page says that 1 of 3 calls would have been refused, from 1 of 2 players. Alice looked at the city
twice within an hour, and Bob only once. If your agents played more, your numbers are larger.

Nothing changes in the game, and you can publish without this check. Everybody who can open the draft can
use it, up to 20 times an hour. Now click **Discard**: this draft was only a test.

### How to read the numbers

| On the page | What it means |
|---|---|
| Would be refused | Past calls that the limits in the draft refuse. A refused call uses nothing up, as in the real check |
| Not judged | Calls that the limits of that time refused. Nobody knows if they would have worked, so they are not in the other numbers |
| Only a part of the period | There were too many calls or players. The numbers are right up to the time shown, and the real ones can be higher. Try fewer days |
| Oldest recorded call | If it is much later than the start of the period, look at how long your gateway keeps calls (`--audit-retention`) |

The numbers are about the past. With other limits, players would have done other things. Also keep in mind:

- **The amount a day is not covered.** The gateway keeps a fingerprint of what an agent sent, not the
  amount. The page names the tools where the draft changes it.
- **Limits for the whole game are not covered.** Neither are the group of a player nor a season: the check uses the normal
  limits, and names the tools where that is not the whole answer. These exist only after v0.7.0.
- The limit a minute, stopped tools and what an agent is allowed to do are not checked.
- A call counts from the moment it ended. The real check takes the day on which it started, so a call over
  midnight UTC can count for the next day.
- A cooldown that started before the period is not known.
- Calls that ran at the same time are judged one after the other.
- A call without a record is missing. That happens when a gateway crashes, or when its audit queue is full.
  Then the numbers are too low.
- A call that was cut off counts when the game may have acted (`outcome_unknown`), because the gateway counts
  it too. Older gateways did not count it. For calls from before your upgrade, the numbers can be slightly too high.

A large game can have more calls in a week than the gateway reads in 15 seconds. It then answers for the
first part of the period. If the page says that the gateway is too old, update the gateway. You can still
publish.

## 3. Publish it

Lee cannot publish. As yourself, open `Lower the daily sell limit`, read the difference, and click **Publish**, twice: the
second time in the dialog.

![The dialog before publishing, with the tools that change](../images/portal/publish.webp)

Agents have the new limit within seconds, on every replica of the gateway. Nobody has to link again.

## 4. Roll back

The limit was too low, and players complain. On **Changes**, click **Roll back** next to version 1.

![The list of versions: version 2 is live, version 1 has a button to roll back](../images/portal/changes.webp)

To look first, click the version. The page shows what a rollback would change, and has the buttons
**Roll back to this version** and **Download**.

![Version 1, compared with the live tools: amount a day goes from 200 back to 300](../images/portal/version.webp)

A rollback never waits for a second person. Stopped tools stay stopped.

## 5. Two drafts at the same time

Make two drafts, and publish the first. Now open the second. The portal says that another version is live,
shows the difference again with that version, and does not let you publish.

Read the new difference. It also shows what your draft would undo. If that is what you want, click the
button to continue from the new version, and publish. Nobody overwrites a colleague's change without
seeing it.

## 6. Edit as text, or upload a file

The list of tools with their limits is the game's **manifest**. To change much at once, or to copy a tool, edit
it as a whole: open a draft and click **Edit as text**.

![The manifest of a draft as text, in the window Edit the manifest as text](../images/portal/edit-as-text.webp)

Under **Format** you choose YAML or JSON. The gateway checks the text when you click **Save to draft**, and a mistake
is shown with its line. The gateway keeps the content, not your comments.

Do you keep the manifest in a repository? Then work with files:

1. On **Changes**, click **Upload a file** and choose a manifest in JSON or YAML.
2. The file replaces the whole list of tools, so the draft also shows the tools that would disappear.
3. Publish it like any other draft.

**Download** on a version gives you a file for the way back into the repository. Agree on one place where
changes start, or the two will drift apart.

## 7. Ask for a second person

For a live game, two people should see every change. As the admin, open **Games**, click **Edit**, and turn
on **A second person must publish changes**.

![The settings of Tiny City, with "A second person must publish changes" turned on](../images/portal/second-person-setting.webp)

From now on, whoever edited a draft cannot publish it. The portal says so on the draft:

![A draft by the admin: somebody else has to publish it, because this game needs a second person](../images/portal/second-person.webp)

Stopping a tool and rolling back still need only one person. An incident must not wait.

You need two people whose role can publish. When you are the only one, leave this off.

## 8. Clean up

Click **Discard** on drafts that you do not need. The live tools do not change.

## What you learned

- A draft changes nothing. The difference shows what publishing will change.
- Past calls show whether a limit on calls or a cooldown is too strict. They do not show it for amounts.
- Every version is kept, so the way back is one click.
- A second person can be required for publishing, and never for stopping or rolling back.

Next: [give staff the right access](16-give-staff-the-right-access.md).
