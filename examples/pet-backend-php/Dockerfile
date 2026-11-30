# Build from the repository root: docker build -f examples/pet-backend-php/Dockerfile .
FROM php:8.4-cli
WORKDIR /app
COPY examples/signing/php/SigVerify.php /app/SigVerify.php
COPY examples/pet-backend-php/server.php /app/server.php
USER nobody
EXPOSE 9090
# A fresh shop on every start, like the other backends. The built-in server runs one worker by
# default; SQLite and the idempotency table keep it correct with more (PHP_CLI_SERVER_WORKERS).
ENTRYPOINT ["sh", "-c", "rm -f /tmp/petshop.sqlite && exec php -S \"${BACKEND_ADDR:-127.0.0.1:9090}\" /app/server.php"]
