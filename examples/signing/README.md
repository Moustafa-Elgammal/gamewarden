# Signature verifier examples

One small file per language that checks the gateway's signed calls: the signature, the
timestamp skew, a constant-time compare, and idempotency keys. Copy the file for your language
into your backend. The walkthrough is [tutorial 3](../../docs/tutorials/03-accept-signed-calls.md).

| Language | File | Test command (Docker only) |
|---|---|---|
| Go | `go/sigverify.go` (uses `pkg/agentsig`) | `docker compose run --rm sig-go` |
| Python | `python/sigverify.py` (standard library) | `docker compose run --rm sig-python` |
| TypeScript | `typescript/sigverify.ts` (Node 22, no build step) | `docker compose run --rm sig-typescript` |
| C# | `csharp/SigVerify.cs` (.NET 8, no NuGet packages) | `docker compose run --rm sig-csharp` |
| Java | `java/SigVerify.java` (Java 21, standard library) | `docker compose run --rm sig-java` |
| PHP | `php/SigVerify.php` (PHP 8.2+, standard library; bring an `IdempotencyStore` for production) | `docker compose run --rm sig-php` |
| Ruby | `ruby/sigverify.rb` (Ruby 3.4, standard library) | `docker compose run --rm sig-ruby` |
| Elixir | `elixir/sigverify.ex` (Elixir 1.18+, Erlang/OTP only) | `docker compose run --rm sig-elixir` |
| Rust | `rust/src/lib.rs` (Cargo crate; `hmac` and `sha2`, because std has no HMAC) | `docker compose run --rm sig-rust` |
| Dart | `dart/lib/sigverify.dart` (Dart package; `crypto`, because the core libraries have no HMAC) | `docker compose run --rm sig-dart` |
| Swift | `swift/Sources/SigVerify/SigVerify.swift` (Swift package; `swift-crypto`, because CryptoKit is Apple-only) | `docker compose run --rm sig-swift` |

Each test checks `vector.json`, the shared test vector (also printed in
[docs/PROTOCOL.md](../../docs/PROTOCOL.md)), then a tampered signature, player, body and path, an
unknown key, a missing header, a timestamp six minutes off, and a replayed idempotency key. A Go
test fails if `vector.json` drifts from `pkg/agentsig`; regenerate it with
`AGENTSIG_WRITE_VECTOR=1 go test ./pkg/agentsig`.
