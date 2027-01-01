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
# checks that the Dockerfile and release.yml use fixed versions. internal/portal reads the page's reasons.ts.
# When unsure, a path belongs in the set. A job that runs for nothing costs
# minutes; a job skipped by mistake lets a broken change merge.
#
# Used by .github/workflows/{ci,vuln,codeql}.yml. Push, schedule and manual
# runs do not call it: they always run every job.
#
#   printf 'docs/FAQ.md\n' | scripts/ci-changes.sh
set -euo pipefail

go_re='(\.go$|^(tools/)?go\.(mod|sum)$|^\.golangci\.yml$|^\.github/workflows/(ci|vuln|codeql)\.yml$|^scripts/ci-changes\.sh$)'
test_re='(^(internal|cmd|pkg|test|examples|docs)/|^[^/]+\.md$|^Makefile$|^docker-compose\.yml$|^Dockerfile$|^\.github/workflows/(release|guides)\.yml$|^site/audit/package\.json$|^deploy/helm/gamewarden/(ci/)?[a-z-]*values\.yaml$|^deploy/nginx/|^site/src/content/docs/index\.mdx$|^web/portal/src/reasons\.ts$)'

# Text that only these packages read. test/docs fails when a test of another package reads it too.
docs_re='^(docs/|[^/]+\.md$|site/src/content/docs/index\.mdx$)'
docs_packages='./test/docs/... ./internal/docgen/...'

go=false
test=false
packages=$docs_packages
while IFS= read -r path; do
  [ -z "$path" ] && continue
  if [[ $path =~ $go_re ]]; then
    go=true
    test=true
    packages=./...
  elif [[ $path =~ $test_re ]]; then
    test=true
    [[ $path =~ $docs_re ]] || packages=./...
  fi
done

echo "go=$go"
echo "test=$test"
echo "packages=$packages"
