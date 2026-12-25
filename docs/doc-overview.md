| `internal/samplehub`, `cmd/sample-hub` | sample data and a stand-in sign-in on loopback, for tests and reviews; never in the released hub |
# Overview

Two Go binaries. The hub: server-rendered HTML with htmx, SQLite on disk, sign-in via homeauth. The worker: calls the hub's JSON API with a bearer token and runs Claude Code.

```mermaid
flowchart LR
  browser --> web[internal/web]
  worker --> api["/api/worker"] --> web
  web --> store[internal/store] --> db[(SQLite)]
  web --> homeauth
  main[cmd/main.go] -- registers roles --> homeauth
```

| Path | Holds |
|---|---|
| `cmd/factory-hub` | wiring, homeauth registration, lease resume, sweeper, shutdown |
| `internal/web` | handlers, templates, sessions, worker API |
| `internal/store` | all SQL, migrations in `schema/` (never edit an applied one) |
| `internal/images` | the only code that touches the image folder (`FACTORY_HUB_IMAGE_DIR`, default `<data>/images`; needs the marker file `.factory-hub-images`, so an unmounted NAS is never written to); time limits; file kind from content |
| `internal/clock` | the time source; tests use a fake clock |
| `internal/fakeworker` | a test worker that uses the real API |
| `cmd/factory-worker`, `internal/worker` | the worker program; never imports `store` or `web` |
| `internal/worker/fakeclaude` | a fake `claude` for worker tests |
| `internal/roles` | role names (`user`, `admin`) |
| `internal/version` | build info |

## Epic review

When an epic's builds are done, the hub creates one `review` task for its newest commit. A worker runs it in a box and reports what it tried and its findings. Then the epic goes to the human's review with the report; with accept finished epics ticked, a clean one is accepted by the project's setting instead, and one that waits shows why. No commit means no review: the epic goes straight to the human, marked not reviewed. A merge that pushes the tested merge after changed ask files (RL-31) also goes straight back, and only the human accepts it again.

## Pages

| Route | Shows |
|---|---|
| `/` | Needs you: proposed epics, epics in review, epics at the round limit, requirement drafts, human tests to do, failing tests without a fix (allow more), test runs with no results or open over 24 hours, failed tasks |
| `/requirements`, `/epics`, `/tasks`, `/sessions` | one kind each, for the chosen project or all (project column); Epics holds the planning form, Sessions the open-session form. Epics and Tasks have a checkbox for each state; done, rejected and cancelled epics and done, skipped and cancelled tasks start unticked; the ticks are in the address (`?filter=1&state=...`) and a project switch keeps them. Requirements has Accept all and Epics has Approve all (with one project chosen, with a count; left items are named with the reason). `/projects` and `/projects/{id}` redirect to Requirements (303, with that project chosen) |
| `/gallery` | every image the hub holds for the chosen project or all (with the project name), newest first, 48 per page with an "Older images" link (`?before={image id}`, paged by time and ID so new images shift nothing) and "Newest images" back. One entry per image with its caption, time, human or worker and a link to every place it is used (session, epic, requirement); full size uses the existing image routes. Images are lazy; a missing file shows "not available" and the page still opens. Images with no place (an unused review upload, a picture taken off a draft) are not listed. No delete |
| `/epics/{id}` | proposal, diagrams (each opens at `/epics/{id}/images/{image}`), breakdown versions and findings, tasks by state, build work and how to try it, the review report with before and after screenshots (each opens in full size) or why it was not reviewed, the merge, why it waits for the human; decisions (proposal, protected files, result: the human or the project setting, and when); the feedback of each send back with its images; approve, reject, edit, pause, cancel, go ahead, accept, send back (with images); Approve all ticks every protected file and the commit (script `static/approve-all.js`), it never accepts; with approve protected files on there are no ticks and no Approve all, but the files stay shown, also when accepted or done |
| `/projects/{id}/edit` | Edit project: name, test approach, breakdown checklist, test command with who and when, history, and the six automatic-step ticks (all work; accept finished epics accepts a cleanly reviewed epic, and an epic that waits lists why on its page) with who and when |
| `/projects/{id}/requirements/{n}` | versions, tests, reference pictures (approved by whom and when, and the plan tasks that held it) (each opens at `/projects/{id}/requirements/{n}/images/{image}`; the edit form is multipart), test results, history; approve, discard, retire, record a human test's result |
| `/tests`, `/release` | one section per project (anchor `#p{id}`): test worker, run now, latest run, earlier runs, bugfix queue, held tests; the release that runs, merged since, why no automatic release starts, releases with who started each (human or project setting) and when, steps and rescue. Actions only with one project chosen. `/projects/{id}/tests` and `/release` redirect here (303, project chosen) |
| `POST /sessions/{id}/accept-all`, `POST /projects/{id}/requirements/accept-all`, `POST /projects/{id}/epics/approve-all` | approve what the page showed (a token per item); changed, no-test, closed or new items are left and named |
| `POST /sessions/{id}/choices/{message}` | answer a worker's choice between images: `pick` (image IDs), `none`, `comment`; becomes one human message |
| `/sessions/{id}` | conversation and drafts, updated every 2 s; Accept all (the session's drafts, inside the refreshed part); an unanswered choice has a form in `#choices`, outside the refreshed part (the poll only adds new forms and removes answered ones); each draft shows its pictures beside the approved version's, marked when image, order or caption differ, linking to the requirement's image route (also in the refreshed part); images (`img` lazy, sized from stored facts) open at `/sessions/{id}/images/{image}` |
| `/tasks/{id}` | runs with skip reasons, earlier briefs, comments with answers, history; comment, retry, cancel |
| `/workers`, `/settings` | workers, the kinds each takes and why, tokens, capabilities; lease length, attempt limit, idle time, round limit, time zone, daily test time |

The project choice is the cookie `factory_hub_project`, apart from the sign-in; All projects is the default. Opening an item of another project switches it, but not when All projects is chosen and never on live refresh. A new project is chosen. Old addresses redirect (303).

Also `/login`, `/login/oidc`, `/oidc/callback`, `POST /logout`, `/healthz`. Worker calls: see the worker API doc in this folder. Running a worker: see the worker doc.

## Tables

| Group | Tables |
|---|---|
| Auth and config | `users`, `settings` |
| Requirements | `projects`, `requirements`, `requirement_versions`, `tests`, `test_versions`, `requirement_images` (pictures of a version, with captions), `requirement_events`, `session_drafts` (which session wrote which version), `test_results` |
| Workers | `workers`, `capabilities`, `worker_capabilities`, `worker_projects` |
| Work | `writing_sessions`, `messages`, `images`, `message_images` (with captions), `image_choices`, `epic_images` (diagrams), `epic_event_images` (send-back images), `run_images`, `tasks`, `runs`, `task_events`, `task_dependencies`, `task_capabilities` |
| Build | `task_comments`, `comment_answers`, `task_changes`, `test_command_events`, `auto_steps` (steps that are on), `auto_step_events`, `review_screenshots`, `review_no_screenshots` |
| Epics | `epics`, `epic_requirements`, `epic_dependencies`, `epic_events`, `plan_requirements`, `plan_reasons`, `plan_versions` (versions a plan task held), `run_versions`, `merge_conflicts` |
| Tests | `test_days`, `task_tests`, `triage_reasons`, `fix_allowances`, `fix_test_changes` |
| Breakdowns | `breakdowns`, `breakdown_drafts`, `draft_dependencies`, `draft_capabilities`, `findings`, `finding_answers`, `finding_verdicts` |

Rules held by unique indexes: one open session per project and per worker, one unfinished write task per session, one open plan task per project, one open split or check per epic, one open merge per epic, one running merge or fix per project, one open test and one open triage task per project, one open lease per task, one open lease per worker and slot.

## Leases

- A claim starts a run with a lease. A renewal restarts it at full length.
- A 10-second sweeper, and every worker call, expires late leases as failed attempts. The sweeper also creates the daily test runs.
- On start-up every open lease gets at least one full lease length.
