#!/bin/sh
# Entry point of the webgl browser container (image mcr.microsoft.com/playwright, browsers
# included). Installs the pinned playwright package once, then runs drive.mjs.
#   run.sh        drive the page in PAGE_URL
#   run.sh lock   regenerate package-lock.json
set -eu
cd /driver
if [ "${1:-}" = "lock" ]; then
  npm install --package-lock-only --no-audit --no-fund
  exit 0
fi
want="$(sha256sum package.json package-lock.json | sha256sum | cut -d' ' -f1)"
have="$(cat node_modules/.deps-hash 2>/dev/null || true)"
if [ "$want" != "$have" ]; then
  echo "webgl driver: installing dependencies from package-lock.json"
  npm ci --no-audit --no-fund >/dev/null
  echo "$want" > node_modules/.deps-hash
fi
exec node drive.mjs
