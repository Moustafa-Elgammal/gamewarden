# Build from the repository root: docker build -f examples/pet-backend-rust/Dockerfile .
# The context must hold examples/signing/rust: the server uses that crate as a path dependency.
FROM rust:1.91-slim-bookworm AS build
WORKDIR /src
COPY examples/signing/rust/Cargo.toml examples/signing/rust/
COPY examples/signing/rust/src examples/signing/rust/src
COPY examples/pet-backend-rust/Cargo.toml examples/pet-backend-rust/Cargo.lock examples/pet-backend-rust/
COPY examples/pet-backend-rust/src examples/pet-backend-rust/src
WORKDIR /src/examples/pet-backend-rust
# --locked uses Cargo.lock as committed.
RUN cargo build --release --locked

FROM gcr.io/distroless/cc-debian12:nonroot
COPY --from=build /src/examples/pet-backend-rust/target/release/pet-backend-rust /pet-backend
USER nonroot
EXPOSE 9090
ENTRYPOINT ["/pet-backend"]
