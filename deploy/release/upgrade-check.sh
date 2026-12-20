#!/usr/bin/env bash
# RL-19: the previous release of the hub must work on the new database.
#
#   upgrade-check.sh <repo> <previous tag> <new commit>
#
# Takes the newest backup in ~/backups/factory-hub/ (make one first),
# copies it, lets the new version's store code migrate the copy, then
# opens it with the previous version's store code. Nothing here talks to
# the server, homeauth or the network: builds use the module cache only.
#
# INSTALL: copy to ~/.local/lib/factory-release/ (the recipe runs that
# copy, which the factory can't change).
set -euo pipefail
repo="$1" previous="$2" commit="$3"
here="$(cd "$(dirname "$0")" && pwd)"
# Only timed backups (<UTC time>Z), never other folders such as a NAS copy.
backup="$(ls -1d "$HOME"/backups/factory-hub/2[0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z/ 2>/dev/null | sort | tail -1)"
[[ -n "$backup" && -f "$backup/factory-hub.db" ]] || { echo "no backup in ~/backups/factory-hub/; run the backup step first"; exit 1; }
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/data"
cp "$backup/factory-hub.db" "$work/data/"
echo "copy of $backup"

export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly GOPROXY=off GOSUMDB=off GOWORK=off
build() { # build <rev> <out>: upgradecheck from a clean copy of <rev>
  local src="$work/src-$1"
  mkdir -p "$src"
  git -C "$repo" archive "$1" | tar -x -C "$src"
  mkdir -p "$src/deploy/release/upgradecheck"
  cp "$here/upgradecheck/main.go" "$src/deploy/release/upgradecheck/main.go"
  (cd "$src" && go build -o "$2" ./deploy/release/upgradecheck)
}
build "$commit" "$work/new"
build "refs/tags/$previous" "$work/old"
echo "new ($commit):"
"$work/new" "$work/data"
echo "previous ($previous) on the migrated copy:"
"$work/old" "$work/data"
