#!/usr/bin/env bash
# Rebuilds the factory-hub box image after go.mod changes, and prints its
# digest for the local box settings. Run from anywhere, as yourself.
#
# The Go modules are downloaded here on the host with your normal git
# login, into a fresh folder outside the repo. Only module files go into
# the image: no git clones (cache/vcs), no git or SSH settings, no token.
# The folder is deleted at the end. The image is never pushed.
set -euo pipefail

repo=$(cd "$(dirname "$0")/../.." && pwd)
tag=${1:-$(date -u +%Y%m%d-%H%M)}
image=localhost/factory-box-hub
gotestsum_version=v1.13.0

work=$(mktemp -d "${TMPDIR:-/tmp}/factory-box-hub.XXXXXX")
trap 'chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"' EXIT
ctx=$work/ctx
mkdir -p "$ctx"

echo "== downloading Go modules into $work/gomod"
# Every module@version in go.sum, from a fresh cache. GOFLAGS is cleared so
# a -mod setting can't change go.sum.
mods=$(awk '{v=$2; sub("/go.mod$","",v); print $1"@"v}' "$repo/go.sum" | sort -u)
(cd "$repo" && GOMODCACHE=$work/gomod GOFLAGS= GOPRIVATE='github.com/aros-utveckling/*' GOTOOLCHAIN=local \
  go mod download $mods)

echo "== building gotestsum $gotestsum_version"
GOBIN=$work/bin GOMODCACHE=$work/toolmod GOFLAGS= CGO_ENABLED=0 go install "gotest.tools/gotestsum@$gotestsum_version"
cp "$work/bin/gotestsum" "$ctx/gotestsum"

echo "== copying module files only"
mkdir -p "$ctx/gomod/cache"
(cd "$work/gomod" && tar --exclude='./cache' -cf - . ) | (cd "$ctx/gomod" && tar -xf -)
(cd "$work/gomod/cache" && tar --exclude='./vcs' --exclude='*.lock' -cf - download) | (cd "$ctx/gomod/cache" && tar -xf -)
chmod -R a+rX,u+w "$ctx/gomod"
cp "$repo/deploy/hub-box/Containerfile" "$ctx/Containerfile"

echo "== searching the build folder for logins and keys"
leaks='ghp_[A-Za-z0-9]{20,}|gho_[A-Za-z0-9]{20,}|ghs_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|x-access-token|sk-ant-[A-Za-z0-9_-]{10,}|https?://[^/@[:space:]"]+:[^/@[:space:]"]+@|BEGIN [A-Z ]*PRIVATE KEY|BEGIN OPENSSH PRIVATE KEY|https?://[A-Za-z0-9_-]{20,}@|\[credential'
if find "$ctx" \( -name '.git' -o -name '.gitconfig' -o -name '.git-credentials' -o -name '.netrc' -o -name 'id_*' -o -name '*.pem' \) -print | grep .; then
  echo "refused: git folders, login or key files in the build folder" >&2; exit 1
fi
if grep -rIlE "$leaks" "$ctx"; then
  echo "refused: the files above look like they hold a login or a key" >&2; exit 1
fi

echo "== building $image:$tag"
podman build --pull=never -t "$image:$tag" "$ctx" >/dev/null

echo "== checking every module of go.sum is in the image, offline"
# A go.sum line with /go.mod needs the .mod file; any other needs the zip.
check=$(awk '{v=$2; f=".zip"; if (v ~ /\/go.mod$/) {sub("/go.mod$","",v); f=".mod"} print $1" "v" "f}' "$repo/go.sum" | sort -u)
podman run --rm -i --network none --user 1000:1000 --entrypoint sh "$image:$tag" -c '
  set -e; missing=0
  while read -r m v f; do
    esc=$(printf %s "$m" | sed "s/[A-Z]/!&/g" | tr "[:upper:]" "[:lower:]")
    [ -s "$GOMODCACHE/cache/download/$esc/@v/$v$f" ] || { echo "missing: $m@$v$f"; missing=1; }
  done
  go version; gotestsum --version; git --version; claude --version
  exit $missing' <<<"$check"

echo "== checking the image history holds no login"
if podman history --no-trunc --format '{{.CreatedBy}}' "$image:$tag" | grep -E "$leaks|GITHUB_TOKEN|GO_MODULES_PAT"; then
  echo "refused: the image history holds a login" >&2; exit 1
fi

digest=$(podman image inspect "$image:$tag" --format '{{.Digest}}')
echo
echo "Built $image:$tag. Keep it local; never push it."
echo "For the box settings: $image@$digest"
