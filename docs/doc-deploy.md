# Deploy

The app repo publishes an image. The `home-server` repo runs it on the server
(`10.13.50.10`, Dell XPS, amd64) behind Traefik at `https://factory-hub.kallsaby.se`.

```mermaid
flowchart LR
  tag[git tag 0.1.0] --> ci[CI: test + build] --> ghcr[ghcr.io image]
  ghcr --> script[home-server/deploy/factory-hub.sh] --> srv[server container]
  srv --> traefik[Traefik route]
```

## Release

From 0.6.0 on: the **Tag and deploy** button on the hub's Release page (see the release doc). It tags, backs up, checks the upgrade, deploys and updates the worker. By hand, only when the hub can't (see the terminal doc):

```bash
git tag -a 0.1.0 -m "Release 0.1.0" && git push origin 0.1.0   # semver, no "v"
```

CI needs the repo secret `GO_MODULES_PAT` (reads the private Go modules).
It pushes `ghcr.io/aros-utveckling/factory-hub` as `:0.1.0.N`, `:0.1.0`, `:latest`, for amd64 and arm64.

Migrations only add tables and columns. Migration 0012 adds images and their links to messages. Hub 0.1.0 still runs on a database upgraded to 0.2.0; it ignores epics and planning. Migration 0003 adds build comments, task changes, test commands, skip reasons and try steps. Migration 0005 adds the test worker, daily test days, results from test runs, triage and fix tasks; hub 0.4.0 still runs on it. Migration 0006 adds releases, ask files and worker versions; hub 0.5.1 still runs on it. Each button release checks this with `deploy/release/upgrade-check.sh`.

Release in this order: backup, hub, worker. Going back: worker, then hub. Older workers keep working with the new hub and never get `build`; a new worker needs the new hub.

## Wire into home-server (once per app)

| From `deploy/home-server/` | To `home-server/` |
|---|---|
| `docker-compose.yml` | `factory-hub/docker-compose.yml` |
| `.env.example` | `factory-hub/.env.example` |
| `deploy.sh` | `deploy/factory-hub.sh` (`chmod +x`, needs `deploy/lib.sh`) |
| `backup-now.sh` | `deploy/factory-hub-backup.sh` (`chmod +x`, needs `deploy/lib.sh`) |
| `backup.sh`, `factory-hub-backup.service`, `factory-hub-backup.timer` | `factory-hub/` (the deploy syncs them to the server) |
| `dynamic.toml.snippet` | paste into `traefik/dynamic.toml` |

- Host port `8430`, in compose, toml and `deploy.sh`. Taken: `2283, 5080, 8088, 8095, 8222, 8280/8281, 8290, 8380/8381, 8390/8391, 8400, 8410, 8420, 8480, 9080`.
- Add `factory-hub/data/` to `home-server/.gitignore`.
- The image platform comes from `REMOTE_PLATFORM` in `deploy/lib.sh`.

## Run

```bash
./deploy/factory-hub.sh            # or FACTORY_HUB_TAG=0.1.0 ... -y (wins over factory-hub/.env)
```

`/healthz` answers `ok <version>` (from 0.6.0). Then grant users the `user` role in homeauth's admin console.
Use an mTLS gate only if unauthenticated clients must not reach the app at all.

## Backup

`data/factory-hub.db` runs in WAL mode, and the server has no `sqlite3`. A file copy is safe only while the hub is stopped, so the backup stops it for a few seconds. Workers retry.

| When | Command (from `home-server/`) | Result |
|---|---|---|
| Before every release | `./deploy/factory-hub-backup.sh` | copy in `~/backups/factory-hub/<UTC time>/` on this machine, checked with `PRAGMA integrity_check` |
| Restore | `./deploy/factory-hub-backup.sh --restore ~/backups/factory-hub/<time>` | checks the copy, stops the hub, keeps the old files in `data/before-restore-<time>/`, starts the hub |
| Back to a release | `FACTORY_HUB_TAG=<tag> ./deploy/factory-hub.sh -y` | after a restore, if the newer image must go too |

Nightly, installed 2026-12-18: at 02:30 UTC on the server, `factory-hub-backup.timer` runs `backup.sh` as root. It writes `data/factory-hub.db` to `$NAS_BACKUP_DIR/<date>/` with cmpy's retention (31 daily, 12 monthly, 1 per year). It refuses to run when `$NAS_MOUNT` is not mounted.

- Set in `home-server/factory-hub/.env`: `NAS_MOUNT=/mnt/cmpy-backup`, `NAS_BACKUP_DIR=/mnt/cmpy-backup/factory-hub` (a folder on cmpy's share; cmpy's retention ignores it).
- Check a copy here: `scp 10.13.50.10:/mnt/cmpy-backup/factory-hub/<date>/factory-hub.db /tmp/ && sqlite3 /tmp/factory-hub.db 'PRAGMA integrity_check;'` must print `ok`.

| Step | Command |
|---|---|
| Install (done once; again only if the unit files change) | `ssh 10.13.50.10 'sed "s\|%h\|$HOME\|g" home-server/factory-hub/factory-hub-backup.service \| sudo tee /etc/systemd/system/factory-hub-backup.service >/dev/null && sudo cp home-server/factory-hub/factory-hub-backup.timer /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now factory-hub-backup.timer'` |
| Run now | `ssh 10.13.50.10 'sudo systemctl start factory-hub-backup.service'` |
| Log | `ssh 10.13.50.10 'journalctl -u factory-hub-backup.service -n 30'` |

## Images on the NAS

Default: no setup. Images go to `data/images/` (`/data/images`), which the hub makes. To keep them on the NAS, do these steps once on the server:

| Step | What |
|---|---|
| 1 Mount | Mount the share on the host in a subfolder of a local folder, e.g. `/srv/factory-hub-images/nas`. Use network share options that do not block for ever (NFS `soft,timeo,retrans`; CIFS `soft`) and mount at boot (`fstab` with `_netdev,nofail`). |
| 2 Rights | The container runs as root, so the share must let root write (no root squash; for CIFS `uid=0` and open `file_mode`/`dir_mode`). |
| 3 Folder and marker | Only while the NAS is mounted: `mkdir /srv/factory-hub-images/nas/factory-hub && touch /srv/factory-hub-images/nas/factory-hub/.factory-hub-images` |
| 4 Copy | If `data/images/` has images, copy them into the new folder first (the database holds only relative names). |
| 5 Variables | In `factory-hub/.env`: `FACTORY_HUB_IMAGE_MOUNT=/srv/factory-hub-images`, `FACTORY_HUB_IMAGE_DIR=/images/nas/factory-hub`. Then `./deploy/factory-hub.sh`. |
| 6 Check | Attach an image in a session; it appears in the NAS folder. Unmount and mount the NAS: no hub restart is needed. |

- The parent folder is bound with `rslave`, so a NAS that goes away and comes back works without restarting the hub.
- A folder without the marker `.factory-hub-images` counts as unavailable: nothing is written there, the pages still work, and the images show as unavailable.
- All images go there: session messages, worker replies, epic diagrams and send-back feedback. They stay after restarts and after the session or epic is finished. Nothing deletes images, and no page offers to.
- The nightly backup covers only the database. Back up the image folder on the NAS itself, and keep it out of the dated backup folders (`$NAS_BACKUP_DIR/<date>/`), where the retention would delete it.
- Traefik can cut a slow upload before the hub does: the entry point's `respondingTimeouts.readTimeout` must be at least `10m`. It is static Traefik config in the `home-server` repo; check and set it there.
