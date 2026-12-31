# Studio portal demo

Two games, two gateways, a stand-in identity provider and the portal. Dev only.

```bash
docker compose -f examples/portal/compose.yml up -d --build portal gateway-city gateway-arena player
```

Open <http://127.0.0.1:18090/#/join/demo-setup-code-0123456789> and sign in as
`ada@example.com` with the password `password`. The first person becomes the admin. Add a game:

| Field | First game | Second game |
|---|---|---|
| Id | `city` | `arena` |
| Gateway address | `http://gateway-city:8080` | `http://gateway-arena:8080` |
| Admin key | `demo-admin-key-city` | `demo-admin-key-arena` |

The `player` container plays two players of the city game, so its pages have something to show: calls,
linked agents and a connected game client.

Then open **Staff**, invite somebody, and use the link in a private window as `lee@example.com` (same
password).

To change a tool, open a game, then **Changes** and **New draft**. Publishing affects only the demo.

```bash
docker compose -f examples/portal/compose.yml --profile demo --profile local down -v
```

## Without an identity provider

A second portal on port 18091 uses accounts with a password and an authenticator app:

```bash
docker compose -f examples/portal/compose.yml up -d --build portal-local gateway-city gateway-arena player
```

Open <http://127.0.0.1:18091/#/join/demo-setup-code-0123456789>, choose an email and a password, and
scan the code with your authenticator app. **Staff** has the reset links and the roles. When the only
admin is locked out:

```bash
docker compose -f examples/portal/compose.yml exec portal-local /portal \
  --public-url=http://127.0.0.1:18091 --local-accounts --reset-link=you@example.com
```

## Pictures and videos for the docs

`examples/portal/media.sh` clicks through the demo and records everything in `docs/images/portal`, in about four
minutes. Run it when the pages change, look at the result, and commit it.

## Check

`examples/portal/check.sh` runs the same story through the API, and `check.sh browser` by clicking.
