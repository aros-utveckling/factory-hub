# Worker API

How a worker program talks to factory-hub. The worker always calls; the server never calls the worker.

## Basics

| Item | Value |
|---|---|
| Base path | `/api/worker` |
| Auth | `Authorization: Bearer <token>` on every call. The token is shown once when the human creates the worker or replaces its token. |
| Body | JSON, UTF-8 |
| Times | RFC 3339, UTC |
| Task kinds handed out | `release`, `write`, `plan`, `split`, `check`, `build`, `merge`, `review`, `test`, `triage`, `fix` |

## Loop

```mermaid
sequenceDiagram
  Worker->>Hub: POST /claim {wait_seconds: 30, kinds}
  Hub-->>Worker: 204 no task (after up to 30 s)
  Worker->>Hub: POST /claim {wait_seconds: 30, kinds}
  Hub-->>Worker: 200 task + run_id + lease_end
  Worker->>Hub: POST /runs/{id}/renew (well before lease_end)
  Worker->>Hub: POST /runs/{id}/report
```

- Keep one claim open at a time. A new message reaches a waiting claim within about a second.
- A waiting claim also ends with 204 when the server shuts down. Retry with a short pause until it is back.
- Renew at about a third of the lease length. Default lease is 15 minutes.
- Claiming while you hold a run returns that same run. A worker has two slots: `kinds: ["test"]` alone claims in the test slot, any other claim in the work slot (TQ-12). Run both loops side by side.
- If a reply is lost, send the same report again. You get the same answer.

## Endpoints

| Call | Body | Success |
|---|---|---|
| `GET /me` | none, or the query parameters below | `{id, name, capabilities, project_ids, limits}`; `limits` is `{pace_ahead, cap_week, cap_5h}` |
| `POST /claim` | `{"wait_seconds": 0-30, "kinds": [...], "reason": "…", "until": "…", "usage": {"week": 42, "five_hour": 17, "read_at": "…"}, "capabilities": [...], "recipes": [project ids], "version": "0.6.0"}`, all optional | 200 claim, or 204 no task |
| `POST /runs/{run_id}/renew` | none | `{run_id, lease_end, comments}`; `comments` are those added since the claim or last renewal, always empty outside build runs |
| `POST /runs/{run_id}/report` | report | `{accepted, run_id, task_state, draft_numbers, new_task_ids}` |
| `POST /runs/{run_id}/give-back` | give back | `{accepted, run_id, task_state: "ready"}` |
| `GET /runs/{run_id}/images/{image_id}` | none | 200 the image bytes, with its content type |
| `POST /runs/{run_id}/images?name=…` | the raw picture (review runs only) | `{id, width, height}` |

## Limits

- The human sets `pace_ahead` (points, 0-100), `cap_week` and `cap_5h` (percent, 1-100) on the worker's page. Empty fields give the defaults 25, 90 and 90; the API always sends whole numbers.
- `GET /me` and every 200 claim reply carry `limits`. Use the claim's limits for the task it returns: they are read after the claim was handed out, so a change saved while it waited counts.

## Kinds in a claim

- `kinds`: what you can do now. Without it you get only `write` tasks, as 0.1.0 workers expect.
- `reason`, `until`: why you left kinds out and until when (RFC 3339). The workers page shows them.
- `capabilities`: the worker's capabilities its boxes have. Given, no task needing another is handed out; left out, all the worker's capabilities count.
- Kinds the hub does not hand out are ignored. Plan, split, check, build and merge claims and reports: see the planning doc in this folder.
- List `merge` only if you merge. A split or check after a send back reads the epic branch (`start_from`), so it goes only to a claim that lists `merge`.
- `release` comes first, then `merge`, then `review`. A review goes only to a claim that lists `review`, and only while its epic is `active`. A release goes only to a worker whose `recipes` holds the project, also in a writing session. At most one merge per project runs at a time.
- `version` is shown on the worker's page.

## Usage and why you hold back

- `usage` (claim) or `usage_week`, `usage_5h`, `usage_read_at` (query of `GET /me`): the last read use in whole percent (0 or more; over 100 is accepted) and when. All three parts are needed, else `400 invalid` and nothing is stored. Left out, the stored usage stays; a worker that never sent it shows "not yet known".
- `GET /me` also takes `reason` and `until` (RFC 3339), for a worker that makes no claims in a pause. `/me` without a reason changes nothing; only a claim clears the reason. A reason whose `until` has passed is not shown.
- A 0.2.0 worker asks only for `write`, `plan`, `split` and `check`, so it never gets `build`.
- A 0.4.0 worker never asks for `test`, `triage` or `fix`, so it never gets them.
- `test` goes only to the project's test worker. Test, triage and fix claims and reports: see the tests doc in this folder.

## Claim (200)

```json
{
  "kind": "write", "task_id": 7, "run_id": 12, "lease_end": "2026-12-17T10:15:00Z",
  "project": {"id": 1, "name": "game", "repo_url": "git@…", "base_branch": "main", "test_approach": "…"},
  "earlier_runs": [{"run_id": 11, "worker_id": 2, "started_at": "…", "ended_at": "…", "outcome": "expired", "summary": "", "commit": ""}],
  "write": {
    "session_id": 3,
    "messages": [{"id": 1, "author": "human", "text": "…", "at": "…"}, {"id": 2, "author": "worker", "text": "…", "at": "…"}],
    "requirements": [{"number": 1, "progress": "uncovered", "retired": false,
      "versions": [{"version": 2, "state": "draft", "title": "…", "text": "…", "priority": 3,
        "tests": [{"number": 1, "title": "…", "how": "…", "expected": "…", "kind": "automatic"}]}]}]
  }
}
```

- `messages` is the whole conversation, oldest first. Answer the human messages after your last reply.
- A message with images has `images`: `[{id, name, type, size, sha256, width, height, caption}]`, in order; left out when empty; `caption` only on a worker's image. A message of only images has a fixed `text` that says so. The claim never reads the image folder.
- Each version of a requirement in a `write`, `plan` (both lists), `split`, `check`, `build` and `review` claim has `pictures`: `[{id, name, type, size, sha256, width, height, caption}]`, in order; left out when it has none (never in a `fix` claim). A claim holds only the pictures of the exact version it lists; an epic run keeps the pictures of the version its epic is linked to. The claim never reads the image folder.
- A worker message that offers images has `choice`: `{question, images: [image ids], answered, picked: [image ids], answer_message_id}`; left out when there is none. The human's answer is also an ordinary human message that says which images were picked, then the comment. `picked` is empty after "None of these"; `answer_message_id` is left out until it is answered.
- `split`, `check` and `build` claims have `feedback_images` (left out when empty): `[{feedback, id, name, type, size, sha256, width, height}]`, ordered by feedback then position. `feedback` is the 1-based place in the claim's `feedback` list (strings; in `build` left out when the epic was never sent back). The claim never reads the image folder.
- Review pictures (E16): upload each with `POST /runs/{run_id}/images?name=file.png`, body the raw bytes, at most 10 MB, PNG, JPEG, WebP or GIF by content. Only the worker holding a review run, before its lease ends. The same bytes twice in a run give the first ID; at most 160 uploads per run. Errors: 400 `invalid` (not a picture, too big, too many), 403/409/404 as for other run calls, 503 `image_unavailable`. A picture from a refused or abandoned report stays in the image folder, unused; nothing deletes it.
- Fetch an image with `GET /runs/{run_id}/images/{image_id}` only for an image in the claim. A `split`, `check` or `build` run may fetch the images of its epic's send backs and the pictures of its epic's requirement versions; a `review` run only those pictures; a `plan` run the pictures of the versions in its claim; a `write` run the images of its session and the pictures on any version of the project's requirements. No run may fetch another epic's or project's. Check `size` and `sha256`. An answer can take about 10 s before a 503 `image_unavailable`: the folder is away; tell the AI and go on.
- `versions` is newest first. States: `draft`, `approved`, `discarded`, `replaced`, `retired`.
- `progress` is empty without an `approved` version.

## Release claim and report

- Claim: `"release": {"version": "0.6.0", "commit": "<40 hex>", "going_back": false}`. Nothing else: the recipe is local.
- Report: `steps` (`name`, `outcome` pass/fail/skipped, `log`, `rescue`), `rescue`, and on success `previous` + `previous_commit` (what ran before, for going back). A failure makes the task `failed`; it is never handed out again.
- Build reports add `ask_files` (`path`, `diff`). A failed fix may add `needs_planning` (text). Merge claims carry `ask_approved_commit`. A merge whose ask files are not as approved reports success with its commit on the epic branch and `review` (`reason`, `ask_files`): the epic goes back to review.

## Review claim and report

- Claim: `"review": {epic, requirements (with tests), tasks (task_id, title, brief, criteria, tests, state), commit, base_branch, test_command, earlier_findings: [{number, severity, text, proof_command, proof_result}], fix_answers: [{finding, answer}], ask_files: [path]}`. It holds no run summaries, skip reasons or comment answers. From round 2 on, `round` is 2, `earlier_findings` holds every finding of the round before and `fix_answers` the fix task's answers; in round 1 they are empty lists. `ask_files` lists the ask files the reviewed commit changes.
- The worker starts a new Claude session with the model `opus`, with `commit` checked out and the base branch available. It keeps and pushes nothing.
- Report: `tried` with six non-empty strings (`untested_cases`, `false_passes`, `weakened_tests`, `broken_rules`, `outside_changes`, `upgrade`), and `review_findings`: a list of `{severity: blocking|minor, text, proof: {command, result}}`. No `commit`. Also five non-empty texts (`changes`, `found`, `fixed`, `left`, `check_yourself`) and `ask_file_notes`: one `{path, explanation}` for each ask file in the claim, no other path. A missing part or note is refused, naming it.
- A report with an empty area is refused with the area named, and the task stays running. A blocking finding without both proof parts is stored as minor.
- Report also has `screenshots`: `[{caption, size: phone|computer, image, before, new_view}]`, with `image` and `before` the IDs from the upload call, or `no_screenshots`: the reason there are none. Not both; one of them is required (an empty list or a blank reason counts as missing), and a report with neither is refused with 400 telling an older worker to update. Each screenshot has a caption and either `before` or `new_view: true`; before and after must have the same pixel width; every ID must come from this run; at most 40. A refusal names the screenshot by number and caption.
- A round 2 report also has `review_verdicts`: one `{finding, solved, note}` for each blocking finding of the round before. A round 1 report has none. A missing verdict is refused, naming the finding.
- A success moves the epic to the human's review, unless the review is round 1 and has a blocking finding: then the hub makes one build task "Fix review findings (round 1)" and the epic stays active. Round 2 always goes to the human.
- A fix task's build claim has `review_findings` (`number`, `severity`, `text`, `proof_command`, `proof_result`). Its done or skip report may carry `finding_answers`: `{finding, answer}` saying a finding is wrong, and why. Each names one of its findings, once, with an answer. No other build report may carry them.

## Report

```json
{"outcome": "success", "summary": "Drafted two requirements.", "reply": "Here is what I drafted…",
 "drafts": [
   {"title": "Saves", "text": "…", "priority": 4, "tests": [{"title": "…", "how": "…", "expected": "…", "kind": "human"}]},
   {"number": 1, "title": "…", "text": "…", "priority": 3, "tests": [{"number": 1, "title": "…", "how": "…", "expected": "…", "kind": "automatic"}]}
 ]}
```

| Field | Rule |
|---|---|
| `outcome` | `success` or `failure` |
| `summary` | required |
| `commit` | optional |
| `reply` | required for a `write` success; shown to the human |
| `drafts` | optional, success only. No `number`: new requirement. With `number`: edits that requirement's draft, or starts one. |
| `drafts[].pictures` | optional: `[{image, caption}]`, `image` a hub image ID. Left out: the pictures stay. A list, also an empty one, is the whole new list. At most 10; `caption` optional, one line, 200 characters. Only an image of the run's own session (one the run has received, or its own) or already on a version of that requirement; any other is refused (400, the image and reason in `problems`). Sent again, an accepted report gives the same answer and no second draft. |
| `images` | optional, `write` success only: `[{name, caption, data}]`, `data` base64, at most 10, 10 MB each, 100 MB in all; `caption` required, one line, 200 characters at most; `name` optional. Same kinds as the human's images. The reply shows them in order. |
| `choice` | optional, `write` success only, needs `images`: `{question, images: [n, ...]}`. `question` required; `images` are 1-based places in `images`, at least two, no repeat. Offers those images to the human, who picks one, several or none. |
| draft fields | `title`, `text` required; `priority` 1 (lowest) to 5 |
| `tests` | the draft's full test list. No `number`: new test. With `number`: a test of that requirement. Each needs `title`, `how`, `expected`, `kind` (`automatic` or `human`). |

- One bad draft refuses the whole report. Nothing changes and you still hold the run.
- A bad image (not an image, too big, no caption, too many) refuses the whole report, with the image named in `problems`: no message, no file kept, you still hold the run. The body can be 160 MB. With the image folder away you get 503 `image_unavailable`: send the same report again later. In a `plan` report, each epic may carry `images` the same way (at most 10 per epic); a bad one refuses the whole plan and names the epic.
- A bad `choice` (no question, fewer than two or repeated or unknown places, on a failure or another kind of report) refuses the whole report the same way.
- Unknown fields are refused.
- Workers cannot approve, discard or retire. Only the human can; a worker never can. The project's setting approves some drafts and epics (see the planning doc).
- A failure report counts as a failed attempt. After the attempt limit (default 3) the task is `failed` until the human retries it.

## Give back

Hand back a task you cannot finish now, for example when your Claude usage runs out. It ends your lease and the task goes back to `ready`. It does not count as a failed attempt.

```json
{"reason": "Claude usage limit reached", "available_at": "2026-12-17T14:00:00Z"}
```

| Field | Rule |
|---|---|
| `reason` | required; shown to the human |
| `available_at` | optional, RFC 3339; when you can work again. Shown to the human. A `test` task is not handed out again before then. |

- If you are allocated to a session, your next claim gets the same task again. Wait until `available_at` before you claim.
- Sending the same give back again gets the same answer. A different one on the same run gets 409 `already_reported`.

## Errors

Body: `{"error": code, "reason": text, "problems": [...]}`. A build report refused for comments also has `comments`: answer them all and report again.

| Status | `error` | Meaning |
|---|---|---|
| 400 | `invalid` | bad JSON or report; see `problems` |
| 401 | `bad_token` | missing, unknown, replaced or revoked token; also ends a claim that is waiting when the token changes |
| 403 | `not_your_run` | another worker holds this run |
| 404 | `no_such_run` | no run with that ID |
| 404 | `no_such_image` | the image is not in this run's task (or epic), or was sent after the claim |
| 503 | `image_unavailable` | the image folder or file can't be read now; the run goes on |
| 409 | `expired` | your lease ran out; drop the work |
| 409 | `cancelled` | the human cancelled the task, closed the session or moved it to another worker |
| 409 | `already_reported` | this run already has a different report |

A 409 report is still kept once in history as a late result.
