# Release from the hub

The human presses **Tag and deploy** on a project's Release page, or, with tag and deploy ticked, the project's setting starts it (below). The hub makes a `release` task for that commit and version. A worker with a local recipe for the project runs it: no Claude, so it works when usage is spent.

```mermaid
flowchart LR
  page[Release page] --> task[release task] --> wk[worker with recipe]
  wk --> checks[version, tag new, commit on base] --> steps[recipe steps]
  steps -- check fails after deploy --> back[rollback steps]
  steps -- good --> upd[worker updates itself]
```

## What the hub sends and keeps

| Hub sends | Worker decides |
|---|---|
| project, commit, version, going back or not | everything else: programs, folders, logins, the tag |

- The page shows what was merged since the last release, the newest test run, and a suggested version. Failing or old tests give a warning, never a stop.
- One open release per project. A failed release is never retried by itself.
- Each release shows who started it, the human or the project setting, and when.
- **Go back** deploys the release that ran before, with no new tag. Only once in a row; going further back needs the terminal.
- Steps, logs, result and the rescue command are kept per release. A worker that stops mid-release reports at its next start.

## Automatic release

With tag and deploy ticked, the hub makes the same `release` task by itself, with the suggested version, when all hold:

- a test run on the newest commit has no failed or blocked test and one passed test, and an epic or fix was merged since the last release;
- no release is unfinished, and there is a last release (the first is always yours);
- no merge or fix of the project is unfinished (waiting, ready, running or failed; done, cancelled and skipped are finished). A failing one holds automatic release back until it is done or cancelled;
- the commit never had a release task before (a cancelled one counts).

The newest commit is the last merge or fix; a test run on an older or unconfirmed commit never counts. Checked when a test run, release, merge or fix report ends, when a ready release is cancelled and when the tick is saved.

- **Stopped** after a failed release or a go back, also after a restart or unticking and ticking. A successful release you start with the button ends it.
- No extra test runs start: the daily run or yours tests a merge first.
- A test of an approved requirement that is not built yet is blocked, and blocks the release.
- The page says why nothing starts.

## Recipes (local only)

File: `FACTORY_WORKER_RECIPES`, e.g. `~/.config/factory-worker/recipes.json`. Example for factory-hub: `deploy/release/recipes.example.json`.

| Field | Meaning |
|---|---|
| `project_id`, `repo` | must both match the claim |
| `dir`, `pass_env` | where steps run; the only env they get (secrets refused) |
| `running` | asks which version runs now (hub: `check-health.sh`, which drops the image's build number); its one version is `{previous}`, which needs a tag, and the release commit must contain it; else nothing runs |
| `steps`, `rollback` | programs with fixed args; fill-ins `{version}` `{commit}` `{previous}` `{repo}` |
| step `deploy` | from here on a failure runs `rollback` |
| step `after_tag` | the tag is made just before the first `after_tag` or `deploy` step |
| step `expect`, `retry_for`, `timeout`, `rescue` | output must hold the text (a version only whole: `0.6.1` ≠ `0.6.10`); retry until; limit; command shown to the human |
| step `stop_on_exit` | exit codes that end the retries at once (`wait-image.sh` exits 2 when the build failed) |
| `update_worker`, `go` | build and swap the worker to the same version after a good release |

Snake gets a release by adding a recipe entry: no code change.

## factory-hub steps

| # | Step | Tag? |
|---|---|---|
| 1 | back up the database to `~/backups/factory-hub/` | no tag yet |
| 2 | upgrade check: the running version opens the migrated copy | no tag yet |
| 3 | tag, push, wait for the ghcr image (same gh login as the deploy) | tag |
| 4 | deploy the hub (`FACTORY_HUB_TAG={version}`) | |
| 5 | `/healthz` from the server must say `ok {version}` | |
| 6 | worker updates itself | |

Going back: the worker goes back first, then the hub. Never to an older worker: if it runs the target already, only the hub goes back; if factory-swap keeps exactly the target, that comes back; otherwise nothing changes and the page shows the `install-worker.sh` command.

## Worker update (factory-swap)

```mermaid
flowchart LR
  old[old worker] -- build from tag, exit 75 --> swap[factory-swap]
  swap --> new[new worker] -- reached hub + boxes ready --> ok[keep]
  new -- not good in 5 min --> put[put old back]
```

- Build: clean copy of the tag, `go build`, `CGO_ENABLED=0 GOTOOLCHAIN=local -mod=readonly`, no network.
- Refused, with the files named, when a `never` file changed since the running version, or the worker was built without a version.
- Folder `~/.local/lib/factory-worker/`: `current/`, `previous/`, `failed/`, `result.json`. A replaced `previous/` or `failed/` is never deleted: it moves to `kept/<UTC time>-<slot>-<version>`; if that name exists, nothing changes.
- factory-swap and the recipes are never changed by the factory.

## Never and ask lists

Box settings: `never_paths`, `ask_paths` (old `protect_paths` counts as never).

| List | Epic work | Fix | Merge |
|---|---|---|---|
| never | refused | refused | refused |
| ask | allowed on the epic branch, shown first on the review page (after the `review` task) | refused; it may ask for planning | only with approval for exactly the accepted commit (the human's tick, or the project's approve protected files setting), checked again by the worker. If main changed the same file, the tested merge goes to the epic branch and the epic goes straight back to the human's review, with no new `review` task: only the human accepts it again |

**Plainly:** the never files in `internal/worker` are protected only as files. Other worker code that an ask change brings in runs in the same program and can get around them. The real protection is a human reading the ask diff. With approve protected files on, nobody needs to read it before the merge: the setting approves it, and the human only sees the diff on the page.

## If the hub is taken over

| It could | It could not |
|---|---|
| start a release of any version on any base-branch commit, or a go back; turning on tag and deploy can start releases by itself | run any program not in the recipe, or change args beyond the fill-ins |
| make the worker deploy code that is on the base branch | tag a commit not on the base branch, move or delete tags |
| approve ask files (with the human's session, or by turning on the setting) | update the worker past a changed never file |
| hand out normal Claude tasks | read the worker's tokens or env files |

Base-branch code got there by a reviewed merge, so the worst case is deploying an older or not-yet-wanted reviewed version.

## Testing without the live system

| What | How |
|---|---|
| failed deploy, rollback, kill mid-step, go back once | worker tests with fake step scripts (`release_test.go`) |
| worker update, failed update, never file changed | worker tests build a stub worker from a tag (`selfupdate_test.go`) |
| swap put back, trial fails, wrong version | factory-swap tests with fake workers |
| old hub on new database | `upgrade-check.sh` on a scratch database |
