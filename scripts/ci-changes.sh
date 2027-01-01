#!/usr/bin/env bash
# Decides which CI jobs a pull request needs, from the paths it changes.
#
# Reads changed paths (one per line) on stdin and prints GitHub step outputs:
#   go=true|false    Go code or modules changed: lint, govulncheck, CodeQL
#   test=true|false  anything the Go tests read changed: test
#   packages=...     what test runs: only the packages that read the docs when nothing else changed
#
# The test set is wider than the Go set on purpose: test/docs and other tests
# read docs/, README.md, the site's index.mdx and the example manifests, and
# the guide link checks follow links to the root Markdown files. One test compares
# the Playwright image in docker-compose.yml with site/audit/package.json,
# deploy/golive reads the chart's values files, one reads the nginx configuration, and one
# checks that the Dockerfile and release.yml use fixed versions. internal/portal reads the page's reasons.ts
# and the table of limits that the page's tests share.
# When unsure, a path belongs in the set. A job that runs for nothing costs
# minutes; a job skipped by mistake lets a broken change merge.
#
# Used by .github/workflows/{ci,vuln,codeql}.yml. Push, schedule and manual
# runs do not call it: they always run every job.
#
#   printf 'docs/FAQ.md\n' | scripts/ci-changes.sh
set -euo pipefail

go_re='(\.go$|(^|/)go\.(mod|sum|work|work\.sum)$|^\.golangci\.yml$|^\.github/workflows/(ci|vuln|codeql)\.yml$|^scripts/ci-changes\.sh$)'
test_re='(^(internal|cmd|pkg|test|examples|docs)/|^[^/]+\.md$|^Makefile$|^docker-compose\.yml$|^Dockerfile$|^\.github/workflows/(release|guides)\.yml$|^site/audit/package\.json$|^deploy/helm/gamewarden/(ci/)?[a-z-]*values\.yaml$|^deploy/nginx/|^site/src/content/docs/index\.mdx$|^web/portal/(src/reasons\.ts|test/(caps-at|full-tool)\.json)$)'

# Text that only these packages read. test/docs fails when a test of another package reads it too.
docs_re='^(docs/|[^/]+\.md$|site/src/content/docs/index\.mdx$)'
docs_packages='./test/docs/... ./internal/docgen/...'

go=false
test=false
packages=$docs_packages
paths=0
while IFS= read -r path || [ -n "$path" ]; do
  [ -z "$path" ] && continue
  paths=$((paths + 1))
  # A name in quotes is one that git could not print as it is. Its rule is not known, so everything runs.
  if [[ $path =~ $go_re || $path == \"* ]]; then
    go=true
    test=true
    packages=./...
  elif [[ $path =~ $test_re ]]; then
    test=true
    [[ $path =~ $docs_re ]] || packages=./...
  fi
done

# No path at all, or as many as GitHub tells at most: what changed is not known, so everything runs.
if [ "$paths" = 0 ] || [ "$paths" -ge 3000 ]; then
  go=true test=true packages=./...
fi

echo "go=$go"
echo "test=$test"
echo "packages=$packages"
