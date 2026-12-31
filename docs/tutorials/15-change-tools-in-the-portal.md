# Tutorial 15: Change tools in the portal

Verified against gamewarden main (commit def508e). About 15 minutes. The script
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

![The form of sell_resource, with description, risk, limits and inputs](../images/portal/edit-tool.webp)

The gateway checks every save with the same rules as `gwctl validate`. A mistake is explained in the form,
and nothing that you typed is lost.

The draft page now shows the difference. Read it like a code review: it is exactly what will change for
players.

![The draft: amount a day was 300 and becomes 200. A note says that Lee's role cannot publish](../images/portal/draft.webp)

## 2. Publish it

Lee cannot publish. As yourself, open the draft, read the difference, and click **Publish**, twice: the
second time in the dialog.

![The dialog before publishing, with the tools that change](../images/portal/publish.webp)

Agents have the new limit within seconds, on every replica of the gateway. Nobody has to link again.

## 3. Roll back

The limit was too low, and players complain. On **Changes**, click **Roll back** next to version 1.

![The list of versions: version 2 is live, version 1 has a button to roll back](../images/portal/changes.webp)

To look first, click the version. The page shows what a rollback would change, and has the buttons
**Roll back to this version** and **Download**.

![Version 1, compared with the live tools: amount a day goes from 200 back to 300](../images/portal/version.webp)

A rollback never waits for a second person. Stopped tools stay stopped.

## 4. Two drafts at the same time

Make two drafts, and publish the first. Now open the second. The portal says that another version is live,
shows the difference again with that version, and does not let you publish.

Read the new difference. It also shows what your draft would undo. If that is what you want, click the
button to continue from the new version, and publish. Nobody overwrites a colleague's change without
seeing it.

## 5. Upload a file

Do you keep the manifest in a repository? Then work with files:

1. On **Changes**, click **Upload a file** and choose a manifest in JSON or YAML.
2. The file replaces the whole list of tools, so the draft also shows the tools that would disappear.
3. Publish it like any other draft.

**Download** on a version gives you a file for the way back into the repository. Agree on one place where
changes start, or the two will drift apart.

## 6. Ask for a second person

For a live game, two people should see every change. As the admin, open **Games**, click **Edit**, and turn
on **A second person must publish changes**.

![The settings of Tiny City, with "A second person must publish changes" turned on](../images/portal/second-person-setting.webp)

From now on, whoever edited a draft cannot publish it. The portal says so on the draft:

![A draft by the admin: somebody else has to publish it, because this game needs a second person](../images/portal/second-person.webp)

Stopping a tool and rolling back still need only one person. An incident must not wait.

You need two people whose role can publish. When you are the only one, leave this off.

## 7. Clean up

Click **Discard** on drafts that you do not need. The live tools do not change.

## What you learned

- A draft changes nothing. The difference shows what publishing will change.
- Every version is kept, so the way back is one click.
- A second person can be required for publishing, and never for stopping or rolling back.

Next: [give staff the right access](16-give-staff-the-right-access.md).
