# gamewarden Helm chart

Install command, secrets and options: [runbook, "Deploy with Helm"](../../../docs/RUNBOOK.md#deploy-with-helm).
Every value is explained in [`values.yaml`](values.yaml).

Before players use it, go through the [go-live checklist](../../../docs/guides/go-live-checklist.md).
[`ci/golive-values.yaml`](ci/golive-values.yaml) is a production starting point. Check your copy from
the repository root (needs Docker only):

```bash
make golive-check VALUES=my-values.yaml
```
