#!/usr/bin/env bash
# Measure the hourly audit prune, and a backlog of old rows, in a throwaway Postgres with little
# memory.
#
#   scripts/audit-volume.sh              # 3 days at 100 calls per second, about 15 GB of disk, 10 to 15 minutes
#   HOURS=12 scripts/audit-volume.sh     # a quick check that the script works
#   HOURS=720 scripts/audit-volume.sh    # 30 days, about 95 GB of disk and an hour or more
#
# Arguments go to test/auditvolume, for example --prunes 5. The report is printed and written to
# audit-volume-results/report.md (git-ignored). Needs Docker and nothing else on the host.
# The run uses its own compose project and deletes its containers and volumes at the end.
set -euo pipefail
cd "$(dirname "$0")/.."

HOURS="${HOURS:-72}"
RATE="${RATE:-100}"
DC=(docker compose -p gamewarden-audit-volume -f docker-compose.yml -f scripts/audit-volume.compose.yml)

# Refuse to fill the disk: about 280 bytes a row, plus room to sort one index and for WAL.
# (Docker Desktop reports its virtual disk, which can be larger than what the host has left.)
need=$((HOURS * RATE * 3600 * 340 / 1000000000 + 5))
"${DC[@]}" build --quiet dev
free=$("${DC[@]}" run --rm --no-deps -T dev df -BG --output=avail / | tail -1 | tr -dc 0-9)
echo "disk: ${free} GB free where Docker keeps volumes, about ${need} GB needed" >&2
if [ "$free" -lt "$need" ]; then
  echo "not enough disk: lower HOURS or RATE" >&2
  exit 1
fi

trap '"${DC[@]}" --profile "*" down -v --remove-orphans >/dev/null 2>&1 || true' EXIT
mkdir -p audit-volume-results
rm -f audit-volume-results/report.md
"${DC[@]}" run --rm -T \
  -e AUDIT_VOLUME_POSTGRES_URL='postgres://gamewarden:gamewarden-dev@postgres:5432/gamewarden?sslmode=disable' \
  dev go run ./test/auditvolume --hours "$HOURS" --rate "$RATE" --out audit-volume-results/report.md "$@"
