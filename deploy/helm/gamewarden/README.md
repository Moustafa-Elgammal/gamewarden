# GameWarden Helm chart

Install command, secrets and options: [runbook, "Deploy with Helm"](../../../docs/RUNBOOK.md#deploy-with-helm).
Every value is explained in [`values.yaml`](values.yaml).

**Update and going back.** After v0.7.0 a manifest can have limits for the whole game, groups, seasons and `economy`. An earlier
gateway refuses such a manifest. So run `helm upgrade` for every gateway first, then for the portal, and publish the manifest afterwards.
Going back is the other way round: publish a manifest without these fields, then `helm rollback` the portal, then the gateways. The steps are in the
[runbook](../../../docs/RUNBOOK.md#update-from-v070-and-the-way-back).

**Limits for the whole game** are counted in Redis. Give it persistence when you use them. **Groups of players** need `postgres-url`.

Before players use it, go through the [go-live checklist](../../../docs/guides/go-live-checklist.md).
[`ci/golive-values.yaml`](ci/golive-values.yaml) is a production starting point. Check your copy from
the repository root (needs Docker only):

```bash
make golive-check VALUES=my-values.yaml
```
