#!/usr/bin/env bash
# Ask the hub, from the server itself, which version runs.
#
#   check-health.sh    -> prints e.g. "ok 0.6.0"
#
# INSTALL: copy to ~/.local/lib/factory-release/.
set -euo pipefail
exec ssh -o BatchMode=yes -o ConnectTimeout=10 10.13.50.10 curl -fsS --max-time 10 http://127.0.0.1:8430/healthz
