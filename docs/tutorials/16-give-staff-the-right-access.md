# Tutorial 16: Give staff the right access

Verified against GameWarden v0.6.0 (see the [changelog](../../CHANGELOG.md)). About 15 minutes. The script
[`16-give-staff-the-right-access.sh`](16-give-staff-the-right-access.sh) does the same steps, and CI runs
it.

People join, change teams, lose phones and leave. In this tutorial you make a role for the night shift,
invite Sam with it, and then go through all of that.

[![Video, 17 seconds: make a role called Night shift that may stop tools, and create an invite link with it](../images/portal/roles.webp)](../images/portal/staff-access.mp4)

## Before you start

You need the studio of [tutorial 13](13-run-the-studio-portal.md) with you as the admin. If you removed it,
do its steps 1 to 4 again. This tutorial uses accounts with a password. With
[your own identity provider](17-connect-the-portal-to-your-studio.md), everything but step 5 is the same.

## 1. Choose from the ready-made roles

| Role | Good for | See | Stop tools | Draft | Publish, roll back, cut off agents | Staff, games, log |
|---|---|---|---|---|---|---|
| Viewer | Support, analysts | yes | | | | |
| Team lead | Whoever is on call for one game | yes | yes | yes | | |
| Tech manager | Whoever is responsible for the tools | yes | yes | yes | yes | |
| Admin | Two people, so that one can help the other | yes | yes | yes | yes | yes |

A person has one role for each game, or one for all games. A role for all games also covers games that you
add later. Managing staff and games, and reading the log, work only with a role for all games.

## 2. Make a role of your own

The night shift should stop a tool in an emergency, and nothing else. No ready-made role fits.

1. Open **Staff** and click **New role**.
2. Name it `Night shift` and tick **Stop and start tools**. Every role can see its games.
3. Click **Create role**.

![The role Night shift: only "Stop and start tools" is ticked](../images/portal/role.webp)

When you change the role later, the change applies at once to everybody who has it.

## 3. Invite somebody

1. Click **Invite**, choose `Night shift` for Tiny City, and click **Create link**.
2. Send the link to Sam in a private message. It works once, for 72 hours, and is not shown again.
3. To play Sam, open the link in a private window and make an account.

![The invite dialog, with a role for each game](../images/portal/invite.webp)

Did you send a link to the wrong person, or make one too many? **Open links**, under the list of people, has
every invite and reset link that nobody has used yet, with who made it and until when it works. Click
**Remove**, and the link stops working at once. The page cannot show the link itself again. If you lost it,
remove it and make a new one.

A link marked **Does not work** was made by somebody who has been blocked or has less access now. Nobody can use
it, and you can remove it. You see only the links that give no more than you may do yourself. The page tells you
when there are others.

Sam sees Tiny City, can stop its tools, and has no buttons for anything else. The server checks this too,
not only the page.

## 4. Change what somebody may do

Sam moves to support. Click **Edit** next to Sam, choose **Viewer**, and click **Save**. It applies to
Sam's next click. Sam does not have to sign in again.

![The dialog of a person: roles, a box to block them, and a button to reset password and app](../images/portal/edit-person.webp)

## 5. Somebody lost their phone

Make sure that it is really Sam who asks: call them, or meet them. Then click **Edit**,
**Reset password and app** and **Create link**, and send Sam the link. It works once, for 24 hours.

![The reset link for a person. It works once, for 24 hours](../images/portal/reset-link.webp)

A recovery code is quicker, when Sam still has one: it replaces the code from the app at sign-in, once.

## 6. Somebody leaves

Click **Edit**, tick **Block this person**, and click **Save**. They are signed out at once, and their open
links stop working. Their name stays in the log.

Do this also when you use an identity provider. Closing the account there stops new sign-ins, but an open
session in the portal can go on for up to 12 hours.

## 7. See who did what

Open **Log**. It has every invite, removed link, role change, reset, stop, draft and publication, with the person and the
time. Only an admin, or a role with this permission for all games, can read it.

## A short routine

- Have two admins. One can then reset the other.
- Once a month, read the list on **Staff**. Block whoever left, and lower the roles that nobody needs.
- Look at **Open links** at the same time, and remove what nobody needs.
- Give `Admin` to people, not to shared accounts. The log is only as good as its names.

## Clean up

```bash
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## What you learned

- A role belongs to a game. Give each person the smallest one that fits.
- Invites and resets are links that work once. Send them in private, and remove those that you do not need.
- Blocking works at once, and closing the account elsewhere does not replace it.

Next: [connect the portal to your studio](17-connect-the-portal-to-your-studio.md).
