# Planning and breakdown

From approved requirements to a checked breakdown. `build` tasks are created but not handed out yet.

```mermaid
flowchart LR
  req[approved requirements] -- Start planning --> plan[plan task]
  plan --> prop[proposed epics]
  prop -- human approves --> split[split task]
  split --> check[check task]
  check -- blocking, rounds left --> split
  check -- nothing blocking --> build[build tasks, epic active]
  check -- blocking, last round --> human[human: go ahead or more rounds]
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

## Claim content

| Kind | Key | Holds |
|---|---|---|
| `plan` | `plan` | `requirements_to_plan`, `other_requirements` (the approved version only), `epics`, `rejected_epics` with feedback |
| `split` | `split` | `epic`, `round`, `rounds_allowed`, `requirements`, `capabilities`, `feedback`, `earlier_tasks`, `breakdowns` (all versions), `findings_to_answer` |
| `check` | `check` | as split, plus `version` to review, `checklist`, `instruction`, `findings_to_judge` |

## Report fields

| Kind | Fields |
|---|---|
| `plan` | `epics`: `key`, `goal`, `criteria`, `test_note`, `priority`, `requirements` (numbers), `depends_on` (keys), `depends_on_epics` (numbers). `not_covered`: `requirement`, `reason`. Every requirement to plan needs an epic or a reason. |
| `split` | `approach`, `tasks`: `key`, `title`, `brief`, `criteria`, `tests`, `priority`, `depends_on` (keys), `capabilities`. `answers`: `finding`, `answer`, one per finding to answer. |
| `check` | `findings`: `severity` (`blocking` or `minor`), `about` (a task key or `breakdown`), `text`. `verdicts`: `finding`, `solved`, `note`, one per finding to judge. |

A bad report is refused whole with `problems`; the task stays `running`.

## Worker prompts

The worker gives Claude the latest breakdown in full, and only findings and answers from earlier versions, to save usage.
