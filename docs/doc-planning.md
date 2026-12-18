# Planning and breakdown

From approved requirements to a checked breakdown, built task by task, then reviewed. Accept and send back come later.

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

## Rules worth knowing

| Rule | How |
|---|---|
| Versions | Epics link to the requirement version the plan claim gave. A newer approved version marks the epic "requirement changed". |
| One open | One plan task per project, one split or check per epic. |
| Rounds | Round limit in settings (default 5), copied to an epic when it is approved. "More rounds" adds the limit again. |
| Blocking | A check blocks with a new blocking finding, or an earlier blocking one it judges not solved. |
| Edits | `proposed`: everything. `approved`: priority and dependencies. `active`, `paused`: priority. |
| Cancel | `plan` tasks directly; `split` and `check` only by cancelling the epic. |
| Comments | the human can comment on a `build` task that is waiting, ready, running or failed. A claim or renewal delivers them; a done or skip report must answer each. |
| Review | an epic moves to `review` once every build task is done, skipped or cancelled. Its page shows each task's outcome, skip reasons, comments with answers and the newest "how to try it". |

## Claim content

| Kind | Key | Holds |
|---|---|---|
| `plan` | `plan` | `requirements_to_plan`, `other_requirements` (the approved version only), `epics`, `rejected_epics` with feedback |
| `split` | `split` | `epic`, `round`, `rounds_allowed`, `requirements`, `capabilities`, `feedback`, `earlier_tasks`, `breakdowns` (all versions), `findings_to_answer` |
| `check` | `check` | as split, plus `version` to review, `checklist`, `instruction`, `findings_to_judge` |
| `build` | `build` | `epic`, `approach`, `requirements`, `title`, `brief`, `criteria`, `tests`, `capabilities`, `comments` (`id`, `text`, `at`, `answer`), `dependencies` with their summaries and skip reasons, `test_command`, `instruction` |

## Report fields

| Kind | Fields |
|---|---|
| `plan` | `epics`: `key`, `goal`, `criteria`, `test_note`, `priority`, `requirements` (numbers), `depends_on` (keys), `depends_on_epics` (numbers). `not_covered`: `requirement`, `reason`. Every requirement to plan needs an epic or a reason. |
| `split` | `approach`, `tasks`: `key`, `title`, `brief`, `criteria`, `tests`, `priority`, `depends_on` (keys), `capabilities`. `answers`: `finding`, `answer`, one per finding to answer. |
| `check` | `findings`: `severity` (`blocking` or `minor`), `about` (a task key or `breakdown`), `text`. `verdicts`: `finding`, `solved`, `note`, one per finding to judge. |
| `build` | success: `commit` on the epic branch, or `skip_reason` to skip. `comment_answers`: `comment`, `answer`. `task_change`: whole new `brief`, `criteria`, and a `reason`; the old text is kept. `new_tasks`: as split tasks, plus `depends_on_tasks` (IDs); tasks waiting on this one wait on them too. `test_command` sets the project's; `try_steps` says how to try the epic. A failure carries only `summary` and maybe `commit`. |

A bad report is refused whole with `problems`; the task stays `running`.

## Worker prompts

The worker gives Claude the latest breakdown in full, and only findings and answers from earlier versions, to save usage.
