# Pet shop backend (Dart)

A toy REST API for the fictional Pawprint Pets game. It accepts the gateway's signed calls
(see [tutorial 3](../../docs/tutorials/03-accept-signed-calls.md)) and honors idempotency keys.
It is served by `dart:io`'s `HttpServer` and checks calls with
[`../signing/dart/lib/sigverify.dart`](../signing/dart/lib/sigverify.dart), a path dependency used
unchanged. That brings the one package it needs, `crypto`, pinned in the committed `pubspec.lock`.
The manifest that describes it is [`../pet-shop/manifest.yaml`](../pet-shop/manifest.yaml), built up
in [tutorial 2](../../docs/tutorials/02-describe-your-actions.md).

```bash
docker compose -f examples/pet-backend-dart/compose.yml up --build -d
curl -s -X POST -H 'X-Dev-Player: p1' -d '{"arguments":{"pet":"rex","food":"fish","amount":2}}' \
  http://127.0.0.1:8090/v1/tools/feed_pet/call
docker compose -f examples/pet-backend-dart/compose.yml down
```

The gateway is on `127.0.0.1:${GW_PORT:-8090}` and the backend on `127.0.0.1:${PET_PORT:-9190}`.
The gateway runs with `--dev-auth` and in-memory stores: local trying only.

| Endpoint | What it does |
|---|---|
| `GET /api/v1/shop` | coins and pet names |
| `GET /api/v1/pets/{name}` | one pet |
| `POST /api/v1/pets/feed` | feed a pet (kibble 1 coin, fish 2 coins a unit) |
| `POST /api/v1/pets/adopt` | adopt a pet for 50 coins |

State is in memory and resets on restart. Refusals are a `4xx` with a short code and hint, such as
`not_enough_coins: need 50, have 20`; the gateway passes them to the agent as `backend_rejected`.

## The signed path and body

The server reads the body as raw bytes before it checks anything. `dart:io` keeps no raw request
line. It parses the request target with `Uri.parse`, so the server checks the signature over
`request.uri`. That
gives back what the gateway sends byte for byte, because the gateway escapes with upper case hex
and leaves unreserved characters alone. A target that `Uri.parse` rewrites, such as one with a `.`
or `..` segment or lower case hex, no longer matches its signature and gets `401`. It fails
closed.

The image compiles the server with `dart compile exe` and runs it from `scratch` with only the
Dart runtime files, as user `65534`.
