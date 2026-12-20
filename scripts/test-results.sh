#!/bin/sh
# Runs every Go test in [dir] (default: the repo root) and writes JUnit XML,
# with the whole-suite case T10, to $FACTORY_RESULTS. Needs no network.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
dir=${1:-$root}
dir=$(cd "$dir" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(cd "$root" && go build -o "$tmp/test-results" ./cmd/test-results)
cd "$dir"
code=0
"$tmp/test-results" || code=$?
exit "$code"
