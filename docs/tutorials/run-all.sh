#!/usr/bin/env bash
# Runs every tutorial script in order and reports all failures at the end.
#
#   docs/tutorials/run-all.sh            run every NN-*.sh
#   docs/tutorials/run-all.sh --only 03  run only tutorial 03
#   docs/tutorials/run-all.sh --part 1/3 run one of three parts with about the same work, as CI does
#   docs/tutorials/run-all.sh --list     print the scripts instead of running them
#
# Each tutorial script holds the commands of its guide. They run against the compose stack, so
# Docker with Compose v2 is the only requirement. Exit status is nonzero if any script failed.
set -u

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$dir/../.." || exit 2

only=""
part=""
list=""
while [ $# -gt 0 ]; do
  case "$1" in
    --only)
      [ $# -ge 2 ] || { echo "run-all: --only needs a number like 03" >&2; exit 2; }
      only="$2"
      shift 2
      ;;
    --part)
      [[ "${2:-}" =~ ^([1-9])/([1-9])$ ]] && [ "${BASH_REMATCH[1]}" -le "${BASH_REMATCH[2]}" ] || { echo "run-all: --part needs a part like 1/3" >&2; exit 2; }
      part=${BASH_REMATCH[1]} parts=${BASH_REMATCH[2]}
      shift 2
      ;;
    --list)
      list=yes
      shift
      ;;
    -h | --help)
      sed -n '2,11p' "${BASH_SOURCE[0]}"
      exit 0
      ;;
    *)
      echo "run-all: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if [ -n "$only" ] && ! [[ "$only" =~ ^[0-9]{2}$ ]]; then
  echo "run-all: --only takes two digits, for example 03" >&2
  exit 2
fi

scripts=()
for f in "$dir"/[0-9][0-9]-*.sh; do
  [ -e "$f" ] || continue
  n="$(basename "$f")"
  if [ -n "$only" ] && [ "${n:0:2}" != "$only" ]; then
    continue
  fi
  # Tutorials 9, 11 and 18 need a Kubernetes cluster, which most machines and the guides workflow do
  # not have. Run them with `make k8s-tutorial-check` and `make k8s-portal-check` (kind) or `make k8s-docker-desktop-check`.
  if [ -z "$only" ] && { [ "${n:0:2}" = "09" ] || [ "${n:0:2}" = "11" ] || [ "${n:0:2}" = "18" ]; }; then
    echo "run-all: skipping $n (needs a Kubernetes cluster: make k8s-tutorial-check, k8s-docker-desktop-check or k8s-portal-check)"
    continue
  fi
  scripts+=("$f")
done

if [ "${#scripts[@]}" -eq 0 ]; then
  echo "run-all: no tutorial scripts found${only:+ for $only}" >&2
  [ -n "$only" ] && exit 2
  exit 0
fi

# seconds SCRIPT: about how long it takes on a CI runner. A new tutorial counts as a short one.
seconds() {
  case "${1:0:2}" in
    01) echo 75 ;; 02) echo 170 ;; 03) echo 350 ;; 06) echo 110 ;; 07) echo 150 ;; 13 | 19 | 20) echo 45 ;; 17) echo 60 ;; *) echo 20 ;;
  esac
}
# Longest first, each to the part that has the least so far. So every script is in exactly one part.
if [ -n "$part" ]; then
  load=()
  for ((i = 1; i <= parts; i++)); do load[i]=0; done
  mine=()
  while read -r s f; do
    to=1
    for ((i = 2; i <= parts; i++)); do [ "${load[i]}" -lt "${load[to]}" ] && to=$i; done
    load[to]=$((load[to] + s))
    [ "$to" = "$part" ] && mine+=("$f")
  done < <(for f in "${scripts[@]}"; do echo "$(seconds "$(basename "$f")") $f"; done | sort -k1,1nr -k2)
  scripts=()
  while read -r f; do [ -n "$f" ] && scripts+=("$f"); done < <(printf '%s\n' ${mine[@]+"${mine[@]}"} | sort)
fi
if [ -n "$list" ]; then
  for f in ${scripts[@]+"${scripts[@]}"}; do basename "$f"; done
  exit 0
fi

pass=()
fail=()
for f in "${scripts[@]}"; do
  n="$(basename "$f")"
  echo "=== $n"
  if bash "$f"; then
    pass+=("$n")
    echo "=== $n: ok"
  else
    fail+=("$n")
    echo "=== $n: FAILED"
  fi
done

echo
echo "Tutorial scripts: ${#pass[@]} passed, ${#fail[@]} failed"
for n in "${pass[@]}"; do echo "  ok      $n"; done
for n in "${fail[@]}"; do echo "  FAILED  $n"; done
[ "${#fail[@]}" -eq 0 ]
