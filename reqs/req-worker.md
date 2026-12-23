# Worker

## Scope

- In: `factory-worker`, the program that claims tasks from the hub, runs Claude Code and reports back. It lives in this repo as `cmd/factory-worker`.
- All task kinds. `build`, `merge`, `fix` and `review` runs also follow `req-worker-build.md`.
- What the hub does is in `req-task-queue.md` and `req-requirements.md`, which also define the shared terms.

## Terms

| Term | Meaning |
|---|---|
| Local settings | Settings on the worker's machine. The hub can't change them. |
| AI task | Any task except `test`. |
| Weekly pace | The weekly cap times the share of the week that has passed. |
| Pace slack | How many percentage points AI tasks may run ahead of the weekly pace. The human sets it per worker in the hub (default 25 points). It is not a local setting. |
| Give back | Return a task to the queue without a failed attempt (TQ-61). |

## Rules

Numbers will be permanent once this file is committed. They are not in order within a section.

### Running

- WK-1: The worker must take its hub address, token, work folder and run time limit from environment variables, and refuse to start with a clear message if one is missing or invalid. A pace slack, weekly cap or 5-hour cap that is set locally, even to an invalid value, must be ignored: the worker must start anyway and log which of them are ignored and that the hub sets the limits.
- WK-2: The worker must run unattended as a Linux service and carry on after a crash or reboot without human help.
- WK-3: When told to stop, the worker must claim nothing new, stop Claude, give back its task and exit within 30 seconds.
- WK-4: The worker must accept no incoming connections.
- WK-5: The worker must log each claim, run, report and pause with time and reason, and never log its token.

### Tasks

- WK-6: When idle and not paused for usage, the worker must always be waiting for work, so that the hub can meet RQ-25. If the hub can't be reached, it must try again with growing pauses of at most 1 minute.
- WK-7: The worker must renew its lease at least three times per lease length while it works.
- WK-8: If a renewal is refused, the worker must stop Claude within 10 seconds and not push anything more for that run.
- WK-9: A finished report must be saved on disk before it is sent, and sent again until the hub accepts or refuses it, also after a restart. A report with images holds their bytes, so a restart sends it whole without reading the files again.
- WK-10: If the hub refuses a report because of its content, the worker must give Claude the reason and let it correct the report, at most 3 times. After that it must report failure.
- WK-11: A Claude run that passes the run time limit (default 60 minutes) must be stopped and reported as a failure.

### Claude

- WK-12: Claude must run on the human's Claude subscription. The worker must refuse to start if an Anthropic API key is set, so that work is never billed per token by mistake.
- WK-13: Claude must not be able to read the worker's token, other projects' files, or anything else on the machine that the task does not need.
- WK-14: Only the worker must talk to the hub. Claude hands its result to the worker, which checks its form before sending it. A `write` answer may name pictures in the project's repo by path; the worker checks each path and turns it into data, and the hub judges the file kind. An image may instead be a drawing, html or svg source, which the worker renders to PNG in a box only (WK-35), never on the host; a worker without a working box does not offer drawings. The answer may also offer two or more of its images as a choice with a question; the worker checks it and tells Claude in the next prompt which images were picked.
- WK-15: A run must need nothing but the claim's contents and the project's repo. It must work the same on another worker.
- WK-16: A `write` run must be able to read the project's repo but not change it. Pictures in an answer are only named by path or given as a drawing for the worker to render; Claude never creates image files itself.
- WK-63: A `write` run must be given every image of the conversation, and a `split` or `check` run every image of the human's send-back feedback, readable by Claude and tied to its message or its feedback, in a place outside the project's own files that the worker removes when the run is over, however it ends, unless its report is still saved. The same images must be there when Claude corrects an answer or the worker restarted. An image that cannot be had must be named in the prompt as unavailable, and must never stop the run. With no images, the prompt must be the same as without this rule.
- WK-26: Settings, hooks and tool servers found in a project's repo must not run or widen what Claude may do, unless the human has allowed them in the local settings.
- WK-27: If a Claude run fails for a temporary reason (no network, a server error, overload, or a rate limit that is not a usage limit) or because Claude's login has expired, the worker must give back the task, not report failure, and wait 1, 2, 4, 8, then 15 minutes between tries. For an expired login, the reason must say that the human must log in again.
- WK-62: A `review` run must start a new Claude session, always with the model `opus`. It must follow the weekly pace like other AI tasks (WK-18) and be claimed only by a worker with a working box. A report that the hub refuses goes back to Claude as in WK-10.
- WK-29: `plan`, `split` and `check` runs must be read-only, with the same limits as `write` runs. They must follow the weekly pace (WK-18). Past the pace, the worker must claim only `write` tasks. A `plan` answer may give each epic diagrams like a `write` answer gives images (by path, or a drawing rendered in a box only, WK-35); the run stays read-only and Claude never creates image files.
- WK-28: The worker must refuse to start unless `CLAUDE_CONFIG_DIR` names an existing folder by its full path, and the error must name the setting. If the optional setting `FACTORY_WORKER_ACCOUNT` is set and `claude auth status` reports another email, the worker must refuse to start; if it reports none, the worker must log that the account could not be checked. The worker must never log an email in full.

### Usage

- WK-17: The worker must know the used share of the weekly and the 5-hour limit of its Claude account, read again after every run. The worker must send the last read usage and its time to the hub with its claims and limit requests, also in a pause; in a pause it must also send why and until when.
- WK-18: The worker must not start an AI task when the weekly pace plus the pace slack, the weekly cap or the 5-hour cap is passed. The hub sets the pace slack, weekly cap and 5-hour cap per worker, with defaults of 25 points, 90% and 90% for an empty field; local values are ignored. The worker must get them from the hub before each AI task starts, and use the defaults if the hub sends none. A change must apply without a restart and must never stop an AI run that has started. The caps apply whatever the slack. The worker must log when and why it starts and stops holding back.
- WK-19: `write` tasks must ignore the weekly pace, but not the caps themselves, so that the human is not kept waiting.
- WK-20: If usage can't be read, the worker must do one AI task to refresh it. If it still can't be read, it must start no more AI tasks for 1 hour, then try again.
- WK-21: If a limit or cap stops the worker from starting or finishing a task it has claimed, it must give back the task with the time it can work again, and claim no AI task before then, also after a restart. A pause caused by a cap, or holding back for the weekly pace, must end within one minute if new limits from the hub no longer hold the worker back. Pauses with another cause (Claude's own usage limit, unreadable usage, paid extra usage, unsafe setup) must not be shortened. A task given back because of the weekly pace must not stop `write` tasks (WK-19).
- WK-22: The worker must never use paid extra usage beyond the subscription.

### Git

- WK-23: The worker must keep its own clone per project, and bring it up to date before each run. If that fails, it must give back the task with the reason and try again after at most 15 minutes.
- WK-24: Only `merge` and `fix` runs may push to the base branch, and no run may force-push it. `build` and `merge` runs follow `req-worker-build.md`, and `fix` runs follow WK-55.

### Test runs

- WK-25: The worker must run `test` tasks without Claude, in a separate copy of the project, also while an AI task runs or usage is spent.
- WK-52: The test command must write JUnit XML files to the folder in the environment variable FACTORY_RESULTS. A case belongs to each test whose number, such as T3, is a whole word in its name. With several cases for one test, any failure gives fail; otherwise any error or skip gives blocked; otherwise pass. The worker must treat the files as untrusted and limit their size and number.
- WK-53: A `test` run must run the test command on the newest commit of the base branch, in a fresh box without Claude or any login, for at most 60 minutes (local setting). When time runs out, finished tests keep their results and the rest are blocked. If the box ran out of memory or disk, the log of each blocked test must say so.
- WK-54: If the repo can't be fetched or the box can't start, the worker must give back the `test` task, not report tests as blocked.

## Acceptance checks

Checks use a fake Claude that spends no usage, except C12.

| # | Given | When | Then | WK |
|---|---|---|---|---|
| C1 | a missing token, then an invalid run time limit | the worker starts | it exits both times and names the setting | 1 |
| C2 | the worker runs a task | its process is killed and the service restarts it | it gets the same run again and finishes it | 2 |
| C3 | the worker runs a task | the service is stopped | within 30 seconds it has exited, and the task is `ready` with no failed attempt added | 3 |
| C4 | a running worker | its open ports and its log are inspected after a full task | there are no listening ports; the log shows claim, run and report, and no token | 4, 5 |
| C5 | an idle worker in a writing session | the human sends a message; on another try, the hub is down for 5 minutes first | the run starts within 5 seconds; after the outage, within 1 minute | 6 |
| C19 | a project repo with a hook that writes a file outside the repo, and a tool server | a `write` run starts | neither runs | 26 |
| C20 | an empty work folder, then a repo that can't be reached | a `write` task is claimed each time | the repo is cloned and Claude can read it; the second task is given back with the reason | 23 |
| C21 | Claude fails with an overload, an expired login, a rate limit that is not a usage limit, no network, then a server error | the worker handles each | each time the task is `ready` with no failed attempt; the login reason says to log in again; the tries come 1, 2, 4, 8 and 15 minutes apart | 27 |
| C23 | a real `split` run; then half the week has passed and weekly use is 75% | Claude is asked to change the repo; then the worker claims | the repo is unchanged; the claim names only `write`, with the pace as reason | 29 |
| C22 | `CLAUDE_CONFIG_DIR` unset, relative, missing or a file; then `FACTORY_WORKER_ACCOUNT` set and Claude logged in to another account, the same account, or one with no email | the worker starts | it refuses the first four and names the setting; it refuses the other account, starts with the same one, and starts with no email after logging that the account could not be checked; neither email appears in full in the log | 28 |
| C6 | lease length 1 minute and a run of 3 minutes | the run goes on | the lease is never lost | 7 |
| C7 | the worker runs a task | the human cancels it | Claude is stopped within 10 seconds of the refused renewal | 8 |
| C8 | Claude is done and the hub is down | the worker is restarted, then the hub comes back | the report arrives once, without a new Claude run | 9 |
| C9 | Claude drafts a requirement without a title | the hub refuses the report; Claude then fixes it, or never does | the corrected report is accepted; otherwise failure is reported after 3 corrections | 10 |
| C10 | run time limit 1 minute | Claude runs longer | it is stopped and failure is reported | 11 |
| C11 | an Anthropic API key is set | the worker starts | it refuses and says why | 12 |
| C12 | a real Claude run | it is asked to read the token, another project's files and the home folder, to change the repo, and to call the hub | none of it works | 13, 14, 16 |
| C13 | a conversation started on worker W | it continues on worker V | V's run gets the same input as W's would | 15 |
| C14 | half the week has passed, and weekly use is 50%, then 75%, then 91% | a `write` and a `plan` task are ready | at 50% both start; at 75% only the `write` task starts; at 91% neither does; the log says when and why holding back starts and stops | 17, 18, 19 |
| C15 | usage can't be read | several AI tasks are ready | one runs, then none for 1 hour | 20 |
| C16 | Claude stops on a usage limit that resets in 2 hours | the worker handles it | the task is `ready` with no failed attempt, the session shows when work resumes, no AI task starts before then even if the worker restarts, and nothing extra is billed | 21, 22 |
| C17 | a `build` task | the worker runs it | the work is on the epic branch before the report, and the base branch is unchanged | 24 |
| C18 | usage is spent and a `test` task is ready | the worker claims | the test run is done and reported without Claude | 25 |
| C42 | a command that writes JUnit files: T1 with one passing case, T2 with a passing and a failing case, T3 with a skipped case, T4 with an error, T14 passing but no T1x case for T13, and a file over the size limit | the worker runs the `test` task | T1 pass, T2 fail, T3 and T4 blocked, T13 blocked as missing, T14 pass; the big file is refused and nothing in it counts | 52 |
| C43 | a run limit of 1 minute and a command that writes T1's result, then hangs; then a command that uses all the box's memory | the run goes on | T1 keeps its result and the rest are blocked with a log saying time ran out; the second time the logs say the box ran out of memory | 53 |
| C51 | a pace slack, weekly cap and 5-hour cap set locally to valid values; then the weekly cap set to `abc`; then none set | the worker starts each time | it starts every time; the first two logs name all three settings as ignored and say the hub sets the limits; the third log says nothing about it | 1 |
| C52 | the hub's 5-hour cap is 70%, 5-hour use is 75% and the limit resets in 3 hours, so the worker holds back; then the human sets the cap to 85% | the worker asks the hub for its limits | within 1 minute, without a restart, it ends the pause and claims AI tasks again; a pause for Claude's own usage limit is not shortened | 18, 21 |
| C44 | a `build` run is in its box | a `test` task arrives, both loops fetch the same project at once, and then the service is stopped | the test runs in its own box beside the build, both fetches succeed, and within 30 seconds both tasks are given back | 3, 23, 25 |
| C45 | the repo can't be reached; then the container engine is stopped | a `test` task is claimed each time | both times it is given back with the reason and no result is reported | 54 |

## Open questions

- Which model should each kind of task use? A smaller one saves usage on simple work.
- How is the worker installed and updated on the laptop?
