#!/usr/bin/env bash
# factory-hub nightly backup to the NAS, with cmpy's rolling retention:
#   - Keep every backup for the trailing 31 days
#   - Keep one backup per month for the trailing 12 months
#   - Keep one backup per year (the oldest surviving one) indefinitely
#
# Runs on the server as root, from factory-hub-backup.timer (systemd).
# Reads NAS_MOUNT and NAS_BACKUP_DIR from the environment (EnvironmentFile
# in the .service unit points at factory-hub/.env).
#
# The database runs in WAL mode and the server has no sqlite3, so the hub
# is stopped for the copy (a few seconds; workers retry) and started again
# whatever happens. To check a copy, fetch it and run
# sqlite3 <copy> 'PRAGMA integrity_check;' on a machine that has sqlite3.
#
# Manual run: sudo systemctl start factory-hub-backup.service
#
# INSTALL: this file belongs in the home-server repo at factory-hub/backup.sh.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_DIR="$SCRIPT_DIR/data"
DB=factory-hub.db
BACKUP_ROOT="${NAS_BACKUP_DIR:-/mnt/factory-hub-backup}"
MOUNT="${NAS_MOUNT:-$BACKUP_ROOT}"
TODAY="$(date +%Y-%m-%d)"
DEST="$BACKUP_ROOT/$TODAY"

log()  { echo "==> $*"; }
die()  { echo "xx  $*" >&2; exit 1; }

# --- preflight ---
mountpoint -q "$MOUNT" \
  || die "NAS not mounted at $MOUNT. Check your /etc/fstab."
[[ -f "$DATA_DIR/$DB" ]] \
  || die "factory-hub database not found: $DATA_DIR/$DB"

mkdir -p "$DEST"

# --- backup ---
cd "$SCRIPT_DIR"
stopped=0
start_hub() { [[ "$stopped" == 1 ]] || return 0; stopped=0; log "Starting factory-hub"; docker compose start; }
trap start_hub EXIT

log "Stopping factory-hub for the copy"
stopped=1
docker compose stop
log "Writing backup to $DEST"
# A clean stop folds the WAL file into the database; one left over goes
# with it. -shm is never needed. Remove an earlier copy from today first.
rm -f "$DEST/$DB" "$DEST/$DB-wal"
cp -p "$DATA_DIR/$DB" "$DEST/"
[[ -f "$DATA_DIR/$DB-wal" ]] && cp -p "$DATA_DIR/$DB-wal" "$DEST/"
start_hub
echo "    $(du -sh "$DEST" | cut -f1) written"

# --- retention ---
log "Applying retention (31 daily + 12 monthly + 1 per year)"

# Day 31 days ago; backups at or after this are kept as-is.
cutoff_day="$(date -d "-31 days" +%Y-%m-%d)"
# Month 12 months ago as YYYY-MM; backups older than the daily window but
# at or after this collapse to one per month.
cutoff_ym="$(date -d "$(date +%Y-%m-01) -12 months" +%Y-%m)"

while IFS= read -r backup; do
    name="$(basename "$backup")"  # YYYY-MM-DD
    ym="${name:0:7}"              # YYYY-MM
    year="${name:0:4}"            # YYYY

    # Within the 31-day window — keep unconditionally.
    [[ "$name" > "$cutoff_day" || "$name" == "$cutoff_day" ]] && continue

    if [[ "$ym" > "$cutoff_ym" || "$ym" == "$cutoff_ym" ]]; then
        # Within the 12-month window: keep only the earliest surviving
        # backup for this month. (pipefail off locally: head closing the
        # pipe early would otherwise SIGPIPE find and abort the run.)
        earliest="$(set +o pipefail; find "$BACKUP_ROOT" -maxdepth 1 -type d \
                      -name "$ym-[0-9][0-9]" \
                    | sort | head -1 | xargs -r basename)"

        if [[ "$name" == "$earliest" ]]; then
            echo "    keep (monthly rep): $name"
        else
            echo "    remove: $name"
            rm -rf "$backup"
        fi
        continue
    fi

    # Outside the 12-month window: keep only the earliest surviving backup for this year.
    earliest="$(set +o pipefail; find "$BACKUP_ROOT" -maxdepth 1 -type d \
                  -name "$year-[0-9][0-9]-[0-9][0-9]" \
                | sort | head -1 | xargs -r basename)"

    if [[ "$name" == "$earliest" ]]; then
        echo "    keep (yearly rep): $name"
        continue
    fi

    echo "    remove: $name"
    rm -rf "$backup"
done < <(find "$BACKUP_ROOT" -maxdepth 1 -type d \
           -name '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]' | sort)

log "Done"
