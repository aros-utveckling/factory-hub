#!/usr/bin/env bash
# Deploy factory-hub: pull the private ghcr.io/aros-utveckling/factory-hub
# image on THIS machine (using the local gh/docker login), relay it to the
# server as a plain image tar, sync config, start the container, and push
# the updated Traefik dynamic config (the factory-hub.factory-hub.kallsaby.se route).
#
# No GitHub or registry credentials ever touch the server — same principle
# as every other service here. Run from this machine:  ./deploy/factory-hub.sh [-y]
#
# Pin a version: FACTORY_HUB_TAG=0.1.0 ./deploy/factory-hub.sh -y  (default: latest release)
#
# INSTALL: this file belongs in the home-server repo at deploy/factory-hub.sh
# (it sources deploy/lib.sh). The factory-hub/ dir (docker-compose.yml,
# .env.example) belongs at home-server/factory-hub/. See docs/doc-deploy.md
# in the factory-hub repo.
source "$(dirname "$0")/lib.sh"
parse_flags "$@"
SVC=factory-hub
GH_REPO=aros-utveckling/factory-hub
IMAGE=ghcr.io/aros-utveckling/factory-hub

# --- local preflight ---
log "Checking local gh + docker"
command -v gh >/dev/null || die "gh (GitHub CLI) is required on this machine — https://cli.github.com"
command -v docker >/dev/null || die "docker is required on this machine"
gh auth status >/dev/null 2>&1 || die "Not logged in to gh. Run: gh auth login"

preflight
ensure_env "$SVC"

# Load service vars (the optional FACTORY_HUB_TAG override) from the local .env.
set -a; source "$REPO_ROOT/$SVC/.env"; set +a

# --- resolve version ---
TAG="${FACTORY_HUB_TAG:-}"
if [[ -z "$TAG" ]]; then
  log "Resolving latest release of $GH_REPO"
  TAG="$(gh release view --repo "$GH_REPO" --json tagName --jq .tagName)" \
    || die "Could not resolve the latest release — check gh auth and repo access"
fi
info "Deploying $IMAGE:$TAG"

# --- pull + relay image (this machine only) ---
log "Logging in to ghcr.io as $(gh api user --jq .login 2>/dev/null || echo '<gh user>')"
gh auth token | docker login ghcr.io -u "$(gh api user --jq .login)" --password-stdin \
  || die "docker login ghcr.io failed. Your gh token may lack registry scope — try:
    gh auth refresh -h github.com -s read:packages"

log "Pulling $IMAGE:$TAG (linux/arm64)"
docker pull --platform linux/arm64 "$IMAGE:$TAG"
docker tag "$IMAGE:$TAG" factory-hub:local

log "Relaying image to $REMOTE_HOST (no registry credentials touch the server)"
docker save factory-hub:local | gzip | rsh 'gunzip | sudo docker load'

# --- deploy ---
# data/ (the SQLite DB) lives only on the server — exclude it from the sync.
sync_service "$SVC" data

log "Starting factory-hub"
dcompose "$SVC" up -d

log "Pushing updated Traefik dynamic config (adds the factory-hub.factory-hub.kallsaby.se route)"
sync_service traefik acme.json mtls-ca.pem
ensure_mtls_ca_placeholder
if [[ "$SYNC_CHANGED" == 1 ]]; then
  # rsync renames files on write, which doesn't reliably trigger Traefik's
  # inotify watcher — restart to guarantee the new config is loaded.
  log "Traefik config changed — restarting to pick it up"
  dcompose traefik restart
else
  info "Traefik config unchanged — skipping restart"
fi

# --- verify ---
log "Verifying"
rsh "sleep 4; curl -s -o /dev/null -w '    factory-hub HTTP %{http_code}\n' http://127.0.0.1:8400/healthz || echo '    not reachable yet — check logs'"
dcompose "$SVC" logs --tail=20
log "Done. Live at https://factory-hub.factory-hub.kallsaby.se (tag $TAG)"
info "Access needs factory-hub's own 'user' role, which homeauth now owns —"
info "grant it from homeauth's own admin console (https://auth.factory-hub.kallsaby.se),"
info "not from anything in the factory-hub repo."
