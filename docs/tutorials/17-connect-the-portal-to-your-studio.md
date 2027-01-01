# Tutorial 17: Connect the portal to your studio

Verified against GameWarden v0.7.0 (see the [changelog](../../CHANGELOG.md)). About 20 minutes. The script
[`17-connect-the-portal-to-your-studio.sh`](17-connect-the-portal-to-your-studio.sh) does the same steps, and
CI runs it.

The demo is over, and your own staff should use the portal. In this tutorial you connect it to an identity
provider, so that people sign in with their studio account, and you give it an admin key of its own. You
practise with a stand-in provider. The last step is your real installation.

![The sign-in page of a portal with an identity provider: Sign in with your studio account](../images/portal/sign-in-studio.webp)

## What you need

- Docker with Compose v2, and the ports 18090 and 15557.
- For your real installation: somebody who can register an application at your identity provider, such as
  Microsoft Entra ID, Okta, Google Workspace or Keycloak. It has to support OpenID Connect.

## 1. Register the portal at your identity provider

The provider needs three things from you, and gives you two back:

| You enter | Demo | Yours |
|---|---|---|
| Kind of application | Web application | Web application |
| Redirect address | `http://127.0.0.1:18090/login/callback` | `https://PORTAL-ADDRESS/login/callback` |
| Scopes | `openid email` | `openid email` |

| You get | Demo | Goes to |
|---|---|---|
| Client id | `portal` | `--oidc-client-id=` |
| Client secret | `demo-portal-client-secret` | `GAMEWARDEN_PORTAL_OIDC_CLIENT_SECRET` |

In the demo all this is done already, in `examples/portal/dex.yaml`.

An account at the provider alone gives nobody access. People also need an invite, as in tutorial 16.

## 2. Make an admin key for the portal

The portal signs its calls to each gateway with an admin key. Do not share the key that your scripts use:
with a key of its own, you can replace the portal's key without touching anything else.

```bash
mkdir -p .tutorial-keys
printf '{"portal-1":"tutorial-portal-admin-key-0001"}\n' > .tutorial-keys/admin-keys.json
chmod 600 .tutorial-keys/admin-keys.json
export KEYS_UID=$(id -u) KEYS_GID=$(id -g)   # the gateway runs as you, so it can read the file
```

For a real one, use `openssl rand -base64 48` as the secret. The gateway reads the file with
`--admin-keys-file`, next to the key in `GAMEWARDEN_ADMIN_SECRET`.

## 3. Start the portal

```bash
pdc() { docker compose -f examples/portal/compose.yml -f examples/portal/own-key.yml "$@"; }
pdc up -d --build portal gateway-city
```

These are the settings that matter. You find them in `examples/portal/compose.yml`:

| Setting | Meaning |
|---|---|
| `--public-url=` | The address that staff open. It has to match the redirect address |
| `--oidc-issuer=` and `--oidc-client-id=` | Your identity provider, and the client id that it gave you |
| `GAMEWARDEN_PORTAL_POSTGRES_URL` | A database for the portal alone |
| `GAMEWARDEN_PORTAL_SECRET` | At least 32 random bytes. It encrypts the admin keys. Keep a copy in another place than the database |
| `GAMEWARDEN_PORTAL_SETUP_CODE` | Makes the first person an admin. You remove it afterwards |

The portal also has a second port for your monitoring, `--ops-addr`. It is `127.0.0.1:9091` unless you change it,
so nobody outside can read it. Look at it from inside:

```bash
pdc exec dex wget -qO- http://127.0.0.1:9091/metrics | grep portal_sign_ins
```

The demo also has `--oidc-allow-insecure-http` and `--allow-http-gateways`, because everything is on your
computer. Leave them out in production.

When a setting is wrong, the portal does not start, and its log lists every problem at once.

## 4. Become the first admin

1. Open <http://127.0.0.1:18090/#/join/demo-setup-code-0123456789> and sign in.
2. The stand-in provider asks for an account. Use `ada@example.com` with the password `password`.

You are the admin now. The link works only while the portal has no staff.

To see that an account alone is not enough, open <http://127.0.0.1:18090> in a private window and sign in as
`lee@example.com` with the same password. The portal says that Lee has no access.

## 5. Add the game with its key

Click **Add game** and enter:

| Field | Value |
|---|---|
| Name | `Tiny City` |
| Id | `city` |
| Gateway address | `http://gateway-city:8080` |
| Admin key id | `portal-1` |
| Admin key | `tutorial-portal-admin-key-0001` |

The card says **Connected**.

## 6. Replace the key

Do this once now, so that it is not new to you in an emergency:

```bash
printf '{"portal-2":"tutorial-portal-admin-key-0002"}\n' > .tutorial-keys/admin-keys.json
pdc kill -s HUP gateway-city
```

Reload the page. The card says that the gateway refuses the admin key. Click **Edit** on the game, enter
`portal-2` and the new key, and save. The card is green again. Agents noticed nothing.

In production, put both keys into the file first, change the portal, and then remove the old key. The portal
then works all the time.

## 7. Invite a colleague

Open **Staff**, click **Invite**, choose a role, and send the link. Your colleague signs in with their studio
account. In the demo, use the link in the private window as Lee.

## 8. Clean up

```bash
pdc down -v
rm -r .tutorial-keys
```

## 9. Your real installation

The [runbook](../RUNBOOK.md#install-the-portal) has the commands for Kubernetes, and
[tutorial 18](18-run-the-studio-portal-on-kubernetes.md) practises them on a local cluster. Check this list before you
send the first invite:

- [ ] The portal is on a private network, behind a VPN or an internal load balancer, with https.
- [ ] The proxy limits requests per address for `/login`.
- [ ] The portal has its own database, and a backup of it.
- [ ] `GAMEWARDEN_PORTAL_SECRET` is random, and a copy is in your secret store. You can
      [replace it](../RUNBOOK.md#replace-the-portals-secret) later without stopping the portal.
- [ ] Every game has an admin key that only the portal uses.
- [ ] The setup code is gone from the settings, and the portal was restarted.
- [ ] There are two admins.
- [ ] Your monitoring reads `--ops-addr`, and [the portal's alerts](../RUNBOOK.md#watch-the-portal) reach
      somebody. The staff's address does not serve `/metrics`.
- [ ] Whoever is on call has done [tutorial 14](14-handle-an-incident-in-the-portal.md) once.

## When it does not work

| You see | Look at |
|---|---|
| The provider says that the redirect address is wrong | It has to match `--public-url` plus `/login/callback`, to the letter |
| You signed in, and the portal says that you have no access | You need an invite link, or the setup link when you are the first |
| Gateway refuses the admin key | The key id and the key, and that the gateway got `SIGHUP` after the file changed |
| Gateway does not answer | The address, seen from the portal's network and not from yours |

The runbook has [all symptoms](../RUNBOOK.md#portal-symptoms).

## What you learned

- The provider says who somebody is. The invite says what they may do.
- The portal has its own database, its own secret and its own admin key for each game.
- You can replace the key without stopping anything.
