# Tracing with Jaeger

Runs the compose demo with OpenTelemetry tracing on and Jaeger all-in-one as the trace store.
Nothing is installed on the host. See [the runbook](../../docs/RUNBOOK.md#tracing) for what is
and is not in a span.

From the repository root:

```bash
docker compose -f docker-compose.yml -f examples/tracing/compose.tracing.yaml up -d --build gateway
```

The overlay adds a `jaeger` service (`jaegertracing/all-in-one:1.62.0`, OTLP over HTTP on 4318,
UI on 127.0.0.1:16686, set `JAEGER_UI_PORT` to change it) and sets
`OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318` on the gateway.

Make calls and read the traces back from Jaeger's HTTP API, from a container on the compose
network (`gamewarden_default` for the default project name):

```bash
docker run --rm --network gamewarden_default -v "$PWD/examples/tracing:/t:ro" \
  python:3.13-slim python -B /t/check.py
```

`check.py` sends two MCP tool calls with a `traceparent` it chose. The overlay sets
`GAMEWARDEN_OTEL_TRUST_TRACEPARENT=true` (the `--otel-trust-traceparent` flag), so the gateway joins
that trace. Without it, the default for untrusted agents, each request starts a new trace that
links to the caller's span, and the caller's sampled flag decides nothing. The script also sends
one dev API call with a secret-looking argument. It prints each trace as a tree of spans, checks that every pipeline stage and the signed backend request are there, and fails if
the secret appears anywhere in Jaeger. The city backend verifies every signature, so a
successful call also shows that the `traceparent` header does not break signing.

Last, it walks a confirmation: `build_structure` (`confirm: true`) through the dev API, the
player's approval, and the retried call, each in a trace of its own. It checks that the
`gamewarden.confirm.approve` span links to the asking `gamewarden.call`, that the retried call's
`gamewarden.confirm` span links to both, and that the confirmation id is nowhere in Jaeger. Jaeger
shows span links as `FOLLOWS_FROM` references.

Open <http://127.0.0.1:16686> and pick the service `gamewarden` to browse the same traces.

Stop it with the same files:

```bash
docker compose -f docker-compose.yml -f examples/tracing/compose.tracing.yaml down
```
