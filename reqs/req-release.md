# Release, deploy and worker update

## Scope

- In: the Release page, `release` tasks, recipes, going back, the worker's update of itself, and `factory-swap`.
- In: protected files the human may approve (`never` and `ask` lists). They extend WK-43 in `req-worker-build.md`.
- Shared terms are in `req-task-queue.md` and `req-worker.md`. Numbers here are RL-n.

## Terms

| Term | Meaning |
|---|---|
| Release | One version of a project, made from one base branch commit and named by a new git tag. |
| Recipe | A project's release steps, kept only in the worker's local settings. |
| Step | One named program with arguments in a recipe. |
| Going back | Deploying the release before the one that runs, without a new tag. |
| Swap program | `factory-swap`: a small program that starts the worker and puts the old worker back if a new one fails. |
| `never` list | Paths, per project in the local settings, that work must never change, whatever is ticked. |
| `ask` list | Paths, per project in the local settings, that epic work may change only with approval: the human's tick or the project's setting approve protected files. |

## Rules

### Release page

- RL-1: Each project must have a Release page. It shows the merged epics and done fixes since the last release, the newest commit the hub knows on the base branch, the newest test run on that commit, a suggested next version and one button, "Tag and deploy". The newest commit is the last merge or fix that reached the base branch; a test run on a commit that is older, or that the hub cannot confirm as newer, must never count as the newest. With tag and deploy ticked (TQ-39), the page must say why no automatic release starts, and that the step starts no extra test run.
- RL-2: The suggested version must be the last release with its patch number raised, or its minor number raised when an epic was merged since. Without a last release the human must type it, so the first release is always the human's.
- RL-3: Only the human must be able to press the button. It must warn, but not stop the human, when the newest test run failed or ran on an older commit. With tag and deploy ticked (TQ-39), the project's setting must also start a release with the suggested version, only when all hold: no release is unfinished; no `merge` or `fix` task of the project is unfinished, that is in any state other than done, cancelled or skipped (a merge or fix that keeps failing therefore holds automatic release until it is done or cancelled, and the page must say so); there is a last release; automatic release is not stopped; an epic or fix has been merged since the last release; the newest test run is on the newest commit, has no failed or blocked test and has at least one passed test; and that commit has had no new-release task before (also not a cancelled one, so cancelling does not start it again; the button still works). Automatic release must stop after a failed release or after going back, and stay stopped, also after a restart and when the step is unticked and ticked, until the human makes a later successful release with the button. The conditions must be checked when a test run, release, merge or fix report ends, when a ready release is cancelled, and when the ticks are saved; the same event must never make two releases. Going back is always the human's.
- RL-4: The button, or the project's setting (RL-3), must create one `release` task for exactly that commit and version. It is the same task, recipe and worker checks either way. At most one `release` task per project may be unfinished.

### The release task

- RL-5: A `release` task must use no Claude. It must run also when usage is spent, in a pause and while holding back.
- RL-6: A `release` task must use the worker's work slot and come first in the claim order. A worker allocated to an open writing session must also get it, when it holds no run.
- RL-7: Only a worker with a local recipe for the task's project must be able to claim it. The claim must name the projects the worker has recipes for.
- RL-8: The hub must send only the project, the commit, the version, and whether it is going back. Nothing else from the hub may reach a step.
- RL-9: Before any step, the worker must check, in its own fresh fetch from the project's repo: the version is `X.Y.Z` with whole numbers; for a new release, that no tag of that name exists, the commit is on the base branch, and the commit contains the commit of the version that runs now (RL-12), so a release never deploys older code; for going back, RL-17. If one fails, the worker must report failure and run no step.
- RL-10: If a `release` run loses its lease, the task must become `failed`, not `ready`. The hub must still keep the late report.

### Recipes

- RL-11: Recipes must live only in a local file named in the worker's settings, never in a repo or the hub. Neither the hub nor the factory may change it.
- RL-12: A recipe must match the project by ID and repo. Each step must be a program with fixed arguments, a time limit, and optionally text its output must hold and a rescue command for the human. A version in that text matches only the whole version: `0.6.1` never matches `0.6.10` or `0.6.1.0`. The only fill-ins are `{version}`, `{commit}`, `{previous}` and `{repo}` (the worker's clone). No step runs in a shell the worker starts. Each recipe must have a `running` step that asks the project which version runs now (for the hub: its health check). Its answer is `{previous}`. If it names no version or more than one, or that version has no tag, the worker must refuse before anything changes. It must never guess from the tags. A step may name exit codes that mean it failed for good, such as a failed image build; then it is not tried again, whatever its retry time.
- RL-13: The worker must make and push the tag itself, on exactly the checked commit, just before the first step marked `deploy` or `after_tag`. Steps before it (backup, upgrade check) run with no tag, so a failed check leaves none. It must never move or delete a tag.
- RL-14: A recipe must have `rollback` steps. If a step after the first deploy step fails, the worker must run them with `{previous}` by itself, then report failure with the reason and the result of the rollback.
- RL-15: The worker must write each step's result to its state before the next step starts, and send the report when the hub answers again, also after a restart.
- RL-16: A new project must need only a new recipe in the local file, not new code.

### Going back

- RL-17: Going back must be allowed only to the release just before the one that runs, as the worker last deployed it, and only once in a row. The `running` step must confirm that the worker's last release still runs; a version deployed by hand in between means the terminal. Anything further needs the terminal. The worker must check this itself.
- RL-18: For a recipe that updates the worker, going back must put the worker back first, then the hub. Going back must never start a worker older than the target. If the worker runs the target already, the worker step is skipped. If the swap program keeps exactly the target as the previous worker, that one is put back; the swap program checks its version too. Otherwise nothing changes, and the report shows the command that installs the target worker by hand.
- RL-19: Before each new release, a step must start the previous release of the hub on a copy of the new database and check that it works.

### Worker update

- RL-20: After a successful release of a recipe that updates the worker, the worker must update itself to the same version, when no other run is going. Test runs must wait.
- RL-21: The worker must build its new self on the host from a clean copy of the tag, with `go build` (not make), `CGO_ENABLED=0`, `GOTOOLCHAIN=local`, `-mod=readonly` and no module downloads. Nothing new must leave the box for it.
- RL-22: The worker must refuse to update itself if a `never` file of its own project changed since the version it runs, or if it runs a build without a version. It must name the files, and the human then updates by hand.
- RL-23: The swap program must keep the old worker and start the new one. The new one counts as good only when it has reached the hub with the new version and every box that was ready before is ready again, within 5 minutes. Otherwise the swap program must put the old one back, and the old one must report why. Neither the swap program nor the install script may delete or overwrite a worker it replaces: it keeps it under a name with the time and version, and stops, changing nothing, if that name exists.
- RL-24: The factory must never change the swap program or the recipes. The worker update must never replace the swap program.

### History and pages

- RL-25: Each release must be kept with its version, commit, who started it (the human or the project's setting) and when, warnings, each step's result and log, the outcome and the rescue command of a failed step. The app must offer no way to edit or delete them.
- RL-26: The Release page must show each release. The release just before the one that runs must have a "Go back to this version" button, as in RL-17.
- RL-27: When a release failed, the page must show the failed step's rescue command, ready to copy.

### Protected files with approval

- RL-28: The local settings must split a project's protected paths into a `never` and an `ask` list. A path in both counts as `never`. The old single list counts as `never`.
- RL-29: A `build` run may change `ask` files on its epic branch. Its success report must list every `ask` file the epic branch changes against the base branch, with its diff.
- RL-30: The review page, which the human sees after the epic's `review` task (TQ-29), must show those files first, with their diffs and explanations, also after the epic is accepted or done. When files need the human's approval, the page must have an Approve all button that ticks every file and the commit without accepting the epic; a file can be unticked again. Accepting such an epic must need a separate tick for exactly the accepted commit. With approve protected files ticked for the project, the page must ask for no tick and have no Approve all button, and the hub must record the approval for exactly the accepted commit, whether the human or the project's setting accepts the epic, as made by the project's setting with the time. The setting that applies when accept is pressed decides. The `never` list holds whatever is ticked.
- RL-31: A `merge` run must check the tick again for the commit it merges. Without it, nothing reaches the base branch and the reason names the files. If the base branch moved and, after Claude's merge, an `ask` file is not exactly as in the approved commit, the worker must still run the tests, then push the merged commit to the epic branch, never to the base branch. The epic goes straight back to the human's review, without a new `review` task, with that commit, its new `ask` diffs and the reason. The project's setting must not accept it again: the human must accept it, with a new tick unless approve protected files is ticked, and then it merges cleanly.
- RL-32: A `fix` run must never change `ask` or `never` files. A fix that needs to must report failure and say why. Such a fix must not be tried again: it is failed at once and shown in "Needs you" with the planning button. The fix's page must also offer "Start planning from this", which starts a `plan` task for the fix's requirements with that text.
- RL-33: The prompts of `plan`, `split`, `check`, `build` and `fix` runs must name both lists and say what each means.

## Acceptance checks

Checks use a fake hub, a scratch repo and fake recipe steps. None touches a live system.

| # | Given | When | Then | RL |
|---|---|---|---|---|
| R1 | an epic merged and a fix done since release 0.5.1; the newest test run is on an older commit | the human opens the Release page | it lists both, suggests 0.6.0 and warns about the test run, and the button still works | 1, 2, 3 |
| R2 | a worker without a recipe and one with a recipe that is in a writing session | a `release` task is ready | only the second gets it, before a ready `merge` | 6, 7 |
| R3 | version `1.2`, an existing tag, a commit not on the base branch | the worker claims each | each fails with the reason and no step runs | 9 |
| R4 | a check step that reports the old version | the release runs | rollback runs with the previous version and the report says so | 14 |
| R5 | the worker is killed after the deploy step | it starts again | it reports the kept results | 15 |
| R6 | releases 0.5.1, 0.6.0 and 0.6.1, with 0.6.1 running | going back to 0.6.0, then to 0.5.1 | the first runs, worker first; the second is refused | 17, 18 |
| R6b | 0.6.1 running; the worker runs 0.6.0 / the swap program keeps 0.6.0 / keeps 0.5.1; and a skipped worker update before | going back to 0.6.0 | the worker step is skipped / the kept worker comes back first / nothing changes and the command is shown | 18 |
| R11 | a failed release that made its tag; then a version deployed by hand; then a project that names no version | the next release or a go back | `{previous}` is what runs; going back is refused; nothing runs | 12, 17 |
| R12 | the base branch changed other lines of the same `ask` file; or the same lines | the epic is merged | the tested merge goes to the epic branch; the epic is back in the human's review without a new `review` task, with the new diff; the human must accept it (the setting does not), with a new tick unless approve protected files is ticked, and then it merges | 31 |
| R7 | a new worker that never reaches the hub; then one whose box is not ready | the swap program starts each | after the time limit the old one is back and reports why | 23 |
| R8 | a `never` file changed between the two versions | the worker would update itself | it refuses and names the file | 22 |
| R9 | an epic that changes an `ask` file | it is reviewed by a `review` task, then by the human and accepted, then a new commit comes | the file is shown first; accept needs the tick, or the setting approves it, for exactly that commit; the merge checks the approval for the commit | 29, 30, 31 |
| R10 | a fix that changes an `ask` file | the worker checks the work | nothing is pushed and Claude is told; a fix that reports the need gets the planning button | 32 |
| R13 | an epic in `review` that changes three `ask` files, and one that changes none | the human opens both, presses Approve all on the first, unticks one file and presses it again, then accepts | only the first has the button; each press ticks all files and the commit and accepts nothing; the epic is accepted only by the accept button, still checked for the commit; with approve protected files ticked there is no button and no tick | 30 |
| R14 | tag and deploy ticked; release 0.5.1, an epic merged since, and a test run on the newest commit with no failed or blocked test and one pass | the run ends | one `release` task for that commit and 0.6.0, started by the project's setting and shown so, once; with no earlier release, a failed, blocked or older-commit run, an unfinished release, an unfinished merge or fix, or nothing merged since, none, and the page says why | 1, 3, 4, 25 |
| R15 | an automatic release that failed, and a project where the human went back | another epic is merged and tested; the hub restarts; the step is unticked and ticked | no automatic release starts and the page says why; after the human's successful release with the button, the next merged and tested epic starts one | 3 |

## Open questions

- Should the hub show each worker's lists, read-only, on the worker's page?
