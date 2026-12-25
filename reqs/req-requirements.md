# Requirements

## Scope

- In: requirements, writing them together with a worker, their tests, planning epics from them, and test results.
- Epics, tasks, claims and leases follow `req-task-queue.md`, which also defines the shared terms.
- Here "requirement" means one kept in the app for a project, not a file in this repo's `reqs/`.

## The flow

| Step | Who | Result |
|---|---|---|
| 1. Write requirements and describe their tests | human with a worker (`write`) | drafts |
| 2. Approve requirements | human, or the project's setting | `approved` requirements |
| 3. Plan | worker (`plan`), started by the human or the project's setting | `proposed` epics |
| 4. Approve epics | human, or the project's setting | `approved` epics |
| 5. Break down: draft, check and revise in a loop | worker (`split`, `check`) | `build` tasks |
| 6. Build, including tests and test environments | worker (`build`) | epic in `review` |
| 7. Accept the finished epic | human, or the project's setting | `accepted` epic |
| 8. Merge | worker (`merge`) | `done` epic |
| 9. Run all automatic tests every day | worker, by script without AI (`test`) | `verified` or `failing` |
| 10. Turn failures into bugs, and fix them | worker (`triage`, `fix`) | bugfix queue, then `verified` |

## Terms

| Term | Meaning |
|---|---|
| Requirement | Something the project must do or be. |
| Test | A description of how to check a requirement. The app stores it and never runs it. |
| Automatic test | A test that the project's own code performs, with no AI and no human. Epics build that code. |
| Test command | The command that runs all of a project's automatic tests and writes their results as in WK-52. |
| Run with no results | A `test` run in which no test got pass or fail. |
| Test worker | The one worker that runs a project's tests. |
| Test approach | The project's text on how it is tested, for example unit tests only, or running the whole program in a harness. |
| Writing session | A conversation in the web UI between the human and one allocated worker, to write requirements for one project. |
| Live epic | An epic linked to the requirement's `approved` version that is not `rejected` or `cancelled`. |
| Current result | A test's newest result for the `approved` version, given after its last live epic became `done`. |

## Requirement versions

A requirement has at most one `draft` and one `approved` version. The `approved` one applies until a newer one is approved. A version includes its tests. A version also includes its reference pictures with their captions: adding, changing or removing one, or changing a caption, is an edit and makes a new draft, and older versions keep their own pictures. Removing a picture from a version never deletes the image.

| From | To | Trigger | Who |
|---|---|---|---|
| (new) | `draft` | create a requirement, or edit one that has no draft | human / worker (`write`) |
| `draft` | `approved` | approve | human, or the project's setting for a worker's draft |
| `draft` | `discarded` | discard | human |
| `approved` | `replaced` | a newer version is approved | server |
| `draft`, `approved` | `retired` | retire the requirement | human |

`discarded`, `replaced` and `retired` are final. No other transition is allowed.

## Progress

Only a requirement with an `approved` version has progress. The first row that fits applies.

| Progress | When |
|---|---|
| `in work` | a live epic is not `done` |
| `uncovered` | there is no live epic |
| `failing` | a current result is fail or blocked |
| `verified` | every test has a current result, and all are pass |
| `built` | otherwise: built, but not fully tested |

## Rules

Numbers will be permanent once this file is committed. They are not in order within a section.

### Requirements and tests

- RQ-1: The human must be able to create and edit requirements, tests and reference pictures by hand. A worker must be able to do so only through a `write` report, and only as `draft`. Only the human must be able to discard and retire. Approving must be done by the human, or by the project's setting (approve requirement drafts, see TQ-39) only for a draft that has a test and that a worker created and was the last to edit. A worker must never be able to approve, discard or retire anything itself.
- RQ-2: A requirement must have a project, a title, a text, a priority and a number that is unique in the project and never reused. A requirement may have reference pictures, each with an optional caption, taken from an upload or from an image in one of the project's sessions. The kinds and limits are those of RQ-21 (PNG, JPEG, WebP or GIF, up to 10 MB each), and a version has at most 10 pictures.
- RQ-3: Approving a requirement that has no test must be refused.
- RQ-4: A test must have a title, a description of how to perform it, an expected result, whether it is automatic or performed by the human, and a number that is unique in the project and never reused.
- RQ-5: All versions must stay readable. When a new version is approved, epics in progress for the old one carry on and must be marked "requirement changed".
- RQ-6: The server must work out progress from the table above. Nobody can set it by hand.

### Writing sessions

- RQ-20: The human must be able to open a writing session for a project and allocate one of that project's workers to it, close it, reopen it, and move it to another worker. A project and a worker must each have at most one open session.
- RQ-21: The human must be able to send messages in an open session at any time. A message must create one `write` task, unless the session already has one that is not `done` or `cancelled`. Messages that task has not received must go into the next one, created as soon as it ends. A message may carry images (PNG, JPEG, WebP or GIF, up to 10 MB each and 10 per message), with or without text. If any file is wrong, no message is created, the page names the file and the reason, and the text is kept.
- RQ-22: While its session is open, an allocated worker must get only that session's `write` tasks, besides any `test` tasks, and no other worker must get them. A run the worker already has must finish first, and the session must show that it is busy.
- RQ-23: A `write` claim must return the whole conversation, the project's requirements with tests, versions and progress. It must list each message's images (ID, name, type, size, SHA-256, width, height, and the caption of a worker's image) without reading the image folder, and a message with only images must have a short fixed text that says so. Each requirement version in it must list its reference pictures the same way. A worker must get an image only for its own running task, and only for a message the claim returned (a worker's own reply included) or a picture on any version of the project's requirements; never an image of another project.
- RQ-24: A successful `write` report must carry a reply to the human, and may create or edit any number of drafts. If any draft is invalid, all of it must be refused, with the reason, and the task stays `running`. A draft may carry `pictures` (`image` ID and optional caption, at most 10, caption one line of 200 characters at most): left out keeps the version's pictures, a list is the whole new list. Only an image of the task's own session that the worker has received, or one already on a version of that requirement, may be named; any other refuses the whole report with the image and the reason. The same report sent again gives the same answer and no second draft.
  - A reply may carry images, each with a one-line caption of at most 200 characters, in the report as base64. The kinds and limits are those of a human's images (10 MB each, 10 per reply, 100 MB in all). If any image breaks them, the whole report is refused, naming the image and the reason, nothing is kept, and the task stays `running`. A report with images is kept whole, so a repeat gets the same answer. If the image folder is away, the hub answers 503 and keeps nothing.
  - A reply may offer two or more of its images with a question (`choice`: the question and the 1-based places of the images; the question is required, at least two different valid places; only a successful `write` report may carry it, else the whole report is refused). The claim's message then has `choice`: question, offered image IDs, whether it is answered, the picked image IDs and the answer's message ID.
- RQ-24a: A human must be able to answer an unanswered choice of an open session by picking one or more of the offered images, or none ("None of these", which wins over ticks), with a comment. Nothing ticked and not none, an image that was not offered, a closed session and a choice already answered must be refused with the reason and make no message. The answer must be one human message made by the hub, saying which images were picked (by place and caption) and the question, then the comment after an empty line, and must mark the picked images and make sure there is a `write` task, in one transaction. The conversation must show the question and a "picked" mark on each picked image.
- RQ-25: When an allocated worker is waiting for work, a new message must reach it within 5 seconds.
- RQ-26: A session with no message and no `write` run for 30 minutes must close by itself and free its worker, but never while it has a `write` task that is `waiting`, `ready` or `running`. The human must be able to change that time in the UI.
- RQ-27: A closed session's messages must stay readable, and reopening it must continue the same conversation. If it has human messages newer than the worker's last reply, reopening must create a `write` task at once.

### Planning

- RQ-7: The human must be able to start planning for a project. This must create one `plan` task holding the requirements the human picks among those that are `uncovered` or `failing`, by default all `uncovered` ones. It must be refused if none is picked, or if the project has a `plan` task that is not `done` or `cancelled`. With start planning ticked (TQ-39), the same must start automatically, by the project's setting, for the approved `uncovered` requirements, but only while no `plan` task is unfinished, and each requirement version at most once: a version an earlier `plan` task has held, started by hand or automatically, is not planned again by itself. `failing` requirements must never start planning by themselves. The human must still be able to start planning by hand.
- RQ-8: A `plan` claim must return the requirements to plan with their tests and current results, all other `approved` requirements, all epics with their states, and the feedback on rejected epics. Each requirement version in it must list its reference pictures (ID, name, type, size, SHA-256, width, height, caption), left out when it has none, and a `plan` run may fetch exactly the pictures its claim lists.
- RQ-9: A `plan` report must hold epics that each meet TQ-27 and TQ-46, and must cover every requirement to plan with at least one epic or a reason why not. Otherwise all of it must be refused, with the reason, and the task stays `running`. Each epic may carry diagrams with captions (`images`); a bad one refuses the whole plan.
- RQ-10: An accepted `plan` report must create all its epics as `proposed` in one step, and show each reason why not on its requirement, and keep each epic's diagrams with it.

### Testing

- RQ-11: The server must never run a test itself.
- RQ-30: The human, or a `build` or `fix` report, must be able to set a project's test command. Changes must be shown with who and when.
- RQ-12: The server must create one `test` task per project every day at one time the human sets for all projects (default 03:00). The human must also be able to start one. None must be created while the project has no test command or test worker, or already has a `test` task that is not `done` or `cancelled`.
- RQ-13: The human must choose each project's test worker. Only that worker must get the project's `test` tasks. The claim must return the test command and the numbers of all automatic tests in `approved` versions.
- RQ-36: A `test` task must need no AI, so it must run also when the worker has no Claude usage left.
- RQ-14: A successful `test` report must hold the base branch commit and, for each of those tests, pass, fail or blocked, with a log for the last two. A test that is missing, could not start or did not finish is blocked, also when the project does not build. A failing test is a result, not a failed run.
- RQ-29: A requirement that is `uncovered` or `in work` must never be shown as a problem or cause triage, whatever its tests give. Any number of requirements may wait like that before any code exists.
- RQ-35: Failing tests must never hold up epics or `build` tasks.
- RQ-38: When a `merge` that needed Claude is `done`, the server must create a `test` task at once, unless RQ-12 forbids one.
- RQ-15: Only the human must be able to record results for tests performed by the human: pass or fail, with a note.
- RQ-16: Every result must be kept with its requirement version, commit, time and who, and the app must offer no way to edit or delete it.

### Bugfix queue

- RQ-31: When a `test` task is `done`, the server must create one `triage` task if a `failing` requirement has a failed or blocked automatic test that no `fix` task covers that is `waiting`, `ready`, `running` or `failed`. These must not cause triage or be in a triage claim:
  - a run with no results when the run before it had results. So the first such run starts triage only if no earlier run gave results, and a second one in a row does;
  - a test stopped by RQ-34, or with a reason why not (RQ-33), until it passes or the human allows more fixes. One "allow" action clears both;
  - a test covered by a `fix` task that became `done` or `skipped` after the run was claimed.
- RQ-32: A `triage` claim must return those tests with requirement, result and log, the last commit where each passed, the commits merged since, the bugfix queue, and the `fix` tasks for those tests that the human cancelled since they last passed.
- RQ-33: A `triage` report must cover each of those tests with a new `fix` task, an unfinished one, or a reason why not. One `fix` task may cover many tests. Otherwise all of it must be refused, with the reason, and the task stays `running`.
- RQ-34: If a test still fails in the test run after its third `fix` task in a row, it must get no more `fix` tasks until the human allows it or the test passes. Blocked counts as fail. `done` and `skipped` fix tasks count; `cancelled` and `failed` ones do not. A run that RQ-31 ignores for the test does not count, such as a run with no results after one with results.
- RQ-17: A `failing` requirement must not start planning by itself.

### Pages

- RQ-18: The header must have a project dropdown with every project and All projects, and every page except Workers and Settings must follow its choice. Requirements, Epics, Tasks and Sessions must each have their own page. The main menu must have these ten items in this order: Needs you, Requirements, Epics, Tasks, Sessions, Gallery, Tests, Release, Workers and Settings, with the current page marked. The Gallery page must show every image the hub holds, newest first, each with its caption, time, who added it and a link to where it belongs, and must follow the project dropdown (with All projects each image shows its project's name). The Requirements page must show each requirement with priority, versions, progress, epics and current results, and, with one project chosen, an Accept all button that approves all the project's open drafts at once, showing how many it can approve (a draft without a test is not counted; the button is not shown at 0, and not offered with All projects), and a link to Edit project, which holds the test approach, the breakdown checklist and the test command (RQ-30). Actions that need one project (new requirement, start planning, open a session, start a test run, start a release) must be offered only when one project is chosen; otherwise the page must say to choose a project first.
- RQ-28: A writing session must show the conversation next to the project's drafts, each draft compared with its `approved` version, with approve, edit and discard. New replies must appear without reloading the page. The refresh must keep what is being written: a form for an unanswered choice is outside the refreshed region, and the refresh only adds new forms and removes answered ones. The page must have the same Accept all button for the drafts that came from this session, and the refresh must keep the button and its number correct, never letting an old page approve a version the human has not seen. Both Accept all buttons approve only the versions the page showed: a draft that has changed since, has no test, is no longer open or is new is left and named with the reason, and the others are still approved.
- RQ-37: The UI must show each project's latest test run (time, commit, pass, fail and blocked counts), earlier runs, and the bugfix queue.
- RQ-19: The UI must have one "Needs you" list that follows the project dropdown: with one project chosen only that project's items, with All projects every project's items, each with its project's name. It holds `proposed` epics, epics in `review`, epics that reached the round limit (TQ-57), requirement drafts, human tests without a current result on `built` requirements, failed tests with a reason why not (RQ-33) or no more fixes (RQ-34), projects whose latest run had no results, projects whose daily test run did not finish within 24 hours, and `failed` tasks.

## Acceptance checks

| # | Given | When | Then | RQ |
|---|---|---|---|---|
| B1 | the human is signed in | they create, edit, approve and retire a requirement with a test | each succeeds; a worker trying to approve, discard or retire is refused | 1 |
| B2 | requirements 1 and 2, and 2 is retired | the human saves one with no title, text or priority, then a complete one | the first is refused; the second gets number 3 | 2 |
| B3 | a draft with no test | the human approves it, then adds a test and approves again | the first is refused, the second succeeds | 3 |
| B4 | a test form missing a title, description, expected result or kind (automatic or human) | the human saves, then completes it | the first is refused; the second gets a new number | 4 |
| B5 | an `approved` requirement with an `active` epic | a test is edited, then the human approves the draft | before approval version 1 still applies and it is `in work`; after, it is `uncovered`, version 1 is readable and the epic carries on, marked "requirement changed" | 5, 6 |
| B6 | a requirement with one automatic and one human test | its epic is proposed, then done, the automatic test passes in the daily run, then the human test passes | progress goes `uncovered`, `in work`, `built`, `built`, `verified` | 6 |
| B7 | requirements that are only drafts, `uncovered`, `in work`, `verified` and `failing` | the human starts planning with the default, then starts it again | one `plan` task holds only the `uncovered` ones, and the `failing` one could be picked; the second start is refused | 7 |
| B8 | a rejected epic with feedback, and a `failing` requirement | a worker claims the `plan` task | the reply holds all that RQ-8 lists, including the feedback and the failing result | 8 |
| B9 | W holds a `plan` task with two requirements | W reports an epic for one and nothing on the other; then adds a reason for the other | the first is refused and creates nothing; the second creates one `proposed` epic and shows the reason | 9, 10 |
| B10 | a project with a test command and test worker, and one without a test command | 03:00 passes; then the human starts a run while the first is open | only the first project gets a `test` task, the server runs nothing itself, and the second start is refused | 11, 12 |
| B11 | a requirement with only human tests | its last live epic becomes `done` | it is in "Needs you" | 19 |
| B12 | project P with test worker W, and V also linked to P | both claim a test run | only W gets it, with the command and all automatic test numbers | 13 |
| B13 | W holds that `test` task for two tests | W reports one result, then both with a fail without a log, then with a log | the first two are refused; after the third the task is `done` and the requirement is `failing` | 14 |
| B14 | a test performed by the human | a worker reports a result for it, then the human does | the first is refused, the second is kept | 15 |
| B15 | a requirement tested twice | the human opens its results | both are listed with version, commit, time and who; there is no edit or delete action | 16 |
| B16 | two projects that together have one of each item in RQ-19 | the human opens "Needs you" with All projects chosen, then with one project chosen, then that project's Requirements page | with All projects all are listed, each with its project's name; with one project only its items are listed; Requirements shows what RQ-18 lists | 18, 19 |
| B17 | worker W in project P | the human opens a session in P with W, then a second in P, then one in another project with W | only the first succeeds; after closing it, the others can be opened | 20 |
| B18 | W is running a `write` task | the human sends two more messages | no second task appears until the first ends; then one task holds both messages | 21 |
| B19 | W is allocated while it runs a `build` task, and `build` tasks are `ready` | the human sends a message, W finishes, and W and V claim | the session shows W as busy until then; W gets the `write` task and V gets a `build` task; W gets no `build` task while the session is open | 22 |
| B20 | a session with five messages, in a project with requirements | W claims | the reply holds all that RQ-23 lists | 23 |
| B21 | W holds a `write` task | W reports two drafts, one without a title; then fixes it and edits an `approved` requirement too | the first is refused and changes nothing; after the second there are three drafts, none approved, and the reply is shown | 1, 24 |
| B22 | W is allocated and waiting for work | the human sends a message | W has the task within 5 seconds | 25 |
| B23 | an open session and the default time | 30 minutes pass with no message and no run; then the human reopens it, sends a message and nobody claims for 30 minutes; then the human sends a message W does not answer, closes the session and reopens it | it closed and W got other work in between; with the `ready` task it stays open, and W then gets the whole conversation; after the last reopen W has a `write` task at once | 26, 27 |
| B24 | W goes offline during a session | the human moves the session to V and sends a message | V gets the `write` task with the whole conversation | 20, 23 |
| B26 | a new project with 100 `approved` requirements and no code | the human chooses it, opens "Needs you" and then starts planning on the Epics page with ten picked; a test run reports all as blocked | all 100 are `uncovered`, none is in "Needs you" and no `triage` task appears; the `plan` task holds only the ten | 7, 29 |
| B25 | a session page is open, and one draft changes an `approved` requirement | W reports | the reply and drafts appear without a reload, and the draft is shown against the `approved` version | 28 |
| B27 | a `build` report that sets a test command | the human opens Edit project | the command is shown with who and when | 30 |
| B28 | W has no Claude usage left | the daily `test` task is created | W runs it and reports results | 36 |
| B29 | a test run with three new failures, and one that an unfinished `fix` task covers | the run is `done` and W claims the `triage` task | the reply holds only the three, with all that RQ-32 lists | 31, 32 |
| B30 | W holds that `triage` task | W covers two of the three, then gives one `fix` task for two and a reason for the third | the first is refused; after the second the queue has one new `fix` task and the third is in "Needs you"; no `plan` task appears | 17, 19, 33 |
| B31 | a test that still fails after three `fix` tasks in a row | the next test run fails it; then the human allows more | no `fix` task can be created for it and it is in "Needs you"; after that it can | 34 |
| B32 | a project with failing tests, a `proposed` epic and `ready` `build` tasks | the human approves the epic, and workers claim | both go on as if the tests had passed | 35 |
| B33 | a project with several test runs and `fix` tasks | the human chooses it and opens the Tests page | all that RQ-37 lists is shown | 37 |
| B34 | an accepted epic whose merge needs Claude, and one that merges cleanly | both `merge` tasks are `done`; then a third needs Claude while a `test` task is `ready` | the first creates a `test` task at once, the second none, the third none | 38 |
| B35 | a project whose runs gave results, then a run with no results; then more such runs | the runs are `done` | the first creates no `triage` task, does not count for RQ-34 and puts the project in "Needs you"; the second creates one and counts, so after three fixes the test is stopped and in "Needs you" | 19, 31, 34 |
| B36 | a new project whose first run has no results | the run is `done` | one `triage` task is created | 31 |
| B37 | a test stopped by RQ-34, and one with a reason why not | it fails two nights in a row; then the human allows more | neither night creates a `triage` task; after the allow, the next failing run creates one | 31, 34 |
| B38 | T3's run was claimed, then a `fix` task covering T3 became `done` | the run reports T3 failed | no `triage` task is created for T3 and its count is unchanged | 31, 34 |
| B39 | T3 with one `skipped`, one `cancelled` and one `failed` fix; and T4 with three `done` fixes, then a run with no results after one with results | the next runs fail both | T3's count is 1 and the `failed` fix still covers it; T4 gets no more fixes only after the next run fails it; the next triage claim for T3 shows the cancelled fix | 32, 34 |
| B40 | two projects with one image each, and one project without | the human opens the menu on each page, then Gallery with one project, with All projects and with the project without images | the menu has the ten items of RQ-18 in order with only the current page marked; one project shows only its image, All projects shows both with their project names, the empty project says there are no images | 18 |
| B41 | a session with three drafts that have tests (one changes an `approved` requirement), one without a test, and a draft from another session | the human opens the session page and presses Accept all | the button says 3; the three are `approved`, the one without a test and the other session's draft stay drafts, and the page names the one without a test | 28 |
| B42 | a project with a draft from a session and one written by hand, and a second project with a draft | the human opens Requirements with the first project chosen and presses Accept all, then opens it with All projects chosen | the button says 2 and both are `approved`; the other project's draft is a draft; with All projects there is no button | 18 |
| B43 | a page with three drafts shown; one is edited, one is discarded, and one new draft appears | the human presses Accept all on that page | only the unchanged drafts are `approved`; the others stay as they are and are named with "changed", "no longer open" or "new" | 18, 28 |

## Open questions

- Should a small edit, such as a typo, keep the requirement's epics and results when it is approved?
- Tests that need judgement, such as looks or fun, are human tests. Should AI be able to do some of them later?
- Should the whole suite be split over several days or machines when it no longer fits in a night?
- Should requirements also be exported to the project's git repo?
