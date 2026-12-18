#!/usr/bin/env bash
# Copy factory-hub's SQLite database from the server to THIS machine, or
# put such a copy back.
#
# The database runs in WAL mode and the server has no sqlite3, so a file
# copy is only safe while the hub is stopped. This script stops the hub
# for the few seconds the copy takes (workers retry), starts it again
# whatever happens, then checks the copy here with PRAGMA integrity_check.
#
#   ./deploy/factory-hub-backup.sh [-y]                 # -> ~/backups/factory-hub/<UTC time>/
#   ./deploy/factory-hub-backup.sh --restore <dir> [-y] # put <dir>/factory-hub.db back
#
# Restore keeps the server's current files in data/before-restore-<time>/.
# It does not change the image: to go back to a release, run
# FACTORY_HUB_TAG=<tag> ./deploy/factory-hub.sh -y after it.
#
# INSTALL: this file belongs in the home-server repo at
# deploy/factory-hub-backup.sh (it sources deploy/lib.sh).
source "$(dirname "$0")/lib.sh"
parse_flags "$@"
SVC=factory-hub
DATA="$REMOTE_DIR/$SVC/data"
DB=factory-hub.db
NOW="$(date -u +%Y%m%dT%H%M%SZ)"

RESTORE="" prev=""
for a in "$@"; do [[ "$prev" == --restore ]] && RESTORE="$a"; prev="$a"; done
[[ "$prev" == --restore ]] && die "--restore needs a folder"

command -v sqlite3 >/dev/null || die "sqlite3 is needed on this machine to check the copy"

# check <file> — PRAGMA integrity_check must answer exactly "ok".
check() {
  local res
  res="$(sqlite3 "$1" 'PRAGMA integrity_check;' 2>&1)" || die "sqlite3 could not read $1: $res"
  [[ "$res" == ok ]] || die "integrity_check of $1 failed: $res"
  info "integrity_check: ok; schema version $(sqlite3 "$1" 'SELECT max(version) FROM schema_version;'), $(du -h "$1" | cut -f1)"
}

# The hub is started again on any exit after it was stopped.
stopped=0
start_hub() {
  [[ "$stopped" == 1 ]] || return 0
  stopped=0
  log "Starting factory-hub"
  dcompose "$SVC" start
}
trap start_hub EXIT
stop_hub() {
  log "Stopping factory-hub"
  stopped=1
  dcompose "$SVC" stop
}

preflight

if [[ -n "$RESTORE" ]]; then
  [[ -f "$RESTORE/$DB" ]] || die "No $DB in $RESTORE"
  log "Checking $RESTORE/$DB before it goes back"
  check "$RESTORE/$DB"
  confirm "Replace the live factory-hub database on $REMOTE_HOST with $RESTORE/$DB?"
  stop_hub
  log "Moving the current files to data/before-restore-$NOW/"
  rsh "sudo sh -c 'cd \"$DATA\" && mkdir before-restore-$NOW && for f in $DB $DB-wal $DB-shm; do [ -e \"\$f\" ] && mv \"\$f\" before-restore-$NOW/; done; true'"
  log "Copying $RESTORE/$DB to $REMOTE_HOST"
  tar -C "$RESTORE" -cf - "$DB" | rsh "sudo tar -xf - -C '$DATA'" \
    || die "The copy failed; the old files are in $REMOTE_HOST:$DATA/before-restore-$NOW/. Move them back before starting the hub."
  start_hub
else
  rsh "sudo test -f '$DATA/$DB'" || die "No database at $REMOTE_HOST:$DATA/$DB"
  DEST="${FACTORY_HUB_BACKUP_DIR:-$HOME/backups/factory-hub}/$NOW"
  confirm "Stop factory-hub on $REMOTE_HOST for a few seconds to copy its database to $DEST?"
  mkdir -p "$DEST"
  stop_hub
  log "Copying the database to $DEST"
  # Stopped cleanly, the hub has folded its WAL file into the database;
  # a WAL file left over is copied with it. The -shm file is never needed.
  rsh "sudo sh -c 'cd \"$DATA\" && tar -cf - $DB \$(ls $DB-wal 2>/dev/null)'" | tar -xf - -C "$DEST" \
    || die "The copy failed; factory-hub is started again and nothing changed on the server"
  start_hub
  log "Checking the copy"
  check "$DEST/$DB"
  info "Backup: $DEST"
fi

log "Verifying"
rsh "sleep 3; curl -s -o /dev/null -w '    factory-hub HTTP %{http_code}\n' http://127.0.0.1:8430/healthz || echo '    not reachable yet — check logs'"
