#!/usr/bin/env bash
# Ask the hub, from the server itself, which version runs.
#
#   check-health.sh    -> prints e.g. "ok 0.6.0"
#
# INSTALL: copy to ~/.local/lib/factory-release/.
set -euo pipefail
# The image's build adds a build number ("ok 0.6.1.0"); print only the
# release version ("ok 0.6.1"), so the recipe can compare it.
ssh -o BatchMode=yes -o ConnectTimeout=10 10.13.50.10 curl -fsS --max-time 10 http://127.0.0.1:8430/healthz |
	sed -E 's/^ok ([0-9]+\.[0-9]+\.[0-9]+)\.[0-9]+$/ok \1/'
