# Build from the repository root: docker build -f examples/pet-backend-dart/Dockerfile .
FROM dart:3.10 AS build
# The same layout as the repository, so the path dependency ../signing/dart resolves.
WORKDIR /src/examples
COPY examples/signing/dart/pubspec.yaml signing/dart/pubspec.yaml
COPY examples/signing/dart/lib signing/dart/lib
COPY examples/pet-backend-dart/pubspec.yaml examples/pet-backend-dart/pubspec.lock pet-backend-dart/
WORKDIR /src/examples/pet-backend-dart
# --enforce-lockfile uses pubspec.lock as committed.
RUN dart pub get --enforce-lockfile
COPY examples/pet-backend-dart/server.dart server.dart
RUN dart compile exe server.dart -o /pet-shop

# /runtime holds the few system files a compiled Dart program needs.
FROM scratch
COPY --from=build /runtime/ /
COPY --from=build /pet-shop /pet-shop
USER 65534:65534
EXPOSE 9090
ENTRYPOINT ["/pet-shop"]
