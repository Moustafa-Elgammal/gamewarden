# Your first pilot

A pilot is a few players, a few weeks, and agents that can look but not act. This page is the plan. The
[go-live checklist](go-live-checklist.md) has every setting, and the [runbook](../RUNBOOK.md) says how to
operate the gateway.

## 1. Who takes part

- **One person from the game's backend**, who can change how it checks signatures.
- **One person who operates the gateway**, and one more who can stop it when the first is away.
- **Five to twenty players** who said yes, know that it is a test, and know where to write to you. Start with
  your own staff.

Agree on two things before the start: who may stop the pilot, and what would make you stop it.

## 2. Check the setup

Start the gateway with `--max-scope=coach`. Every agent is then read only, whatever a player chooses.

On Kubernetes, check the values file first: `make golive-check VALUES=my-values.yaml`. Then check the
running setup from outside with `gwctl preflight`. Build it as an image, and run it where it can reach the
backend and Redis:

```bash
docker build --target gwctl -t gamewarden-gwctl .
docker run --rm -v "$PWD:/work:ro" \
  -e GAMEWARDEN_SIGNING_SECRET -e GAMEWARDEN_REDIS_PASSWORD \
  gamewarden-gwctl preflight \
  --backend-url=https://game.example.com --public-url=https://gamewarden.example.com \
  --oidc-issuer=https://login.example.com --redis-addr=redis.example.com:6379 --redis-tls \
  --replicas=2 --client-ip-header=X-Real-IP \
  /work/manifest.yaml
```

Give the flags the values that the gateway has. The two secrets come from your environment. A backend on a
private address also needs `--backend-allow-private`. For certificates from your own CA, mount the CA's PEM file
and name it in `SSL_CERT_FILE`. All flags are in the
[reference](../reference/flags.md#gwctl-preflight).

| Result | What to do |
|---|---|
| `pass` | nothing |
| `fix` | repair it, and run the command again. It exits with status 1 as long as there is one |
| `review` | look at it. The check found something to decide, or it did not run and says what was missing |

The last line also counts the checks that did not run. The result is good when there is no `fix`, and you know
why each check that did not run is not needed, such as the identity provider when you have none. If you give an
address and its checks cannot start, for example because the secret did not reach the container, that is a `fix`.

It only reads: it calls one read tool of your backend with `GET`, and never an action. It can see that a client
address header is named, but not whether your proxy overwrites it. Look at the proxy yourself.

## 3. Test one action by hand

The gateway gives every call an idempotency key. Your backend must do a repeated key once, and answer with the
stored result. A read cannot prove that, so do it yourself on a test server, with a test player:

1. Pick an action that changes something you can count, such as coins.
2. Sign one request as the [protocol](../PROTOCOL.md) describes, and send it twice, with the same key.
   [Tutorial 3](../tutorials/03-accept-signed-calls.md) shows the commands.
3. Both answers must be the same, and the player's coins must have changed once.

Do this before you raise the scope, not after.

## 4. Invite the players

- Invite your staff first, and everybody else two days later.
- Players with Claude Desktop can follow [tutorial 12](../tutorials/12-connect-claude-desktop-as-a-player.md).
  Copy it into your help pages.
- Tell them what an agent can see, that it cannot act, and how to remove it.

## 5. Look every day

Ten minutes, by the same person, at the same time:

- **Alerts.** Any [alert](../../deploy/prometheus/alerts.yaml) of the last day.
- **Results.** Most calls are `ok`. Look up every other result code in
  [troubleshooting](troubleshooting.md).
- **Who plays.** One player with most of the calls is an agent in a loop, or a tool description that it does
  not understand.
- **Your backend.** Its error rate and its load, compared with the week before.
- **What players write.** Answer each of them.

The [studio portal](../tutorials/13-run-the-studio-portal.md) shows the first three in the browser.

## 6. Stop everything

One switch stops every agent of the game on its next call, on every replica. People who play the game
themselves notice nothing.

- **In the portal:** [stop everything](../tutorials/14-handle-an-incident-in-the-portal.md#5-stop-everything).
- **Without it:** the [kill switch](../RUNBOOK.md#kill-switches-and-revoking-access), with neither a tool nor
  a player in the body.

A stop lasts only as long as the store that holds it. With Postgres, which the checklist asks for, it is recorded
there and lasts until somebody turns it off. With Redis alone it needs the append only file, or a restart of
Redis starts again what you stopped. With neither, a restart of the gateway does. After an outage, look at the
list of stops before you trust it.

Do it once before the first player arrives, and restart Redis while it is on. Smaller stops, for one tool or one player, are in the same places.

## 7. Raise the scope

Go on to actions when all of this is true:

- Two weeks without a stop, and without an alert that nobody can explain.
- The action test of step 3 is done for every action that you turn on.
- Every action has a cap, and what cannot be undone has `confirm: true`.

Then follow the [rollout in the runbook](../RUNBOOK.md#pilot-rollout-coach-first). Run preflight again, with
`--max-scope=operator`. Players who linked during the pilot link again to allow actions.

## What is not proven yet

- **Sign-in with a hosted identity provider.** Preflight checks the provider's documents and keys. It cannot
  sign a person in. The project tests against Keycloak, not against a hosted service. Sign in yourself, with a
  test account, before the pilot.
- **The Unity relay client in Windows and Android players.** It is tested with .NET, not in a built game. If
  your game uses the relay, test it on your devices first.
