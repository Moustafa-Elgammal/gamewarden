# Studio portal demo

Two games, two gateways, a stand-in identity provider and the portal. Dev only.

```bash
docker compose -f examples/portal/compose.yml up -d --build portal gateway-city gateway-arena player
```

Open <http://127.0.0.1:18090/login?invite=demo-setup-code-0123456789> and sign in as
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
docker compose -f examples/portal/compose.yml --profile demo down -v
```

`examples/portal/check.sh` runs the same story through the API, and `check.sh browser` by clicking.
