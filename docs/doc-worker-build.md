# Worker: build tasks in a box

A `build` run gives Claude a shell and write access, so it runs in a rootless Podman box. Without a working box the worker never asks for `build`.

## Install (worker machine)

| Step | How |
|---|---|
| Podman and passt | `sudo pacman -S podman passt` (rootless; the worker runs as your own user) |
| Image | `deploy/worker-box/Containerfile`: Playwright `v1.66.1-noble` plus `git`, `bubblewrap`, `socat`, Claude Code pinned to one version, uid 1000. Build with `podman build -t localhost/factory-box:<tag> deploy/worker-box`, then `podman images --digests localhost/factory-box`, and put `localhost/factory-box@sha256:<digest>` in the box settings. Digests live only there. |
| Chromium | The box image needs Chromium to render drawings of replies (Playwright's headless shell under `PLAYWRIGHT_BROWSERS_PATH`, or `chromium` on `PATH`). The Playwright image above has it. Without it, drawings fail with "no browser" and Claude answers without them. |
| Image for factory-hub itself | `deploy/hub-box/rebuild.sh` after each go.mod change: Go from go.mod, gotestsum, make, and every module of go.sum, private ones downloaded with your own git login. Go is offline (`GOPROXY=off`, `GOTOOLCHAIN=local`). It holds private code: never push it. It prints the digest. |
| Box token | `CLAUDE_CONFIG_DIR=… claude setup-token`, put it in `FACTORY_WORKER_BOX_TOKEN`. Use a token of its own, not `CLAUDE_CODE_OAUTH_TOKEN`. |
| Box settings | a JSON file named by `FACTORY_WORKER_BOXES`, below |
| Worker | `make build` makes a static `factory-worker`; it is also mounted read-only in each box as box-init |

To remove a box token, see the worker doc.

## Box settings file

```json
{"limits": {"memory": "6g", "cpus": 4, "processes": 1024, "workspace": "2g", "home": "1g", "tmp": "1g", "shm": "1g", "bundle_mb": 50, "save_every": "5m", "test_limit": "10m",
            "test_memory": "4g", "test_cpus": 4, "test_run_limit": "60m"},
 "projects": [{"project_id": 1, "repo": "git@github.com:org/snake.git",
   "image": "localhost/factory-box-snake@sha256:<64 hex>",
   "allow_hosts": ["registry.npmjs.org"], "allow_paths": [], "never_paths": [], "ask_paths": [],
   "tools": [{"name": "node", "check": "node --version"}, {"name": "godot", "check": "godot --version", "capability": "godot"}],
   "notes": "Use \"@playwright/test\": \"1.66.1\" exactly."}]}
```

- Limits shown are the defaults. `save_every` at most 5m, `test_limit` at most 10m.
- `test_memory`, `test_cpus` and `test_run_limit` (at most 6h) are for `test` tasks. A whole snake run took 2.2 GB and 21 s with 4 processors; with 2, its timing tests failed. A build box and a test box can run at once: at start the worker logs `memory` + `test_memory` against the machine's memory, with a WARNING if it is more.
- A project's box applies only when both `project_id` and `repo` match the claim.
- `image` must be fixed by digest.
- `allow_paths`: protected paths the human allows work to change, like `.github/workflows`.
- `never_paths`: files and folders, from the repo root, that no work may change, add, delete, move or replace with a link or submodule. They win over `allow_paths`. `deploy` does not cover `deploy-notes.md`. The old `protect_paths` counts as never.
- `ask_paths`: epic work may change them on the epic branch; the human ticks them at review, or the project's setting approve protected files approves them, always for the exact accepted commit. A fix may not. The never list holds whatever is ticked. Both lists are named in every role prompt. See the release doc.
- `tools`: checked at start; each check's first line goes into Claude's role prompt as the version. A missing tool drops its `capability` from every claim.
- `test_mount` is for the worker's own tests only.

## A run

```mermaid
flowchart LR
  claim --> start[bundle of epic or base branch, plus rescue branch] --> box[Claude in box]
  box --> save[save all work every 5 min and at end]
  save --> checks[committed? protected files? test box passes? on newest epic branch?]
  checks -- no --> box
  checks -- yes --> push[push epic branch, no force] --> report
```

| Step | Rule |
|---|---|
| Start | newest epic branch, else base branch. A rescue branch `factory/t<task>` continues: its commits, its other files uncommitted. |
| Save | box-init commits every file, also uncommitted, on a side index, and the worker force-pushes it to the rescue branch, the only forced push. Protected files are left out of that commit. |
| Take | the box's bundle is copied with a size limit, fetched with hooks off and every object checked, never checked out on the host |
| Checks | uncommitted files, a protected file, a failing test or a rebase conflict go back to Claude (up to 3 corrections). Unanswered comments go back too and are not a correction. |
| Test | the reported test command runs on the committed work in a fresh box: no login, the project's hosts only, 10 minutes |
| End | done or skipped deletes the rescue branch. Failure or a stop keeps it. |
| Feedback images | after a send back, the worker fetches the feedback's images into the run's `in/images/` (folder 0755, files 0644) before the box starts. The box sees them read-only at `/in/images`; it never reaches the hub. Claude gets `--add-dir /in/images` only when one is there; if Read refuses the path, the prompt says to copy the file to `.git/factory-images/` in the workspace (never committed). Never in the repo or the rescue branch; gone with the run folder. An image the hub can't give is named unavailable and the run goes on. |

## A review

- Runs in the same box as a build, at the claim's commit, with the base branch as `refs/remotes/in/r<run>/base`.
- Always a new session and the model `opus`, whatever the worker's model.
- Nothing is pushed: no epic branch, base branch or rescue branch. Only the report and the pictures it names go to the hub.
- Pictures (E16): the answer may hold `screenshots` (`caption`, `size`, `image`, `before`, `new_view`; file names) or `no_screenshots` (the reason). Claude saves plain files directly in `/out`.
- The prompt asks for captioned screenshots of each changed view from the commit under review (phone 390, computer 1280 wide), a before picture from the base branch in a `git worktree` (same size) or `new_view`, or the reason in `no_screenshots`. It names Playwright's Chromium and Firefox (`$PLAYWRIGHT_BROWSERS_PATH`, `--no-sandbox`), the limits, and says to open each picture with Read before copying it to `/out`. It lists the box's tools, hosts and notes, but not the rules on protected files. Only a review may write to `/out` in its sandbox.
- The worker reads only the named files, as untrusted data: no links (`O_NOFOLLOW`), regular, not empty, at most 10 MB, at most 40, names like `a-1.png` (`.png`, `.jpg`, `.jpeg`, `.webp`). A wrong file goes back to Claude, naming it; nothing is uploaded then.
- Each file is uploaded with `POST /runs/{run}/images`; the report holds the image IDs and is saved after all uploads. 400 goes back to Claude. 503 or no connection: tried again for 10 minutes, then the task is given back (an hour ahead), not failed. 404: an older hub; given back. 403 or 409: the run is over, dropped.
- The worker does not decode pictures; the hub decides the kind and whether a before picture is missing.
- **Hub and worker must be updated together.**
- Tests use a stand-in for the box and a fake Claude, so no podman is needed.

## A merge

```mermaid
flowchart LR
  claim --> fetch[fetch base and epic branch]
  fetch --> same{epic tip = accepted commit?}
  same -- no --> fail[failure: nothing merged]
  same -- yes --> prot{protected files?}
  prot -- yes --> fail
  prot -- no --> moved{base moved?}
  moved -- no --> host[merge commit from git objects, on the host]
  moved -- yes --> box[Claude merges in a box, checked as a build]
```

| Rule | How |
|---|---|
| Clean | `commit-tree` with the base and the accepted commit as parents: no checkout, no box, no Claude. Runs also when usage is spent or paused. |
| Moved | Claude runs `git merge --no-ff` in a box on the base branch and lists each conflict. Then the build checks: committed, accepted commit in, no protected file, test in a fresh box, base moved again. |
| Protected | checked on all the merge brings in; `allow_paths` and `never_paths` apply; ask files must match the approved commit (ticked or by the setting) byte for byte; if not, the tested merge goes to the epic branch and the epic back to review |
| Push | to the base branch, never forced; refused means start over |
| No Claude | usage spent, a pause or no working box: given back with the time, and no merge is claimed until then |
| After | the rescue branches of the epic's build tasks go, also of cancelled ones. The epic branch stays. |

## The box

| Part | Setting |
|---|---|
| User | uid 1000 in the box, an unused uid on the host; `--cap-drop all`, `no-new-privileges`, read-only root |
| Disk | tmpfs only: `/work`, `/home/box`, `/tmp`; gone with the box |
| Network | `--network none`. A proxy in the worker, on a Unix socket, allows HTTPS (port 443) to Claude's `api.anthropic.com` and the project's hosts. It refuses the hub, this machine, local and private addresses, and logs each refusal. |
| Login | box-init reads the token on stdin and puts it only in Claude's environment |
| Command sandbox | Claude's commands run in Claude Code's own sandbox, set by `--settings`: required, no way out, `CLAUDE_CODE_OAUTH_TOKEN` denied, only the project's hosts (through the box's proxy). It needs `unmask=/proc/*` for a fresh `/proc`, set only on Claude's box. |
| Sandbox writes | the workspace, `/tmp`, `~/.npm`, `~/.cache`, `~/.config/mozilla` (Firefox); in a review run also `/out`, for its pictures. The rest of the home folder is read-only. |
| Placeholders | the sandbox covers files like `.bashrc`, `.mcp.json` and `.claude/` in the workspace while a command runs. The workspace's `.git/info/exclude` ignores them, so `git add -A` works. |
| Claude | `--tools Bash,Read,Edit,Write,Glob,Grep` allowed without prompts, `--safe-mode`, no tool servers, no repo settings or hooks |
| Logs | `--log-driver none`: podman keeps no copy of what a box prints |
| Leftovers | boxes carry a label per worker folder. The guard removes the box if the worker dies; the next start removes any left. |

## On disk

| Path in `FACTORY_WORKER_DIR` | Holds |
|---|---|
| `b/<run>/` | bundles in and out, the proxy sockets; removed when the run ends |
| `b/<run>-test/` | a `test` run's bundle and proxy socket |
| `repos/<project>-test/` | the test loop's own clone |

## A test run

A second loop claims `kinds: ["test"]` only, beside the work loop and also during a pause. It needs a box that passed the start check.

| Step | Rule |
|---|---|
| Fetch | its own clone, `repos/<project>-test`, so it never waits for the work loop |
| Box | fresh, no Claude or login, the project's hosts only, `test_memory` and `test_cpus`, lower priority |
| Command | the project's test command on the newest base commit, with `CI=1` and `FACTORY_RESULTS` (a folder in `/tmp`), for at most `test_run_limit` |
| Files | box-init sends at most 200 regular `.xml` files, 1 MB each, 8 MB in all; the worker checks again and reads them as JUnit (no entities, UTF-8, 64 deep, 20 000 cases) |
| Result | a case belongs to each `T<n>` that is a whole word in its name. Any failure: fail. Else error or skip: blocked. Else pass. No case: blocked as missing. |
| Logs | failure and error messages, cut to 60 KB, control characters removed. Blocked logs say if time, memory or disk ran out. |
| Give back | repo fetch, base branch or box start failed: given back with a time 15 minutes on (1 hour for a box that failed its start check). The hub holds that task until then; the loop goes on with other projects at once. |
| Stop | the box is removed and the task given back at once |

## A fix

A `fix` runs like a build, on the base branch instead of an epic branch.

| Step | Rule |
|---|---|
| Start | the newest base commit; a rescue branch `factory/t<task>` continues |
| Prompt | the failed tests, their requirements, comments. It explains `FACTORY_RESULTS` and whole-word T numbers, and that a test may not be weakened, skipped or deleted. A test may change only if it disagrees with its requirement, or to make an unreliable test reliable without changing what it checks; it goes in `changed_tests` with the reason. |
| New project command | if the report sets `project_test_command`, it runs first in a test box for up to `test_run_limit`, and must give a result for every covered test |
| Own command | `test_command` runs in a test box with `FACTORY_RESULTS`, for up to `test_limit`. Every covered test must pass and the command must succeed. |
| Push | to the base branch, never forced. If it moved: rebase in the box, test again, at most 3 times. |
| Logs in prompts | triage, fix and test feedback show each distinct log once, with its tests. All logs share 60,000 characters: short ones whole, long ones cut in the middle to equal shares, with a note. |
| Merge report | `with_claude`: false for a merge from git objects, true when Claude merged |

## Who accepts the epic

| Setting | Effect |
|---|---|
| accept finished epics | A reviewed epic with no reason to wait is accepted by the project setting, for exactly the reviewed commit. The merge task is the same as after the human's accept. |
| It waits (Needs you) | a blocking finding is left; not reviewed (failed, skipped, cancelled, no report or commit the hub can confirm); newest commit not reviewed (also after a merge sent it back); ask files and approve protected files off. The epic page lists every reason. |
| Saved tick | applies at once to epics already in review, with the same checks. |
