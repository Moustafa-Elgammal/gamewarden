# Pawprint Pets manifest

`manifest.yaml` describes the toy pet shop API in `../pet-backend-go`, `../pet-backend-python`,
`../pet-backend-typescript`, `../pet-backend-csharp`, `../pet-backend-java`, `../pet-backend-php`,
`../pet-backend-ruby`, `../pet-backend-elixir`, `../pet-backend-dart`
and `../pet-backend-rust`.
It is the manifest built in [tutorial 2](../../docs/tutorials/02-describe-your-actions.md), and the
tutorial's script fails if the two differ. Validate it with
`docker compose run --rm dev go run ./cmd/gwctl validate examples/pet-shop/manifest.yaml`.
