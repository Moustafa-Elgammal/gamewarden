# Tutorial 13: Run the studio portal

Verified against GameWarden v0.7.0 (see the [changelog](../../CHANGELOG.md)). About 20 minutes. The script
[`13-run-the-studio-portal.sh`](13-run-the-studio-portal.sh) does the same steps, and CI runs it.

The studio portal is a website for your staff. They see what agents do in your games, stop a tool in an
incident, and change tools without a command line. In this tutorial you run it for the example game, as
two people: **you**, the admin, and **Lee**, a team lead.

[![Video, 28 seconds: add a game, then look at its overview, tools, activity and players](../images/portal/overview.webp)](../images/portal/tour.mp4)

## What you need

- Docker with Compose v2.
- An authenticator app on your phone, such as Google Authenticator, 1Password or Aegis.

## 1. Start the portal and a game

```bash
docker compose -f examples/portal/compose.yml up -d --build portal-local gateway-city player
```

This starts the portal, a gateway with the Tiny City tools, and two players whose agents use them. It is
a demo: every key in it is public.

## 2. Become the first admin

Open <http://127.0.0.1:18091/#/join/demo-setup-code-0123456789>.

1. Enter your email address and a password of at least 12 characters.
2. Scan the code with your authenticator app, and type the six digits that it shows.
3. Click **Create account**.
4. Save the ten recovery codes, then click **I saved them**. Each one signs you in once when you do not
   have your phone.

![The page Join the studio portal: email, password, a QR code for the authenticator app and the code from it](../images/portal/join.webp)

![Ten recovery codes, with the buttons Copy and I saved them](../images/portal/recovery-codes.webp)

The link with the setup code works only while the portal has no staff. Everybody else needs an invite.

## 3. Add the game

Click **Add game** and enter:

| Field | Value |
|---|---|
| Name | `Tiny City` |
| Id | `city` |
| Gateway address | `http://gateway-city:8080` |
| Admin key id | `admin-1` |
| Admin key | `demo-admin-key-city` |

![The form that adds a game, filled in for Tiny City](../images/portal/add-game.webp)

The card says **Connected** when the portal reaches the gateway and the key is right. The portal keeps the
key encrypted and never shows it again.

![The list of games: Tiny City is connected, with tools version 1 and 4 tools](../images/portal/games.webp)

## 4. Invite a team lead

1. Open **Staff** and click **Invite**.
2. Choose **Team lead** for Tiny City, and click **Create link**.
3. Open the link in a private window and make Lee's account the same way as yours. Your authenticator
   app can hold both.

Lee sees Tiny City only, and has no **Staff** page. The ready-made roles:

| Role | See | Stop tools | Draft changes | Publish and roll back | Staff, games and log |
|---|---|---|---|---|---|
| Viewer | yes | | | | |
| Team lead | yes | yes | yes | | |
| Tech manager | yes | yes | yes | yes | |
| Admin | yes | yes | yes | yes | for all games |

With **New role** on the Staff page you make your own.

## 5. See what agents did

As Lee, open Tiny City:

- **Overview:** the calls of the last hour, and what is stopped.
- **Tools:** every tool with its limits. Click `sell_resource` to see who used it.
- **Players:** linked agents, and players whose game is connected.

![The Tools page: four tools with their state, risk, limits, and calls in the last hour](../images/portal/tools.webp)

![The Players page: active players, connected game clients and linked agents](../images/portal/players.webp)

Alice's agent sold something, and one of its calls was refused with `invalid_arguments`.

## 6. Stop a tool

As Lee, open **Tools**, and click **Stop** next to `sell_resource`. Give a reason and click **Stop now**.
Agents are refused from the next call on. **Start again** brings it back. A stop never waits for anybody
else.

## 7. Change a limit, publish it, and roll it back

As Lee:

1. Open **Changes** and click **New draft**. Say what changes, and click **Make draft**.
2. Click **Edit** next to `sell_resource`. Set **Amount a day** to 200 and click **Save to draft**.
3. The page shows the difference: 300 before, 200 after. Lee's role cannot publish.

As yourself, open the draft and click **Publish**. Players' agents have the new limit at once. If it was a
mistake, click **Roll back** next to version 1.

To have every change checked by a second person, edit the game and turn on **A second person must publish
changes**.

## 8. Help somebody who lost their phone

Open **Staff**, click **Edit** next to Lee, then **Reset password and app**. Send Lee the link. It works
once, for 24 hours. The first use ends every session that Lee has open.

When you are the only admin and you are locked out, whoever runs the server makes the link:

```bash
docker compose -f examples/portal/compose.yml exec portal-local /portal \
  --public-url=http://127.0.0.1:18091 --local-accounts --reset-link=you@example.com
```

## 9. Clean up

Keep it running if you go on with tutorials 14 to 16. They use this studio.

```bash
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## Run it for your studio

- **Keep it on a private network**, behind a VPN or your internal load balancer. It holds the admin key of
  every game.
- **Use your identity provider if you have one** (`--oidc-issuer`), so that people who leave the studio lose
  access there. Passwords are for studios without one.
- **Use https.** The portal refuses to start with another address, except on your own computer.
- The [runbook](../RUNBOOK.md#studio-portal) has the installation on Kubernetes, backups, keys and what to
  do when something is wrong.

- **Update the gateways first, then the portal**, and publish a manifest with new fields last. Going back is the other way round. See
  the [runbook](../RUNBOOK.md#update-from-v070-and-the-way-back).

## What you learned

- One portal shows every game. What a person sees and may do comes from their role for each game.
- Stopping is quick and needs nobody else. Changing goes through a draft that everybody can compare.
- Rolling back is one click, because every version is kept.

## Next

Each of these goes deeper into one job:

- [Handle an incident](14-handle-an-incident-in-the-portal.md): which stop to use, and what agents see.
- [Change tools](15-change-tools-in-the-portal.md): drafts, versions, files and a second person.
- [Give staff the right access](16-give-staff-the-right-access.md): roles, invites, resets, people who leave.
- [Connect the portal to your studio](17-connect-the-portal-to-your-studio.md): your identity provider, your
  gateway, and the list for production.
