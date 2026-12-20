# Terminal: when the hub can't do it

Everything else happens in the hub. Run these on the laptop. The Release page shows the matching line when a step failed.

| Case | Command |
|---|---|
| Claude login of the worker expired | `CLAUDE_CONFIG_DIR=/home/emkai/.claude-creekside claude auth login` (never the default login) |
| Worker not running | `systemctl --user restart factory-worker && journalctl --user -u factory-worker -n 50` |
| Worker log | `journalctl --user -u factory-worker -f` |
| New worker broken, put the one before back | `systemctl --user stop factory-worker && factory-swap --restore && systemctl --user start factory-worker` |
| Install a worker version by hand | `~/src/factory-hub/deploy/release/install-worker.sh <version>` |
| Swap state | `factory-swap --status` |
| Hub down after a deploy | `cd ~/src/home-server && FACTORY_HUB_TAG=<previous> ./deploy/factory-hub.sh -y` |
| Go back more than one release | same as above with the older tag, then `install-worker.sh <tag>` |
| Database broken | `cd ~/src/home-server && ./deploy/factory-hub-backup.sh --restore ~/backups/factory-hub/<time> -y` |
| Backup now | `cd ~/src/home-server && ./deploy/factory-hub-backup.sh -y` |
| Keep copies before changing settings (never overwrites: `<file>.<UTC time>`) | `~/src/factory-hub/deploy/release/keep.sh ~/.config/factory-worker/boxes.json ~/.config/factory-worker/env ~/.config/factory-worker/recipes.json` |
| Image not built | `gh run list --repo aros-utveckling/factory-hub --workflow release.yml --branch <version>` |
| gh registry login missing | `gh auth refresh -h github.com -s read:packages` |
| Which version runs | `ssh 10.13.50.10 curl -fsS http://127.0.0.1:8430/healthz` |
| Change recipes, never/ask lists, box images | edit `~/.config/factory-worker/recipes.json` or `boxes.json`, then `systemctl --user restart factory-worker` |
| Update factory-swap | `install-worker.sh <version> --swap` |
| 0.6.0 worker does not start: back to 0.5.1 with the old settings | `systemctl --user stop factory-worker && cd ~/.config && cp factory-worker/boxes.json.bak factory-worker/boxes.json && cp factory-worker/env.bak factory-worker/env && cp systemd/user/factory-worker.service.bak systemd/user/factory-worker.service && systemctl --user daemon-reload && systemctl --user start factory-worker` |
| then the hub back to 0.5.1 | `cd ~/src/home-server && FACTORY_HUB_TAG=0.5.1 ./deploy/factory-hub.sh -y` |

## Stays local, could move later

| Local now | Why | Later |
|---|---|---|
| Claude logins, worker token, gh login | secrets never go to the hub | no |
| recipes, never/ask lists | a taken-over hub must not change them | show them read-only in the hub |
| box images, tools | built with podman on the laptop | a hub button for a `box` task with a local recipe |
| factory-swap | it is the fallback | no |
