#!/usr/bin/env bash
# Install factory-worker (and, with --swap, factory-swap) of a release by
# hand, built the same way the worker builds itself (RL-21): from a clean
# copy of the tag, plain go build, static, no network.
#
#   install-worker.sh <version> [--swap]
#
# Stops the worker, keeps the running one as "previous", starts again.
# Nothing is deleted: the old previous and failed workers, and the old
# factory-swap, move to <dir>/kept/<UTC time>-<slot>-<version>. If such a
# name exists, it stops before the worker is stopped.
# Put back the one before:  factory-swap --restore  (then start again).
set -euo pipefail
version="$1"; swap="${2:-}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "version must be X.Y.Z"; exit 1; }
repo="${FACTORY_HUB_REPO:-$HOME/src/factory-hub}"
dir="${FACTORY_SWAP_DIR:-$HOME/.local/lib/factory-worker}"
work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT

git -C "$repo" fetch --quiet --tags origin
commit="$(git -C "$repo" rev-parse --verify "refs/tags/$version^{commit}")"
git -C "$repo" archive "refs/tags/$version" | tar -x -C "$work"
export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly GOPROXY=off GOSUMDB=off GOWORK=off
pkg=github.com/aros-utveckling/factory-hub/internal/version
(cd "$work" && go build -trimpath -ldflags "-X $pkg.Version=$version -X $pkg.Commit=${commit:0:7}" -o "$work/factory-worker" ./cmd/factory-worker)
"$work/factory-worker" --version | grep -q "^factory-worker $version " || { echo "the built worker does not say $version"; exit 1; }
if [[ "$swap" == --swap ]]; then
  (cd "$work" && go build -trimpath -ldflags "-X main.Version=$version" -o "$work/factory-swap" ./cmd/factory-swap)
fi

now="$(date -u +%Y%m%dT%H%M%SZ)"
ver() { "$1" --version 2>/dev/null | awk '{print $2}' | tr -cd '0-9.' || true; }
moves=()
for slot in previous failed; do
  [[ -e "$dir/$slot" ]] || continue
  v="$(ver "$dir/$slot/factory-worker")"
  moves+=("$dir/$slot" "$dir/kept/$now-$slot-${v:-unknown}")
done
if [[ "$swap" == --swap && -e "$HOME/.local/bin/factory-swap" ]]; then
  v="$(ver "$HOME/.local/bin/factory-swap")"
  moves+=("$HOME/.local/bin/factory-swap" "$dir/kept/$now-factory-swap-${v:-unknown}")
fi
for ((i = 1; i < ${#moves[@]}; i += 2)); do
  [[ ! -e "${moves[i]}" ]] || { echo "${moves[i]} exists; nothing changed, try again"; exit 1; }
done

systemctl --user stop factory-worker
mkdir -p "$dir/kept"
for ((i = 0; i < ${#moves[@]}; i += 2)); do
  if [[ "${moves[i]}" == "$HOME/.local/bin/factory-swap" ]]; then
    cp -p "${moves[i]}" "${moves[i+1]}"
  else
    mv "${moves[i]}" "${moves[i+1]}"
  fi
  echo "kept ${moves[i]} as ${moves[i+1]}"
done
rm -rf "$dir/next"
mkdir "$dir/next"
cp "$work/factory-worker" "$dir/next/"
if [[ -d "$dir/current" ]]; then
  mv "$dir/current" "$dir/previous"
elif [[ -x "$HOME/.local/bin/factory-worker" ]]; then
  mkdir "$dir/previous"; cp "$HOME/.local/bin/factory-worker" "$dir/previous/"
fi
mv "$dir/next" "$dir/current"
if [[ "$swap" == --swap ]]; then
  install -m 0755 "$work/factory-swap" "$HOME/.local/bin/factory-swap"
fi
systemctl --user start factory-worker
echo "installed factory-worker $version in $dir/current${swap:+ and factory-swap}"
