# Task queue

## Scope

- In: projects, epics, tasks, comments, workers, claiming, leases, reports, epic review, merging, retries, history, and the pages for them.
- Requirements, their tests, writing sessions and planning are in `req-requirements.md`.
- Out: everything in `vision-factories.md`. Also out: automatic creation of workers.
- Human sign-in follows `req-auth.md`. Worker tokens are issued by this app, not by homeauth.

The human decides on epics: first the proposal, then the finished result. The project's setting may approve proposals and accept a cleanly reviewed result instead (TQ-39, TQ-18). Tasks run without the human, who can watch and comment.

## Terms

| Term | Meaning |
|---|---|
| Human | Anyone signed in to the web UI. Today that is only the owner. |
| Project | One thing being built, in one git repo. Holds requirements and epics. |
| Epic | A larger goal in one project that fulfils one or more requirements. |
| Epic branch | The git branch where all of an epic's work is collected until the human, or the project's setting, accepts the epic. |
| Breakdown | An epic's technical approach and its list of drafted `build` tasks. Each revision is a new version. |
| Finding | A problem a `check` task found in a breakdown: blocking or minor. |
| Round | One breakdown version and its check. |
| Task | One unit of work a worker can claim, of one kind (see Task kinds). |
| Comment | An optional note from the human on a `build` or `fix` task. |
| Bugfix queue | A project's unfinished `fix` tasks. |
| Worker | A machine running Claude Code unattended. It calls the server and is never called by it. |
| Capability | A tool a worker has, such as `blender`, `godot` or `gpu`. |
| Worker token | A secret that proves which worker is calling. |
| Dependency | For a `build` task: another task in the same epic that must be finished first. For a `split` task: an epic that must be `done` first. |
| Finished | A task that is `done` or `skipped`. |
| Stuck | A `waiting` task with a dependency that is `failed`, `cancelled` or `rejected`. |
| Lease | A worker's time-limited hold on one task. The worker must renew it to keep it. |
| Run | One attempt at a task, from claim to report, give back, expiry or cancel. |
| Failed attempt | A run that ended in a failure report or lease expiry. The count restarts when the human retries the task. |
| Attempt limit | The number of failed attempts at which a task becomes `failed`. |
| Priority | A whole number from 1 (lowest) to 5 (highest). |
| Accepted request | One the server has confirmed as successful. Browser sessions are not data. |

## Task kinds

| Kind | The worker | Belongs to | Created by |
|---|---|---|---|
| `write` | answers the human and drafts requirements | writing session | human's message (RQ-21) |
| `plan` | turns requirements into proposed epics | project | human, or the project's setting (RQ-7) |
| `split` | writes or revises an epic's breakdown | epic | server (TQ-40, TQ-56) |
| `check` | reviews a breakdown and lists findings | epic | server (TQ-54) |
| `build` | implements, including tests and test environments, and merges into the epic branch | epic | server (TQ-56), or `build` report |
| `merge` | merges an accepted epic branch into the base branch | epic | server (TQ-51) |
| `review` | tries to break the epic's finished work in a box, keeps nothing and reports what it tried and its findings | epic | server (TQ-29) |
| `test` | runs the project's automatic tests by script, without AI | project | server, daily, or human (RQ-12) |
| `triage` | reads failed tests and fills the bugfix queue | project | server (RQ-31) |
| `fix` | fixes a bug and merges it into the base branch | project | `triage` report |
| `release` | tags a commit, deploys it by a local recipe, and may update the worker, without AI (`req-release.md`) | project | human, or the project's setting (RL-3, RL-4); going back only the human (RL-26) |

## Epic states

| From | To | Trigger | Who |
|---|---|---|---|
| (new) | `proposed` | `plan` task succeeds | worker |
| `proposed` | `approved` | approve the proposal | human, or the project's setting |
| `proposed` | `rejected` | reject with feedback | human |
| `approved` | `active` | a check finds nothing blocking / go ahead anyway (see TQ-57) | server / human |
| `active` | `paused` | pause | human |
| `paused` | `active` | resume | human |
| `active`, `paused` | `review` | its `review` task succeeds without a blocking finding, or with one in round 2, is cancelled or fails at the attempt limit, the human skips the review, or all its builds are finished and it has no commit (see TQ-29); a round 1 blocking finding makes a `build` task and keeps it `active` | server |
| `review` | `accepted` | accept the result | human, or the project's setting when TQ-18 allows |
| `review` | `approved` | send back with feedback | human |
| `accepted` | `done` | its `merge` task succeeds | server |
| `accepted` | `approved` | send back with feedback, only if its `merge` task is `failed` | human |
| `proposed`, `approved`, `active`, `paused`, `review` | `cancelled` | cancel | human |

An epic stays `active` while its `review` task is open. `done`, `rejected` and `cancelled` are final. No other transition is allowed.

## Task states

| From | To | Trigger | Who |
|---|---|---|---|
| (new) | `waiting` / `ready` | create (`ready` only if it has no unfinished dependency) | see Task kinds |
| `waiting` | `ready` | last unfinished dependency is finished, or removed by an epic edit | server |
| `ready` | `waiting` | epic edit adds an unfinished dependency | server |
| `ready` | `running` | claim | worker |
| `running` | `done` | success report | worker (lease holder) |
| `running` | `skipped` | skip report, only `build` and `fix` | worker (lease holder) |
| `running` | `ready` | failure report or lease expiry, attempt limit not reached | worker (lease holder) / server |
| `running` | `ready` | give back (TQ-61) | worker (lease holder) |
| `running` | `failed` | failure report or lease expiry, attempt limit reached | worker (lease holder) / server |
| `failed` | `ready` | retry | human |
| `waiting`, `ready`, `running`, `failed` | `cancelled` | cancel (see TQ-43) | human |

`done`, `skipped` and `cancelled` are final. No other transition is allowed.

## Rules

Numbers will be permanent once this file is committed. They are not in order within a section.

### Projects

- TQ-39: A project must have a name, a git repo URL, a base branch and a test approach: a text on how this project is tested. It may have a test command (see RQ-30) and a breakdown checklist: a text on what a good breakdown must meet. A project must also have six ticks for steps that run without the human: approve requirement drafts, start planning, approve proposed epics, accept finished epics, approve protected files, and tag and deploy. All must be off by default, also for existing projects. Only the human must be able to change them. The page must show who changed them and when. A saved change must apply at once to what is already waiting, and only in that project. All six must work. Every automatic approval, acceptance, file approval and release start must be stored and shown, with its time, as made by the project's setting; the human's approval of protected files must be stored too, as made by the human.

### Epics

- TQ-26: Only the human must be able to edit, prioritise, reject, pause, resume, accept, send back and cancel epics, skip a waiting, ready or running review, and go ahead with an unfinished breakdown. Approving a proposed epic and accepting a reviewed epic (TQ-18) must also be done by the project's setting (TQ-39), never by a worker. Rejecting and sending back must require feedback. A send back may carry images, with the same kinds and limits as RQ-21; if a file is refused the epic must not be sent back, and the written feedback must be kept.
- TQ-27: An epic must have a project, a title of at most 60 characters, a goal, acceptance criteria, a priority, one or more of that project's requirements, and a test note: which tests or test environments it builds, or why none. It may depend on other epics.
- TQ-46: An epic may depend only on epics in the same project, and never in a circle. Its `split` task must not be `ready` until all of them are `done`.
- TQ-53: Each epic must have its own epic branch name, unique in the project.
- TQ-40: Approving an epic, or sending it back, must create one `split` task for it, starting at round 1.
- TQ-42: A `split` report must hold a technical approach, at least one drafted `build` task, and an answer to every finding it was given: what changed, or why nothing. Every draft must meet TQ-2, TQ-4, TQ-32 and TQ-38. Otherwise all of it must be refused, with the reason, and the `split` task stays `running`.
- TQ-54: An accepted `split` report must be kept as a new breakdown version and create one `check` task. It must not create `build` tasks.
- TQ-55: A `check` report must list its findings, possibly none. Each must be blocking or minor, name the draft it is about or the whole breakdown, and say what is wrong. It must also say, for each blocking finding from the round before, whether it is solved; one that is not counts as blocking again.
- TQ-56: If a check has no blocking finding, the server must create all the drafted `build` tasks and make the epic `active` in one step. If it has any, the server must create a new `split` task with all the findings, as the next round.
- TQ-57: The human must be able to set the round limit in the UI (default 5). If the check in the last round still has a blocking finding, no new `split` task must be created. The human must then be able to go ahead with the latest version as in TQ-56, allow the same number of rounds again, or cancel the epic.
- TQ-64: After an epic is sent back, its new breakdown must build on what is already on the epic branch and on the human's feedback. Rounds, findings and checks from before the send back must not count in it, but stay readable.
- TQ-28: A `build` task must be claimable only while its epic is `active`. Pausing an epic must not affect runs in progress.
- TQ-29: When every `build` task in an epic is `done`, `skipped` or `cancelled` and no `split` or `check` task is open, the server must create exactly one `review` task for the epic's newest commit. The epic must stay `active` while it runs. When the `review` task succeeds with blocking findings in round 1, the server must create exactly one `build` task in the same epic holding all the blocking findings with their proof, never a minor one, and the epic stays `active`; when that task is finished, a second review runs. Rounds are at most two and start again at round 1 after a send back. Otherwise (no blocking finding, or a blocking finding in round 2) the epic must move to `review` when the `review` task succeeds or is cancelled, with the review's report and all its findings shown to the human (TQ-37), the remaining blocking ones as left. Only two cases skip the review and put the epic in `review` at once: the merge run pushed the tested merge after `ask` files changed on both sides (RL-31), and the epic has no commit because every `build` task was skipped. In the second case the epic must be marked as not reviewed, with the reason "no commit". A cancelled review marks it not reviewed with the reason "review cancelled". A `review` task that fails at the attempt limit moves the epic to `review` marked not reviewed with the reason "review failed: " followed by the run's summary, or "lease expired" when the lease ran out. The human may skip a `waiting`, `ready` or `running` review from the epic's page: the `review` task is cancelled and the epic is marked not reviewed with the reason "skipped by the human". A later report from the skipped run changes nothing. After a send back, the new builds are reviewed again as usual.
- TQ-18: No epic's work must be merged into the base branch before the epic is accepted, by the human or, with accept finished epics ticked, by the project's setting. Besides accepted epics, only `fix` tasks may change the base branch. The setting must accept an epic in `review` only when nothing is in doubt, and only for exactly the reviewed commit. The epic must wait for the human, in Needs you, if any of these is true: a blocking finding is left; it was not reviewed, for any reason (failed, skipped or cancelled review, or no commit); its newest commit is not the reviewed commit, also after the merge sent it back (RL-31); it changes `ask` files and approve protected files is not ticked; or the hub can't confirm the review report or the commit. The epic's page must list every reason that applies. A saved tick must apply at once to epics already in `review` in that project, with the same checks. After a send back the epic must be reviewed again before the setting may accept it. Acceptance must be stored as made by the human, or by the project's setting with the time.
- TQ-51: Accepting an epic, by the human or by the project's setting, must create exactly one `merge` task for it, for exactly the accepted commit.
- TQ-41: At most one `merge` or `fix` task per project must be `running` at a time.
- TQ-30: Cancelling an epic must cancel every task in it that is `waiting`, `ready`, `running` or `failed`.

### Tasks

- TQ-1: On tasks, the human must be able to view all, comment on `build` and `fix` tasks, retry `failed` tasks, and cancel as in TQ-43. A `failed` `review` task must not be retried once its epic is in `review`. The human must not be able to create, edit or approve a `build`, `fix` or `review` task. No task may wait for a human decision.
- TQ-2: A `build` task must have an epic, a brief, acceptance criteria, a priority, zero or more dependencies and zero or more needed capabilities.
- TQ-59: A `fix` task must have a project, a brief, acceptance criteria, a priority, one or more failed tests and zero or more needed capabilities. It has no epic and no dependencies, and needs no human decision.
- TQ-3: A worker must be able to change the brief and acceptance criteria of the `build` or `fix` task it holds, as part of its report and with a reason. The earlier text must stay readable.
- TQ-4: A set of dependencies that forms a circle, including a task depending on itself, must be refused.
- TQ-5: A task must be `ready` only when every one of its dependencies is finished (`done` for epics). Until then it is `waiting`.
- TQ-31: A `build` report must be able to add new `build` tasks to the same epic, if each meets TQ-2, TQ-4, TQ-32 and TQ-38. Tasks that depend on the reporting task must then also depend on the new ones.
- TQ-32: A `build` task's dependencies must be in the same epic.
- TQ-43: The human must be able to cancel `write`, `plan`, `test`, `triage`, `fix` and `review` tasks directly. Cancelling a `review` task must move its epic to `review` marked not reviewed, with the reason "review cancelled" (TQ-29). `split`, `check`, `build` and `merge` tasks must be cancelled only by cancelling or sending back their epic, which also cancels an open `review` task. A send back also cancels a `failed` `review` task, so the new builds are reviewed again.

### Comments

- TQ-47: The human must be able to add comments to a `build` or `fix` task while it is `waiting`, `ready`, `running` or `failed`. Comments are optional and must never hold up a task.
- TQ-48: A claim must return all comments on the task. A lease renewal must return comments added since the worker last got them.
- TQ-49: A done or skip report must answer every comment not answered by an earlier run: what the worker did about it, or why nothing. If a comment is unanswered or not yet delivered, the report must be refused and return those comments, and the task stays `running`.
- TQ-50: A worker must be able to skip the `build` or `fix` task it holds, because of a comment or because it is not needed, with a reason.

### Workers

- TQ-6: The human must be able to create a worker in the web UI, replace its token and revoke it. A token must be shown once and stored only as a hash.
- TQ-7: A worker request without a valid, current token must be refused. Replacing or revoking a token takes effect at once.
- TQ-8: A worker token must give no access to the web UI. A web UI sign-in must give no access as a worker. Images must be given only to a signed-in human, or to a worker whose running task includes that image.
- TQ-9: Only the human must be able to set a worker's capabilities and its projects (zero or more).
- TQ-66: Only the human must be able to set a worker's pace slack, weekly cap and 5-hour cap. An empty field means the default (25 points, 90% and 90%). The worker API must give a worker its limits on request and with every claim.
- TQ-38: Capabilities on tasks and workers must be picked from one list that the human keeps.

### Claiming and leases

- TQ-10: A claim must return a claimable `ready` task from the worker's projects whose needed capabilities the worker all has. If there is none, it returns "no task". Order by kind: `release` (RL-6), `merge`, `review`, `triage`, `plan`, `check`, `split`, `fix`, `build`. Within a kind: highest epic priority, then highest task priority, then oldest. `write` tasks follow RQ-22 and `test` tasks RQ-13 instead.
- TQ-34: Every claim must return the kind of work, the run's ID, the lease end, the repo URL, base branch and test approach, and all summaries and commits from the task's earlier runs. Added per kind:
  - `write`: see RQ-23, with each message's images. `plan`: see RQ-8. `test`: see RQ-13. `triage`: see RQ-32.
  - `split`: the epic with its branch, requirements and their tests (each version with its reference pictures, which the run may fetch), the capability list, all feedback from being sent back with the images of each send back, its earlier tasks with their outcomes, and all earlier breakdown versions with findings and answers.
  - `check`: the same as `split`, the project's breakdown checklist, and an instruction to review in a fresh session, not one that wrote the breakdown.
  - `build`: the epic with its branch, requirements and their tests (each version with its reference pictures), the task's brief and acceptance criteria, its comments, the summaries and skip reasons of its dependencies, and the epic's feedback with its images. For a task that holds review findings, also those findings with their proof.
  - `fix`: the task's brief and acceptance criteria, its comments, the failed tests with their requirements, and their latest results and logs.
  - `review`: the epic, its requirements with their tests and reference pictures, each `build` task's brief, acceptance criteria and tests, the exact commit to review, the base branch, the project's test command, and the round, and in round 2 every finding of the round before with its proof and the answers of the fix `build` task to them. These answers are the only builder text a `review` claim may hold. It must not hold run summaries, skip reasons, or answers to comments. The worker must start a new session with the model `opus`.
  - `merge`: the epic with its branch and last commit, and the commit whose `ask` files were approved, by the human's tick or by the project's setting (RL-31).
  - `release`: the commit, the version and whether it is going back (RL-8).
- TQ-11: Two workers must never hold a lease on the same task at the same time, including when they claim at the same moment.
- TQ-60: A `build`, `fix` or `merge` claim must instruct the worker to run only the tests that concern its change, not the project's whole test suite.
- TQ-12: A worker must hold at most one `test` task and one task of any other kind, so that test runs do not hold up development. A claim from a worker that already holds one of that sort must return that same task and run.
- TQ-13: A lease must end after the set lease length unless its holder renews it. A renewal starts a new full lease length.
- TQ-14: When a lease expires, the run must count as a failed attempt and the task must move as in the state table.
- TQ-33: The human must be able to set the lease length (default 15 minutes) and the attempt limit (default 3) in the UI, for all tasks.
- TQ-35: After a server restart, every lease that was active when the server stopped must last at least one full lease length from the start.
- TQ-62: A claim must say which kinds the worker can do now, and must return only tasks of those kinds. A claim without kinds must get only `write` tasks. A claim that leaves out kinds may say why and until when; the UI must show that with the worker. The worker's page must show the last reported usage with its time, or that it is not yet known, and the reason and end only while the worker holds back.

### Reports

- TQ-15: A failure report must carry a summary and may carry a commit. A success report must carry a summary and, per kind:
  - `build`: the commit on the epic branch that holds the work. `merge`: the merge commit on the base branch. `fix`: the commit on the base branch. `release`: each step's result (RL-25). `review`: what was tried in each of six areas (cases the tests don't cover, results that say pass when they shouldn't, weakened tests, broken rules from `reqs/`, changes outside the epic, upgrading from the previous version), findings, and the summary texts (what the epic changes for the human, what was fixed in earlier rounds, what is left, what to check). It must also carry screenshots, each with a caption, a size (phone or computer) and either a before picture of the same view in the same size or the new view mark, or a reason why there are none (R36, R40). It must also carry one explanation for each `ask` file the epic changed, and in round 2 a verdict (solved or not, with a note) for each blocking finding of round 1. A report that leaves out an area, a text, the screenshots and the reason (naming screenshots and no_screenshots, and saying an older worker must be updated), a before picture or new view mark (naming the screenshot), an explanation or a verdict, or explains a file that is not a changed `ask` file, must be refused, naming what is missing, and the task stays `running`. A `build` report of a task that holds review findings may carry answers saying a finding is wrong and why; each must name one of its findings once and not be empty, and any other `build` report with answers must be refused. Each finding is `blocking` or `minor` and may carry proof (what was run and what happened); a `blocking` finding without both parts must be kept as `minor`.
  - `write`: see RQ-24; a success report may carry images with captions (RQ-24), and no other report may. `plan`: see RQ-9. `split`: see TQ-42. `check`: see TQ-55. `test`: see RQ-14. `triage`: see RQ-33.
- TQ-16: A success report must end the lease and move the task to `done`. A skip report must end it and move the task to `skipped`.
- TQ-17: A failure report must end the lease and move the task to `ready` if the attempt limit is not reached, or to `failed` if it is.
- TQ-61: A worker must be able to give back the task it holds, with a reason and optionally a time when it can work again. This must end the lease and move the task to `ready`, without counting as a failed attempt. A writing session must show the reason and time.
- TQ-19: A worker must not be able to approve, accept or send back anything, or change a task it does not hold a lease on.

### Pages

- TQ-36: The UI must show the epics whose state is ticked, with state and progress (finished `build` tasks out of all not `cancelled`), and each epic's tasks by state, with stuck tasks and stuck epics marked. The Epics and Tasks pages must have a checkbox for every state and show the items whose state is ticked; every state can be ticked. Finished states (done, rejected and cancelled epics; done, skipped and cancelled tasks) must start unticked.
- TQ-52: The UI must show a task with its brief and earlier versions of it, acceptance criteria, state, runs, commits, and comments with the worker's answers. A `build` or `fix` task must have a comment box.
- TQ-44: The UI must show a `proposed` epic with its goal, acceptance criteria, requirements, dependencies and test note, next to approve, reject and edit. A proposed epic with diagrams must show them with their captions, above the reject form; any other state with diagrams shows them too. With one project chosen, the Epics page must have an Approve all button for the project's `proposed` epics, whichever states are ticked, showing how many it will approve (not shown at 0, not offered with All projects). Only epics that were `proposed` and unchanged when the page was shown are approved, each getting its one `split` task as in TQ-40; one that was edited, is no longer `proposed` or is new is left and named with the reason, and the others are still approved.
- TQ-58: The UI must show each epic's breakdown versions with approach, drafts, findings and answers, and the current round out of the limit.
- TQ-37: The UI must show an epic in `review` with its goal, acceptance criteria, requirements, branch, last commit, every task's outcome and summary, skip reasons, and comments with answers, and each send back's feedback with its images, the newest review's summary first, before the tasks, with its screenshots (before and after next to each other, a new view marked as new, each opening in full size) or the reason there are none, with its six parts in order (what the epic changes, what was tried, what it found with severity and proof, what was fixed in earlier rounds, what is left, what to check), each `ask` file with its change and its own explanation, also after the epic is accepted or done, and next to its approval when the human must tick (with an Approve all button that ticks them, RL-30); with approve protected files ticked the page must ask for no tick and have no Approve all button, and the reviewed commit, with a warning that the newest commit was not reviewed if it is newer; or the reason it was not reviewed (including the failure summary or the skip), next to accept and send back. An epic in `review` that the setting did not accept must list every reason (TQ-18). If the repo is on GitHub, it must link to the epic's changes there.
- TQ-63: A `build` report must be able to set how the human can try the epic: the steps to get it and start it. The UI must show the newest text on the epic's page.
- TQ-65: The UI must show all times in one time zone that the human can set (default Europe/Stockholm), without fractions of a second.
- TQ-45: The UI must show each worker's last contact, current task, and whether it is allocated to a writing session.

### Edge cases

- TQ-20: Cancelling a task must move it to `cancelled` at once, without contacting any worker.
- TQ-21: A renewal or report for a run whose lease has ended must be refused, say why (expired, cancelled or already reported) and not change the task. A late report from the run's own worker must be kept in history once, as a late result.
- TQ-22: Repeating an already accepted report for the same run (for example after a lost reply) must get the same answer and be recorded once. This rule wins over TQ-21.

### History and durability

- TQ-23: Every run (worker, start, end, outcome, summary, commit), comment, answer, breakdown version, finding, and task and epic state change (time, from, to, who, feedback) must be kept, and the app must offer no way to edit or delete them.
- TQ-24: Every accepted request must survive a server restart and an upgrade to a new version, including active leases.
- TQ-25: The server must never start a connection to a worker.

## Acceptance checks

| # | Given | When | Then | TQ |
|---|---|---|---|---|
| A1 | an `active` epic with tasks in every state | the human opens each task | all can be viewed; comment shows on open ones and retry only on `failed`; create, edit and approve are offered nowhere | 1, 52 |
| A2 | W holds a `split` task | W reports a task missing a brief, acceptance criteria or priority, or with priority 6 | it is refused | 2, 42 |
| A3 | W holds `build` task T | W reports success with a changed brief, without and then with a reason | the first is refused; after the second the new brief is shown and the old one is still readable | 3, 52 |
| A4 | W holds a `split` task | W reports tasks A and B that depend on each other, or A depending on itself | it is refused and no task is created | 4 |
| A5 | B and C depend on A, which is `running` | A becomes `done`; or instead A is `skipped` | B and C move to `ready` in both cases | 5 |
| A6 | the human creates worker W and sees its token | they reopen the page, replace the token, then revoke it | the token is not shown again; the old one fails after the replace, the new one after the revoke | 6, 7 |
| A7 | a request with no token or an unknown token | it claims | it is refused | 7 |
| A8 | W's token, and a signed-in browser | W opens a UI page; the browser calls a worker action | neither gets access | 8 |
| A9 | W is linked to project P1 with capability `godot` | W tries to change its own projects or capabilities | it is refused; only the UI can change them | 9 |
| A10 | W has P1 and `godot`. In P1: E1 (active, priority 3), E2 (active, 2), E3 (paused, 5). `ready` `build` tasks: T1 (E1, 1), T2 (E1, 5, needs `gpu`), T3 (E1, 4, older), T4 (E1, 4, newer), T5 (E2, 5), T6 (E3, 5). Also a `ready` `merge`, `triage`, `split` and `fix` task in P1, and T7 (5) in another project | W claims and reports success, again and again, and nothing else is created | W gets `merge`, `triage`, `split`, `fix`, T3, T4, T1, T5, then "no task" | 10, 28 |
| A11 | one claimable task and two workers that both fit | both claim at the same moment | exactly one gets the task; the other gets "no task" | 11 |
| A12 | W holds `build` task T and is the test worker of a project with a `ready` `test` task | W claims again, then claims a test run twice | W gets T and the same run; then the `test` task, both times the same run | 12 |
| A13 | W holds a lease and renews it before the end | the original end time passes | W still holds the lease, until one full lease length after the renewal | 13 |
| A14 | W holds a lease, attempt limit 2, no failed attempts yet | the lease ends without renewal | T is `ready` with 1 failed attempt; after a second expiry T is `failed` | 14 |
| A15 | W holds `build` task T, and V holds a `review` task | W reports success without a commit, or failure without a summary; V reports a review that leaves out one area | all are refused, the refusal for V names the area, and both tasks stay `running` | 15 |
| A16 | W holds a `build` task and V a `merge` task | W reports skip with a reason, V reports success with a merge commit | they are `skipped` and `done`, and neither worker holds a lease | 15, 16 |
| A17 | attempt limit 3 and two failed attempts | W reports failure; then the human retries | T is `failed`; then `ready` with no failed attempts | 1, 17 |
| A18 | an epic in `review`, and a `fix` task held by W | the human accepts the epic; W reports success with a commit on the base branch | one `merge` task appears, and none existed before; after its success the epic is `done`; the `fix` task is `done` without any human decision | 18, 51, 59 |
| A19 | an epic in `proposed`, one in `review`, and a task held by V | W tries to approve, accept or send back, or to report on V's task | all are refused and nothing changes | 19 |
| A20 | W holds a lease on T | the human cancels T's epic | T is `cancelled` at once, the server makes no call to W, and W's next renewal is refused with reason "cancelled" | 20, 21, 25 |
| A21 | W's lease on T expired and T was claimed by V | W reports success, twice | both are refused with reason "expired", T stays V's, and history shows one late result | 21 |
| A22 | W reports success and the reply is lost | W sends the same report again | W gets the same answer and history holds one report | 22 |
| A23 | an epic that was sent back once and accepted, with a commented task that ran twice | the human opens their history | every run, state change, comment and answer is listed with time and who; there is no edit or delete action | 23 |
| A24 | an active lease, a finished run and an accepted report | the server restarts, then is upgraded to a version with a changed schema | all three are still there | 24 |
| A25 | a project from first requirement to merged epic | the server's outgoing connections are watched | the server opens no connection to any worker | 25 |
| A26 | epics in `proposed`, `active` and `review` | the human edits, prioritises and approves the first, pauses and resumes the second, and sends back the third without and then with feedback | only the send back without feedback is refused; a worker trying any of it is refused | 26 |
| A27 | a `proposed` epic | the human saves it without a title or goal, with a title of 61 characters, or without acceptance criteria, priority, requirement or test note | it is refused | 27 |
| A28 | W holds a lease on T in epic E, which has another `ready` task | the human pauses E | W can renew and report on T; nothing else in E can be claimed until E is resumed | 28 |
| A29 | one epic with a `skipped` and a `running` task, and one with a `done` and a `failed` task | the running task succeeds | the first epic stays `active` with one `review` task, and moves to `review` when that succeeds; the second stays `active`. An epic whose builds are all `skipped` and has no commit moves to `review` at once, marked not reviewed with "no commit" | 29 |
| A30 | an epic with a `done`, a `skipped`, a `running` and a `failed` task | the human cancels the epic | the first two are unchanged and the others are `cancelled` | 30 |
| A31 | W holds T, and B depends on T | W skips T and adds tasks T1 and T2; on another task, W adds a task with no brief | B stays `waiting` until T1 and T2 are finished; the other report is refused and adds nothing | 31 |
| A32 | W holds a `split` task | W reports a task that depends on a task in another epic | it is refused | 32 |
| A33 | a new install | the human opens settings, then sets lease length 5 minutes and attempt limit 1 | defaults are 15 minutes and 3; the next claim gets 5 minutes, and one failure makes its task `failed` | 33 |
| A34 | one claimable task of each kind; the `build` task failed once and has a comment and a skipped dependency; the epic was sent back once | a worker claims each | every reply holds all that TQ-34 lists for it; a `review` reply holds no summary, skip reason or comment answer | 34 |
| A35 | a lease with 2 minutes left, lease length 15 minutes | the server is down for 10 minutes, then starts | the lease is active for at least 15 more minutes and no failed attempt is added | 35 |
| A36 | an epic with 1 `done`, 1 `skipped`, 1 `failed` and 1 `waiting` task that depends on the failed one | the human chooses the project and opens the Epics page and the epic | progress is 2 of 4, tasks are grouped by state, and the waiting task is marked stuck | 36 |
| A37 | one epic is `proposed` and one is in `review` | the human opens each | all that TQ-44 and TQ-37 list is shown, including the review's findings or the not reviewed reason | 37, 44 |
| A38 | a capability list of `blender` and `godot` | the human edits a worker, and a `split` report needs `gpu` | only the two can be picked and the report is refused; after adding `gpu` to the list both work | 38, 42 |
| A39 | a project form missing a name, repo URL, base branch or test approach | the human saves | it is refused | 39 |
| A40 | a `proposed` epic E | the human approves E, and its `split` task succeeds with three drafts | there is one `check` task, no `build` task, and E is still `approved` | 40, 54 |
| A41 | two `ready` `merge` tasks in one project | two workers claim at the same moment | only one gets a `merge` task | 41 |
| A42 | an epic with a `ready` `split` task, one with a `ready` `check` task, and a `ready` `plan` task | the human tries to cancel all three tasks | only the `plan` task can be cancelled; a `ready` `review` task can too, and its epic then moves to `review` marked "review cancelled" | 43 |
| A43 | worker W claimed a task one minute ago and worker V is allocated to a writing session | the human opens the workers page | last contact, current task and the allocation are shown | 45 |
| A44 | epic F depends on epic E; both are `approved` | a worker claims until E is `done`; the human also makes E depend on F | F's `split` task is `waiting` until E is `done`; the circular edit is refused | 5, 46 |
| A45 | `build` and `fix` tasks in every state | the human comments on each, and leaves one `ready` task alone | comments are accepted on `waiting`, `ready`, `running` and `failed` only; the task without one runs as normal | 47 |
| A46 | T has one comment, and W claims it | the human adds a second comment and W renews | the claim returned the first comment, the renewal returns the second | 48 |
| A47 | W holds T with a delivered comment, and a new one was just added | W reports success answering only the first, then both | the first report is refused and returns the new comment; the second is accepted and the answers are shown | 49, 52 |
| A48 | T has the comment "not needed" | W skips T without a reason, then with one | the first is refused; after the second T is `skipped` and the reason is shown | 50 |
| A49 | two epics in one project | the human opens both | their branch names differ | 53 |
| A50 | W holds a `check` task in round 2, after one blocking finding | W reports without saying if that finding is solved, then says it is not | the first is refused; after the second there is a new `split` task for round 3 | 55, 56 |
| A51 | W holds the `split` task for round 2 with two findings | W answers one, then both | the first is refused; the second becomes version 2 and gets its own `check` task | 42, 54 |
| A52 | a breakdown with three drafts | the check reports only minor findings | three `build` tasks appear and the epic is `active` in one step | 56 |
| A53 | round limit 2, and the second check has a blocking finding | nothing more is done; then the human goes ahead, or on another such epic allows more rounds | no `split` task appears and the epic is in "Needs you"; the first becomes `active`; the second gets a `split` task | 26, 57 |
| A54 | an epic that took three rounds | the human opens it | all three versions, findings and answers are shown, and round 3 of 5 | 23, 58 |
| A55 | W holds a `triage` task | W reports a `fix` task without a failed test or brief | it is refused | 59 |
| A56 | `ready` `build`, `fix` and `merge` tasks | a worker claims each | each reply holds the instruction in TQ-60 | 60 |
| A57 | W holds the `write` task of a session | W gives it back with a reason and a time, then sends the same give back again after a lost reply | the task is `ready` with no failed attempt, W holds no lease, both answers are the same, and the session shows the reason and time | 22, 61 |
| A58 | a `ready` `plan` task and a `ready` `check` task in W's project | W claims with no kinds, then with kinds `write` only and a reason and time, then with `plan` and `check` | the first two get "no task" and the workers page shows the reason and time; the third gets the `plan` task | 62 |
| A59 | two `build` tasks of an epic that each set how to try it | the human opens the epic | only the newest text is shown | 63 |
| A60 | an epic whose first breakdown took two rounds with findings, accepted tasks and a send back with feedback | the new `split` and `check` tasks are claimed, and the check finds nothing blocking | both claims hold the feedback and the epic branch; the round is 1 with nothing to answer or judge; only the new tasks are created; the old rounds are still shown | 64 |
| A61 | a task that changed state at 18:30 UTC in December | the human opens it, then sets the time zone to UTC | it shows 19:30, then 18:30, both without fractions | 65 |
| A62 | a `running` `merge` task, and a `ready` `fix` task in the same project | a worker claims the fix; then the merge is `done` and it claims again | the first gets no `fix` task; the second gets it | 41 |
| A63 | two `proposed` epics and one in `review` in project P, and one `proposed` epic in another project | the human chooses P, opens Epics and presses Approve all; then opens Epics with All projects chosen | the button says 2; both are `approved` with one `split` task each; the other epics are unchanged; with All projects there is no button | 40, 44 |
| A64 | an Epics page showing two `proposed` epics; one is edited and a plan adds a third | the human presses Approve all on that page | only the unchanged epic is approved; the edited and the new one stay `proposed` and are named with the reason | 44 |

| A65 | accept finished epics ticked; an epic whose review found only minor findings and which changes no `ask` file | the review report is stored | the epic is `accepted` by the project's setting with the time, with exactly one `merge` task for the reviewed commit | 18, 51 |
| A66 | accept finished epics ticked; epics with a blocking finding left, a failed, skipped or cancelled review, no commit, a newer commit than the reviewed one (also after RL-31), and `ask` files without approve protected files | each reaches or is in `review` | none is accepted and none has a `merge` task; each is in Needs you and its page lists every reason that applies; a tick saved later applies at once with the same checks | 18, 37 |

## Open questions

- Should there be a limit on how many tasks one epic can grow to?
- Can a worker run several tasks at once? TQ-12 assumes one.
- Should the worker endpoint sit on an internal-only port that is not public?
- Can projects be renamed, archived or deleted?
- Do worker tokens expire on their own?
