#!/usr/bin/env bash
# Wait until GitHub has built and pushed the hub image for a tag.
#
#   wait-image.sh <version>
#
# Uses the same gh login as the deploy step (no new login). The image is
# private and the server has no registry login, so it can't be asked
# from there. The recipe step's retry_for sets how long to wait: this
# script checks once and fails if the image is not there yet.
#
# INSTALL: copy to ~/.local/lib/factory-release/.
set -euo pipefail
version="$1"
image=ghcr.io/aros-utveckling/factory-hub
user="$(gh api user --jq .login)"
gh auth token | docker login ghcr.io -u "$user" --password-stdin >/dev/null 2>&1 \
  || { echo "docker login ghcr.io failed: run gh auth refresh -h github.com -s read:packages"; exit 1; }
if docker manifest inspect "$image:$version" >/dev/null 2>&1; then
  echo "image $image:$version is there"
  exit 0
fi
run="$(gh run list --repo aros-utveckling/factory-hub --workflow release.yml --branch "$version" --limit 1 --json status,conclusion --jq '.[0] | "\(.status) \(.conclusion)"' 2>/dev/null || true)"
[[ "$run" == "null null" ]] && run=""
echo "image $image:$version is not there yet (build: ${run:-not started})"
case "$run" in
  "completed failure"*|"completed cancelled"*) echo "the image build failed: see the Actions page"; exit 2 ;;
esac
exit 1
