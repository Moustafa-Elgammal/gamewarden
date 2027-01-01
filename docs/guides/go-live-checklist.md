# Go-live checklist

Every setting a studio needs before real players link an agent, on one page. Each line says what to
do and why; the links have the how. To see the pieces work first, do
[tutorial 6](../tutorials/06-go-live.md).

On Kubernetes, start from the chart's
[sample production values](../../deploy/helm/gamewarden/ci/golive-values.yaml) and check your copy:

```bash
make golive-check VALUES=my-values.yaml
```

It prints `fix` for what is wrong and `review` for what deserves a second look, and fails when
there is anything to fix. Lines marked **checked** below are covered by it. It reads one file, so it
cannot see your secrets, your databases or your identity provider. When the setup runs,
[`gwctl preflight`](first-pilot.md#2-check-the-setup) checks it from outside.

## 1. Shared state

- **Redis is set** (`--redis-addr`). **Checked.** Without it each replica keeps its own limits,
  caps, kill switches and replay check, and loses them on restart.
- **Redis has a password and TLS** (`GAMEWARDEN_REDIS_PASSWORD`, `--redis-tls`), and is on a private
  network. **Checked** that TLS is on. Whoever can write to Redis can lift limits and kill switches. Set `maxmemory-policy noeviction`: a Redis that evicts keys lifts caps. The chart refuses several replicas without Redis.
  See [Redis with a password and TLS](../RUNBOOK.md#redis-with-a-password-and-tls).
- **Postgres is set** (`GAMEWARDEN_POSTGRES_URL`), with TLS in the URL (`sslmode=require` or
  stricter). Without it, links, confirmations, manifest versions and the activity feed are lost on
  restart. The log then warns `confirmation and auth stores` with `kind` `memory`.
- **Postgres is backed up, and you have restored a backup once.** Redis needs no backup. See
  [backup and retention](../RUNBOOK.md#backup-and-retention).
- **Two replicas or more.** **Checked.**

- **The studio portal, if you run it, has its own database, a backup of it, and a copy of its secret.**
  See [run the studio portal](../RUNBOOK.md#studio-portal).

- **Redis keeps its data on disk, if you use `game_per_day_calls` or `game_per_day_amount`** (`appendonly yes`, on a volume).
  A Redis that lost its data gives the whole game the limit of a day once more.
- **Postgres is set, if you use `caps_by_group`.** Without it those tools are refused.
- **Update in this order: every gateway, the portal, then the first manifest with new fields.** Going back is the other way round. See
  [the update from v0.7.0](../RUNBOOK.md#update-from-v070-and-the-way-back).

## 2. Addresses

- **`--public-url` is the final `https://` address.** **Checked.** Tokens are bound to it, so
  changing it later makes every player link again.
- **TLS ends at your proxy or Ingress**, and its certificate renews by itself. **Checked** for the
  Ingress.
- **`--client-ip-header` names a header your proxy overwrites.** **Checked.** Empty, all players
  share one registration limit. If the proxy only appends to it, a caller can fake its address.
- **The proxy limits connections and requests for each client address.** The gateway bounds what one
  request costs, not how many there are.
- **The proxy's access log leaves out the query of `/v1/studio/`.** Staff requests name a player there (`?player=`). In nginx use
  `$uri` in the `log_format`, not `$request`.
- **The ops port is not public.** It serves health and metrics without a login.
- **`--tenant` is the game's name.** **Checked.** Grants, limits and audit events belong to it.

## 3. Secrets

- **The studio key and the admin key are different, random and 32 bytes or longer**
  (`openssl rand -hex 32`). The admin key can change every tool, so only your deploy pipeline and
  on-call staff need it.
- **Keys come from key files**, so you can [rotate them](../RUNBOOK.md#secrets-and-key-rotation)
  without a restart. **Checked.** Rotate each key once before launch.
- **`--dev-auth` and `--oidc-allow-insecure-http` are off.** **Checked.** With the first, anyone can
  act as any player.

## 4. Sign-in

Skip this section if players link with a code from your game only.

- **The player claim never changes and equals your player id** (`--oidc-player-claim`). An email
  address can change, and then belongs to someone else.
- **Back-channel logout is on and you have tested it**: sign in, end the session at the identity
  provider, and see the agent get a 401. **Checked** that it is on. See
  [back-channel logout](../RUNBOOK.md#back-channel-logout-cut-agents-off-when-the-idp-session-ends).

## 5. Tools and limits

- **Start with `--max-scope=coach`.** **Checked.** Agents can look but not act. Raise it after a few
  quiet days: [pilot rollout](../RUNBOOK.md#pilot-rollout-coach-first).
- **Every tool that spends or moves something has a cap**, and what cannot be undone has
  `confirm: true`. See [best practices](best-practices.md#caps-and-cooldowns-cap-what-can-be-lost).
- **Your backend verifies the signature and treats a repeated idempotency key as the same call.**
  [Tutorial 7](../tutorials/07-test-your-integration.md) and `gwctl preflight` test the signature. Test
  the repeated key by hand: [how](first-pilot.md#3-test-one-action-by-hand).
- **The network policy is on**, with who may call in and where the gateway may connect.
  **Checked.**

## 6. Watching it

- **Metrics are scraped and the [alert rules](../../deploy/prometheus/alerts.yaml) reach a person.**
  **Checked** that scraping is on. Fire one test alert.
- **`--audit-retention` matches your privacy policy** (30 days by default). **Checked** that it is
  not unlimited. Audit events hold the player id, never the arguments.
- **Traces are sampled**, 1% to 10%, if tracing is on. **Checked.** Give them the audit log's access
  rules: they hold the player id too.

## 7. Rehearse on the real setup

Run `gwctl preflight` first, with every address of your setup, until it prints no `fix` and you know why each
check that did not run is not needed. The last line counts them.

Do these before players arrive, with the people who will be on call:

1. Switch one tool off and on again with the
   [kill switch](../RUNBOOK.md#kill-switches-and-revoking-access).
2. Upload a manifest and [roll it back](../RUNBOOK.md#manifest-upload-and-rollback).
3. Revoke one player's agents.
4. Stop Redis for a minute. Calls must be refused, and work again when it returns.
5. Restart one replica while an agent is playing. The player should not notice.
