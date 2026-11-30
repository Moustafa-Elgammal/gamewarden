# Build from the repository root: docker build -f examples/pet-backend-elixir/Dockerfile .
FROM elixir:1.19-slim
WORKDIR /app
COPY examples/signing/elixir/sigverify.ex /app/sigverify.ex
COPY examples/pet-backend-elixir/server.exs /app/server.exs
USER nobody
ENV HOME=/tmp
EXPOSE 9090
ENTRYPOINT ["elixir", "/app/server.exs"]
