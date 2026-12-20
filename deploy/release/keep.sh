#!/usr/bin/env bash
# Keep copies of files or folders before a change, never overwriting one:
# each goes to <path>.<UTC time>. If any such name exists, nothing is
# copied. Prints each copy's name.
#
#   keep.sh <path>...
set -euo pipefail
(( $# > 0 )) || { echo "usage: keep.sh <path>..."; exit 1; }
now="$(date -u +%Y%m%dT%H%M%SZ)"
for p in "$@"; do
  [[ -e "$p" ]] || { echo "$p does not exist; nothing copied"; exit 1; }
  [[ ! -e "$p.$now" ]] || { echo "$p.$now exists; nothing copied, try again"; exit 1; }
done
for p in "$@"; do
  cp -a "$p" "$p.$now"
  echo "$p.$now"
done
