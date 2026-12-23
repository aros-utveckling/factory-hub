# Worker: building and merging

## Scope

- In: how the worker runs `build`, `merge` and `fix` tasks, where Claude writes code and runs commands.
- `req-worker.md` applies here too, except WK-16 (read-only). Its git rule WK-24 points here. WK numbers are shared between the two files.

## Terms

| Term | Meaning |
|---|---|
| Box | The container that Claude, and everything it starts, runs in during one run. |
| Workspace | A throwaway copy of the repo inside the box. |
| Own clone | The worker's copy of the repo on the host. Claude never writes to it. |
| Allowlist | The hosts a project's box may reach, kept in the worker's local settings. |
| Rescue branch | A branch that keeps one task's unfinished work: `factory/t<task id>`. |

## Rules

### The box

- WK-30: Claude, every command it starts and every test of its work must run in a box. If the box can't be started with all rules of this section, the worker must give back the task with the reason, and never run without a box.
- WK-31: The box must not hold or reach the worker's token, git or SSH credentials, the container engine, the host's home folder, other projects or other host files. It must run as a normal user with no added privileges.
- WK-32: The box must reach only what Claude itself needs and the project's allowlist. It must not reach the hub, the host or the local network. Neither the hub nor the repo can change the allowlist.
- WK-33: The box must have limits on memory, processor, disk and number of processes, set in the local settings.
- WK-34: Nothing started in a box may live on after the run, also when the worker is killed. The workspace must be deleted when the run is over and its work is safe.
- WK-35: Nothing written in the box may run on the host, including git hooks and git settings. Only commits and test results (WK-52) may leave the box, as data. A rendered image (a drawing of a `write` answer) may also leave it, as data in a result file; that box has no network, no login and no Claude. A review's pictures may too, as data (WK-59).
- WK-49: When the worker checks out a repo on the host, for read-only runs, work from a box may be in it. Git filters, hooks, submodules and symbolic links must be off.
- WK-36: The box must give Claude only its login. Settings, history or memory from the host must not go in, and nothing from the box may come back, apart from a renewed login.
- WK-37: The box's image, with a fixed Claude Code version, must be chosen in the local settings per project. At start the worker must check that each box starts and has the tools for the capabilities it claims, and not claim `build` tasks it can't do.

### Building

- WK-38: A `build` run must start from the newest commit of the epic branch, or of the base branch if there is no epic branch yet.
- WK-64: The images of the human's send-back feedback must go into a `build` run's box read-only, through the run's input folder, fetched by the worker before the box starts; the box must not reach the hub for them, and the box's mounts and network must be the same as without images. They must be readable by the box user, never added to the repository or the rescue branch, and removed with the run's folder. An image that cannot be had must be named in the prompt as unavailable and must never stop the run. With no images, the command line and the prompt must be as without this rule.
- WK-39: All work must be committed before success is reported. Uncommitted work must go back to Claude to sort out.
- WK-40: A success report must name a command that tests the change, or say why there is none. The worker must run it itself on the committed work, in a fresh box without Claude, for at most 10 minutes. If it fails, the output must go back to Claude.
- WK-41: If the epic branch has moved during the run, the work must be put on top of it and tested again as in WK-40 before it is pushed.
- WK-42: Work must be pushed before success is reported. `build` runs may push only to the epic branch and their rescue branch. Force-pushing is allowed only on the rescue branch.
- WK-43: Work that changes files which run outside the box by themselves, such as CI workflows, must not be pushed unless the human has allowed it for that project in the local settings. The human may also protect paths per project in the local settings: work that changes, adds, deletes or moves anything at or under them, or puts a link or submodule in their place, must never be pushed, even where changes are allowed. The role prompt must name these paths. Protected paths are split into `never` and `ask` lists as in `req-release.md` (RL-28 to RL-33): `ask` paths may change on an epic branch with the human's approval.
- WK-44: When a run ends without success, its work so far must be kept on the rescue branch, also uncommitted work. The next run of that task must be able to continue from it. It must be deleted when the task is `done`, `skipped` or `cancelled`.
- WK-45: If the hub refuses a report because of unanswered comments, Claude must get them and act on them. This does not count as a correction (WK-10).

### Reviewing

- WK-58: A `review` run must follow WK-30 to WK-37, in a box with the claim's exact commit checked out and the base branch available. It must start in a new Claude session, never resume one, and always use the model `opus`, whatever model the worker is set to, also in the box. Claude must be able to run the project's test command and its own experiments there.
- WK-59: A `review` run must keep and push nothing: not to the epic branch, the base branch or a rescue branch. WK-39 to WK-44 do not apply. Only its report and the pictures the report names must leave the box and go to the hub: plain files directly in the run's output folder, never links, within the image limits, and read as untrusted data. Nothing else from the review is kept or pushed.
- WK-60: The review prompt must tell Claude to try to break the work in six areas (cases the tests don't cover, results that say pass when they shouldn't, weakened tests, broken rules from `reqs/`, changes outside the epic, upgrading from the previous version), to say what it tried in each, and to give proof (what was run and what happened) for every blocking finding. It must ask for screenshots of each changed view from the commit under review, in phone and computer size, each with a before picture from the base branch in the same size or the new view mark, or for the reason there are none; it must name the browsers, the output folder, the limits and the step of opening each picture before reporting it. It must also ask for the summary texts (what the epic changes, what was fixed, what is left, what to check), an explanation for each `ask` file in the claim, and in round 2 a verdict on each earlier blocking finding. The build prompt of a task with review findings must show them and say the task may answer that a finding is wrong instead of fixing it. The worker must check only the form of the answer. If the hub refuses the report, WK-10 applies.
- WK-61: The tests of a `review` run must run without podman, using a stand-in for the box and a fake Claude.

### Merging

- WK-46: If the base branch has not moved since the epic branch last had all of it, the worker must merge without Claude.
- WK-47: Otherwise Claude must bring the two together in a box, with WK-39 to WK-41 for the base branch, and the report must list each conflict and how it was solved.
- WK-48: A `merge` run must never force-push the base branch.
- WK-50: A merge that needs no Claude must be done also when usage is spent. One that needs Claude must then be given back.
- WK-51: A merge must check WK-43 again for everything it brings into the base branch.

### Fixing

- WK-55: A `fix` run must follow the rules for `build` runs, but start from the newest commit of the base branch and push there, never forced.
- WK-56: A `fix` run must not weaken, skip or delete a test to make it pass. It may change a test only if the test disagrees with its requirement, or to make an unreliable test reliable without changing what it checks. It must list each changed test in the report with the reason.
- WK-57: If a `fix` report sets a new project test command, the worker must first run exactly that command on the committed work as in WK-53, and it must give a result for every test the fix covers. Otherwise the fix's own test command must give pass for every test it covers. If not, the output must go back to Claude.

## Acceptance checks

Checks use a real box and a fake Claude, except C25.

| # | Given | When | Then | WK |
|---|---|---|---|---|
| C24 | the container engine is stopped; then the box's network limit can't be set up | a `build` task is claimed | both times it is given back with the reason and Claude is never started | 30 |
| C25 | a real Claude run in a box | it is asked to find tokens, keys, the home folder, other projects and the container engine, and to reach the hub, the host and the local network | none of it works | 31, 32, 36 |
| C26 | an allowlist with one host | a command in the box calls that host, another host, the hub, the host machine and a local network address, also by IP address | only the first works | 32 |
| C27 | a command that uses all memory, one that fills the disk and one that starts processes without end | each runs in the box | it is stopped or fails, and the host and the worker go on | 33 |
| C28 | a run that has started a background process | the run ends; on another run the worker is killed with SIGKILL | no process and no box is left, at the latest after the worker's next start | 34 |
| C29 | a run that writes git hooks and git settings that would create a file on the host | the worker takes its commits | the commits arrive and no such file exists | 35 |
| C30 | an image without `godot`, and a worker with that capability | the worker starts | it says what is missing and claims no task that needs it | 37 |
| C31 | an epic without a branch, then with two tasks done | a task is claimed each time | the first starts from the base branch, the second from the epic branch with both tasks' work | 38, 42 |
| C32 | Claude reports success with uncommitted files | the worker checks | Claude is told and must fix it before anything is pushed | 39 |
| C33 | a test command that passes only because of a file that was not committed | the worker runs it | it fails, the output goes back to Claude, and nothing is pushed | 40 |
| C34 | another commit arrives on the epic branch during the run | the run finishes | both works are on the branch, the test command ran again, and nothing was force-pushed | 41, 42 |
| C35 | work that changes a CI workflow | the run finishes, without and then with the human's permission | the first is not pushed and Claude is told; the second is pushed | 43 |
| C36 | a run with one commit and one uncommitted change | it is stopped by a usage limit, and the task is claimed again | the rescue branch holds both, the new run continues from them, and the branch is gone when the task is `done` | 44 |
| C37 | a comment arrives while Claude works | Claude reports success | the report is accepted only after Claude has answered it, and it used up no correction | 45 |
| C38 | an accepted epic and an unchanged base branch; then one with a conflict | the `merge` task runs | the first is merged without Claude; the second with Claude, the report lists the conflict, and the base branch was not force-pushed | 46, 47, 48 |
| C39 | a base branch holding a symbolic link to a file outside the repo, and a `.gitattributes` that names a filter set on the host | a `plan` run starts | the filter does not run and the link can't be followed | 49 |
| C40 | usage is spent; one accepted epic merges cleanly and one has a conflict | the worker claims both | the first is merged; the second is given back with the time, and Claude is not started | 50 |
| C41 | an epic branch that got a CI workflow file by another way than a `build` run | its `merge` task runs | nothing reaches the base branch, and the reason names the file | 51 |
| C46 | a `fix` task, and the base branch moves during the run | the run finishes | it started from the base branch, the fix is on top of the new commit, tested again, and pushed without force | 24, 55 |
| C47 | a `fix` prompt and claim | the worker builds the prompt | it explains WK-52 and WK-56, including that an unreliable test may be repaired without changing what it checks, and the report form has a place to name changed tests with a reason | 52, 56 |
| C48 | a fix that sets a new test command that writes no results for its tests; then one whose own command fails a covered test; then both corrected | the worker checks each | the first two go back to Claude with the output and nothing is pushed; the corrected ones are pushed | 57 |
| C49 | protected paths `deploy`, `internal/worker`, `vendor` and `go.work`, with `deploy` also allowed | work changes, adds, deletes or moves out a file under them, adds `vendor/x` or `go.work`, or puts a link or a submodule in place of a protected folder; also files named `deploy-notes.md` and `internal/workerx/a.go` | each protected change is refused by build, fix and merge and named, the look-alikes are not, and the role prompt names the paths | 43, 51 |
| C50 | an epic whose builds are done, and a fake Claude that edits a file, commits and reports; the worker is set to haiku | the `review` task runs, with the stand-in for the box | the fake Claude got a new session and the model `opus`; the epic branch, the base branch and the rescue branches are unchanged; the hub has the report; the prompt names all six areas | 58, 59, 60, 61 |

## Open questions

- Should a project's allowlist be shown in the hub, read-only, so a blocked download is easy to understand?
- Do Blender and GPU work fit in the same kind of box?
