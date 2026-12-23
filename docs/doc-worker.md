, and the requirements' reference pictures (`r<number>-v<version>-i<n>.<ext>`)# Worker

`factory-worker` claims `release`, `write`, `triage`, `plan`, `split`, `check`, `build`, `fix`, `review` and `merge` tasks from the hub, and `test` tasks in a second loop, runs Claude Code on them and reports back. It only ever calls the hub; nothing calls it.

Up to the hub's pace slack (default 25 points) ahead of the weekly pace it asks for every kind, so planning can go first early in the week. Further ahead, or past a cap, it asks only for `write` and `merge` and tells the hub why and until when. A merge that needs no Claude runs anyway; during a pause the worker asks for one and for its limits every 30 seconds. If the hub's limits change so that a weekly or 5-hour cap no longer holds it back, the pause ends early (within a minute), and a held merge is claimed again. The hub shows this on the Workers page and on the worker's own page. `write`, `triage`, `plan`, `split` and `check` run in the same read-only Claude; only the role, prompt and answer form differ. `build`, `fix` and `review` run in a box, asked for only when a box passed its start check: see the worker build doc, also for `merge` and `test`. The worker also sends its last read usage and, in a pause, the reason and end to the hub with its claims and limit requests.

## Install

| Step | Command |
|---|---|
| Build and install | `deploy/release/install-worker.sh <version> --swap` (from 0.6.0; after that the worker updates itself on each release) |
| Service | copy `deploy/release/factory-worker.service` to `~/.config/systemd/user/`: it starts `factory-swap`, which starts the worker |
| Log Claude in (subscription), in its own folder | `CLAUDE_CONFIG_DIR=$HOME/.claude-worker claude auth login`, or `claude setup-token` and set `CLAUDE_CODE_OAUTH_TOKEN` |
| Create the worker on the hub | Workers page: name, projects. Copy the token shown once. |
| Check | `factory-worker --help` |

The worker refuses to start if:

- `ANTHROPIC_API_KEY` or `ANTHROPIC_AUTH_TOKEN` is set;
- `CLAUDE_CONFIG_DIR` is not an existing folder given as a full path, so the machine's default Claude login is never used;
- `claude auth status` shows no subscription login, or an account other than `FACTORY_WORKER_ACCOUNT`.

If the login reports no email, as with a token, the worker logs that the account could not be checked. Emails are logged with most letters hidden.

## Settings

All from the environment. `FACTORY_WORKER_PACE_AHEAD`, `FACTORY_WORKER_CAP_WEEK` and `FACTORY_WORKER_CAP_5H` are ignored: the hub's worker page sets the limits.

| Variable | Default | Meaning |
|---|---|---|
| `FACTORY_WORKER_HUB_URL` | required | hub address; `https`, or `http` only for localhost |
| `FACTORY_WORKER_TOKEN` | required | the worker's token from the hub |
| `FACTORY_WORKER_DIR` | required | folder for clones and state |
| `FACTORY_WORKER_RUN_LIMIT` | `60m` | longest Claude run; then it fails |
| `FACTORY_WORKER_MODEL` | Claude's default | e.g. `sonnet` |
| `FACTORY_WORKER_CLAUDE` | `claude` | full path to `claude` |
| `CLAUDE_CONFIG_DIR` | required | full path to the folder with the worker's own Claude login |
| `FACTORY_WORKER_ACCOUNT` | none | email of the Claude account the worker must use |
| `CLAUDE_CODE_OAUTH_TOKEN` | none | Claude login token; passed to Claude, never logged |
| `FACTORY_WORKER_BOX_TOKEN` | none | Claude login for boxes only, from `claude setup-token`; never seen by host runs |
| `FACTORY_WORKER_BOXES` | none | full path of the box settings file; without it, no `build` |
| `FACTORY_WORKER_PODMAN` | `podman` | the podman program |
| `FACTORY_WORKER_RECIPES` | none | full path of the release recipes file; without it, no `release` |
| `FACTORY_SWAP_DIR` | set by factory-swap | its folder; without it, no self-update |

Remove the box token at claude.ai, Settings, Claude Code, AND log out of all sessions, then make a new one. Revoking a token alone has been reported as unreliable.

Repo addresses must not hold a password or token: Claude can read `.git/config`. Use SSH keys or a credential helper.

## Start as a service

`~/.config/factory-worker/env` (`chmod 600`):

```sh
FACTORY_WORKER_HUB_URL=https://hub.example.com
FACTORY_WORKER_TOKEN=fh_...
FACTORY_WORKER_DIR=/home/me/.local/share/factory-worker
FACTORY_WORKER_CLAUDE=/home/me/.local/bin/claude
CLAUDE_CONFIG_DIR=/home/me/.claude-worker
FACTORY_WORKER_ACCOUNT=worker@example.com
PATH=/home/me/.local/bin:/usr/bin
```

`~/.config/systemd/user/factory-worker.service`:

```ini
[Unit]
Description=factory-worker
After=network-online.target

[Service]
EnvironmentFile=%h/.config/factory-worker/env
ExecStart=%h/.local/bin/factory-worker
Restart=always
RestartSec=10
KillMode=mixed
TimeoutStopSec=30

[Install]
WantedBy=default.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now factory-worker
loginctl enable-linger "$USER"   # keep running after logout and reboot
```

`KillMode=mixed` lets the worker stop Claude and give its task back itself.

## Read the log

`journalctl --user -u factory-worker -f`

| Line starts with | Means |
|---|---|
| `claude is logged in with …` | login method; the login comes from `CLAUDE_CONFIG_DIR` |
| `claude account matches …` / `could not be checked` | result of the `FACTORY_WORKER_ACCOUNT` check |
| `ignored settings: …; the hub sets the limits …` | an old local limit setting is still set; it has no effect |
| `claimed run N: <kind> task …` | got a task |
| `run N: starting Claude` / `Claude ended` | a Claude run and how it ended |
| `Claude started: model …, tools […], plugins […]` | plugins by source; unless tools are exactly `Glob Grep Read StructuredOutput` (the last returns the answer), with no tool servers, no skills and only `@builtin` plugins, the run is stopped, the task given back and the worker paused 1 hour |
| `usage: 5-hour …` | usage read from that run |
| `run N: report accepted` | done |
| `run N: gave back: …` | task returned to the queue, with when it can work again: usage limit, pause, repo or temporary Claude error, expired login |
| `paused until …` | no new task before then (usage, limit, unknown usage) |
| `pause ended because the hub's limits changed; claiming again` | a cap pause ended early after a limit change |
| `merge tasks are claimed again because the hub's limits changed` | a merge held for the pace or a cap is claimed again |
| `holding back until …: <why>` | asks only for `write` until then: too far ahead of the weekly pace, or past a cap |
| `stopped holding back: <why>` | asks for every kind again |
| `claim failed` / `renewal failed` | hub unreachable; retries |
| `the hub refused this worker's token` | replace `FACTORY_WORKER_TOKEN`; retries each minute |
| `box for project N is ready (…): tool version; …` / `can't be used` / `is missing tool` | the start check of each box |
| `run N: box network: refused <host>` | the box tried a host it may not reach |
| `run N: saved all work to factory/tN` | the rescue branch was updated |
| `run N: merged … as …` / `merge failed: …` | a merge run's end |
| `…; claiming no merge tasks until …` | a merge needed Claude, which can't run now; no merge is claimed until then |
| `run N: gave back: Claude was killed by … from outside the worker` | something other than the worker stopped Claude; tried again later, not a failed attempt |
| `run N: testing …` / `test passed` / `pushed … to <epic branch>` | the worker's own checks of done work |

## On disk

| Path in `FACTORY_WORKER_DIR` | Holds |
|---|---|
| `repos/<project id>/` | the project's clone, reset before each run to the base branch, or for a sent-back split or check to the epic branch. The checkout runs without the user's global git config, hooks, filters, submodules or symbolic links (links become plain files). |
| `state/report.json` | a report not yet taken by the hub, with its kind; sent again after a restart |
| `state/pause.json` | until when no task starts, why, and its cause (`weekly cap` or `5-hour cap` for a cap pause, which a limit change can end early) |
| `state/usage.json` | the last usage read |
| `repos/<project id>/.git/factory-images/run-<run id>/` | the images of a write run, `m<message id>-i<n>.<ext>`, or, in a split or check run, of the send-back feedback (`f<feedback>-i<n>.<ext>`), fetched from the hub (folder mode 0700). Inside `.git`, so Claude can read them but they are not project files and `git status` stays clean. Removed when the run ends, unless its report is still saved; leftovers of a killed worker are removed at the next start. |

## How Claude is confined (read-only kinds)

- Runs with `--restricted --safe-mode --disable-slash-commands --tools Read,Glob,Grep --strict-mcp-config --permission-prompts none` in the clone, and settings that turn off Claude Code's built-in plugins where it allows. Built-in plugins that still load are allowed; a plugin from anywhere else stops the run.
- No shell, no web, no writes; file tools stay inside the clone. Repo hooks, settings and tool servers don't run.
- A split or check run after a send back gets the feedback's images the same way, each listed right under its feedback text ("Image 1 of feedback 2"). Names come from the numbers, never the human's file name.
- **Reference pictures** of requirements (R41): every version in a `write`, `plan`, `split`, `check`, `build` or `review` claim may list `pictures`; an older hub sends none. Host runs (`write`, `plan`, `split`, `check`) fetch them into the run's folder together with the session's or feedback's images, so sweeping, dropping and a correction's refetch cover them too; a `write` run fetches only the versions its prompt shows (approved and draft). Box runs (`build`, `review`) fetch them into `in/images` (readable for all) and get `--add-dir`; the prompt gives the path the box sees. Each picture is listed right under its version (`- Image 1 of R41 version 2: <path> (original name "x")`, then `  Caption: ...`), followed once by a note that they are the human's reference pictures. A prompt without pictures is unchanged. The same image is fetched once per run. A picture that cannot be had is named as unavailable with the reason and the run goes on; after three in a row that the hub or its image folder could not give, the rest are marked unavailable without asking. Never in a branch or in `git status`.
- **Pictures on drafts** (R41): a draft in the answer may carry `pictures`: `[{image, caption}]`, `image` a hub image ID. Left out keeps the requirement's pictures; a list, also empty, is the whole new list. When the session has images or the requirements have pictures, the write prompt lists them under "Images you can use on drafts" (ID, where it is, caption, and whether the human picked it); this section is absent otherwise. The worker checks the form (at most 10, no image twice, a one-line caption of at most 200 characters) and sends a correction; the hub judges whether an image is allowed, and its reason goes back as a correction too.
- Images of a writing session are fetched one at a time and checked for size and SHA-256. One that cannot be had is named in the prompt as unavailable and the run goes on. A correction fetches missing files again.
- A `write` reply may show pictures from the repo (`images`: caption and path). The worker accepts a path only for a plain file inside the clone: no `..` out, no `.git` (any letter case), no link (also a linked folder on the way), no folder or pipe. It opens the file without following links, reads it (10 MB each, 10 per reply, 100 MB in all, caption required) and puts the bytes in the report, which is saved whole. It does not judge the file kind; the hub does, and its reason goes back to Claude as a correction. Reports have a 15 minute limit on the call; other calls 2 minutes.
- An image may be a drawing instead of a path: exactly one of `path`, `html` and `svg`, with optional `width` and `height` (100 to 2000, default 1200 by 800); source at most 200 KB. Only a worker with a working box (the same check as for builds, and `Self` set) offers drawings: its schema has the extra fields and its prompt says drawings are possible. Without one, the schema and prompt do not mention them and a drawing is refused with the reason. All drawings of an answer are rendered in one test-run box (`sh /in/draw/render.sh`), with **no network** (no proxy, no socket), no login and no Claude, never on the host. The sources and the script are in the read-only `in/`; Chromium's screenshot of each comes back base64 in `d<n>.xml` (only `.xml` leaves the box) under the usual result limits (1 MB each, 8 MB in all; about 750 KB as PNG). The worker trusts nothing: strict base64, a whole PNG of a sensible size. A failure (no browser, time ran out, memory, too big, broken result, box won't start) goes to Claude as a correction naming the drawing, which may answer without it. The run folder `b/<run id>-draw` and its refs are always removed. The report holds the PNG bytes and the saved report keeps the repo URL, so a restart sends it without rendering again.
- A reply may offer two or more of its images with a question (`choice`: question and 1-based image numbers). The worker checks it as the hub does (a question, at least two different existing numbers) before sending. In the next write prompt each message with a choice shows its question, the offered image numbers and the outcome: the picked images, none, or not answered yet. The human's comment is in the answering message.
- A `plan` answer may give each epic `images` (diagrams) in the same form: caption plus `path`, or `html`/`svg` with a working box. The same path rules and limits apply (10 per epic, 100 MB in all epics); all drawings of the answer render in one box. A problem names the epic and image ("epic 2, image 1") and goes back to Claude as a correction. The plan prompt itself (not only the role) says diagrams with captions are optional and help for a flow, a structure or a page layout, not for decoration. Tools are unchanged. The saved report holds the PNG bytes, so a restart does not render again.
- Its environment is built from nothing: `HOME`, `PATH`, `LANG`, `TZ`, `CLAUDE_CONFIG_DIR`, and the Claude login token. Never the worker's token.
- If the worker dies, even by `kill -9`, Claude and its children die too.
- Usage is read from an undocumented field of Claude's output. If it or one of its two windows is missing, the worker runs one task, then pauses an hour.
- No network, a server error, overload or an expired login gives the task back; the worker waits 1, 2, 4, 8, then 15 minutes. An expired login needs `claude auth login` on the worker machine.
- A pause that starts after a task is shown once: the next task is given back with the reason and the time.
