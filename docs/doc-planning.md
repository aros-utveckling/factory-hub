# Planning and breakdown

From approved requirements to a checked breakdown, built task by task, reviewed, then merged.

```mermaid
flowchart LR
  req[approved requirements] -- Start planning --> plan[plan task]
  plan --> prop[proposed epics]
  prop -- human approves --> split[split task]
  split --> check[check task]
  check -- blocking, rounds left --> split
  check -- nothing blocking --> build[build tasks, epic active]
  check -- blocking, last round --> human[human: go ahead or more rounds]
  build -- all done or skipped --> review[epic in review]
```

```mermaid
flowchart LR
  review[review] -- accept a commit --> acc[accepted: one merge task]
  acc -- merge success --> done[done: dependents get their split]
  review -- send back, feedback --> again[approved: new cycle, round 1]
  acc -- merge failed, send back --> again
```

Edit project has six ticks, all off. All six work. Steps 1 to 3 are below; accept, approve protected files and tag and deploy (see the release doc) are in the table.

```mermaid
flowchart LR
  d[worker draft with test] -- auto 1 --> a[approved requirement]
  a -- auto 2, once per version --> p[plan task]
  p --> e[proposed epic]
  e -- auto 3 --> s[split task]
```

## Rules worth knowing

| Rule | How |
|---|---|
| Automatic steps | Per project, off by default, human-only, applied at once to what waits and never to another project. Unticking undoes nothing. History shows "project setting (automatic)" or the human, and the time; the human's approval of protected files is kept too. |
| Auto drafts | Approved with the accepted report only if a worker created and last edited the draft and it has a test. Human-written or human-edited drafts wait. |
| Auto planning | Approved `uncovered` requirements, one plan task at a time, each version at most once (`plan_versions`). Failing ones never start it; planning by hand still works. |
| Auto epics | Every proposed epic is approved with one split task. Rejecting or cancelling one starts no planning. |
| Auto accept | A reviewed epic with no reason to wait is accepted by the setting, with one merge task. It waits in Needs you, with every reason on its page, if a blocking finding is left, it was not reviewed, its newest commit is not the reviewed one, or ask files need approval. After a send back it needs a new review. |
| Auto files | With approve protected files on, ask files need no tick; the hub approves exactly the accepted commit, for the human's accept too. Never files stay refused. |
| Pictures | A requirement version holds up to 10 reference pictures with captions. A change to them is an edit (a new draft); older versions keep theirs. Added by upload or from a project session; removing one never deletes the image. |
| Versions | Epics link to the requirement version the plan claim gave. A newer approved version marks the epic "requirement changed". |
| One open | One plan task per project, one split or check per epic. |
| Rounds | Round limit in settings (default 5), copied to an epic when it is approved. "More rounds" adds the limit again. |
| Blocking | A check blocks with a new blocking finding, or an earlier blocking one it judges not solved. |
| Edits | `proposed`: everything. `approved`: priority and dependencies. `active`, `paused`: priority. Title: in every state but `done`, `rejected`, `cancelled`; it never changes the branch. |
| Diagrams | a plan epic may carry images with captions. They are shown on the epic page (card above Reject while proposed, below the build work otherwise) and open at `/epics/{id}/images/{image}`. The page never reads the image folder. Editing or approving keeps them. |
| Titles | at most 60 characters. A plan report without one gets the goal's first line, cut at a word. Migration 0004 did the same for old epics. |
| Accept | by the human or the setting. Stores the commit the review page showed; refused if the epic has a newer one. The merge uses exactly that commit. |
| Send back | needs feedback, and may carry images (same kinds and limits as session messages; the epic page shows them under Feedback). From `review`, or `accepted` once its merge task failed (that task is cancelled). Starts a new cycle: rounds, findings and the round limit count again from 1. Old rounds stay readable, folded. |
| Cycle 2+ | split and check go only to a claim that also lists `merge`: they read the epic branch, which a 0.3.0 worker can't. |
| Merge | one `running` per project. Success makes the epic `done` and frees dependents' splits. GitHub links use commits, so they outlive the branch. |
| Results | the human records pass or fail (with a note) for human tests, once the requirement is built. Kept with version, last merge commit, time and who. |
| Progress | current result = newest for the approved version since the last live epic became `done`. Any fail or blocked: `failing`; all pass: `verified`. |
| Times | shown in the time zone from settings (default Europe/Stockholm), to the minute. |
| Cancel | `plan` tasks directly; `split` and `check` only by cancelling the epic. |
| Comments | the human can comment on a `build` task that is waiting, ready, running or failed. A claim or renewal delivers them; a done or skip report must answer each. |
| Review | an epic moves to `review` once every build task is done, skipped or cancelled. Its page shows each task's outcome, skip reasons, comments with answers and the newest "how to try it". |

## Claim content

| Kind | Key | Holds |
|---|---|---|
| `plan` | `plan` | `requirements_to_plan`, `other_requirements` (the approved version only), each version with its `pictures`, `epics`, `rejected_epics` with feedback |
| `split` | `split` | `epic` (with `title`), `cycle`, `start_from` (branch to read), `round`, `rounds_allowed`, `requirements` (versions with `pictures`), `capabilities`, `feedback`, `feedback_images`, `earlier_tasks`, `breakdowns` (all versions, with `cycle` and `round`), `findings_to_answer` |
| `check` | `check` | as split, plus `version` to review, `checklist`, `instruction`, `findings_to_judge` |
| `review` | `review` | `epic`, `requirements` (with `pictures`), `tasks`, `commit`, `base_branch`, `test_command`, `round` |
| `merge` | `merge` | `epic` (with `branch`), `commit` (the accepted one), `build_tasks` (IDs, for rescue branches), `instruction` |
| `build` | `build` | `epic`, `approach`, `requirements` (versions with `pictures`), `title`, `brief`, `criteria`, `tests`, `capabilities`, `comments` (`id`, `text`, `at`, `answer`), `dependencies` with their summaries and skip reasons, `test_command`, `instruction`, `feedback` and `feedback_images` (only after a send back) |

## Report fields

| Kind | Fields |
|---|---|
| `plan` | `epics`: `key`, `title`, `goal`, `criteria`, `test_note`, `priority`, `requirements` (numbers), `depends_on` (keys), `depends_on_epics` (numbers), `images` (optional diagrams: `[{name, caption, data}]`, same form and limits as in a write report; one bad diagram refuses the whole plan, naming the epic and image). `not_covered`: `requirement`, `reason`. Every requirement to plan needs an epic or a reason. |
| `split` | `approach`, `tasks`: `key`, `title`, `brief`, `criteria`, `tests`, `priority`, `depends_on` (keys), `capabilities`. `answers`: `finding`, `answer`, one per finding to answer. |
| `check` | `findings`: `severity` (`blocking` or `minor`), `about` (a task key or `breakdown`), `text`. `verdicts`: `finding`, `solved`, `note`, one per finding to judge. |
| `build` | success: `commit` on the epic branch, or `skip_reason` to skip. `comment_answers`: `comment`, `answer`. `task_change`: whole new `brief`, `criteria`, and a `reason`; the old text is kept. `new_tasks`: as split tasks, plus `depends_on_tasks` (IDs); tasks waiting on this one wait on them too. `test_command` sets the project's; `try_steps` says how to try the epic. A failure carries only `summary` and maybe `commit`. |
| `merge` | success: `commit` (the merge commit on the base branch) and `conflicts`: `path`, `resolution`, maybe empty. A failure carries only `summary`. |

A bad report is refused whole with `problems`; the task stays `running`.

## Worker prompts

The worker gives Claude the latest breakdown in full, and only findings and answers from earlier versions, to save usage. After a send back it says the earlier breakdowns are built and on the epic branch, so the new one covers only the feedback.

## Diagrams in the plan prompt

The worker adds a section to the plan prompt: diagrams with captions are optional and help for a flow, a structure or a page layout, not for decoration; they should be readable and match the epic's text. Only a worker with a working box also offers drawings (`html`, `svg`).
