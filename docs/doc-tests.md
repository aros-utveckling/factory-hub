# Tests, triage and fixes

Every day the test worker runs the project's whole test command without AI. Failures become `fix` tasks through a `triage` task.

```mermaid
flowchart LR
  day[daily time, manual start, or merge with Claude] --> test[test task]
  test --> results[pass, fail, blocked per test]
  results -- failing requirement, test not covered or held --> triage[triage task]
  triage --> fix[fix tasks: bugfix queue]
  triage --> why[reason why not: Needs you]
  fix -- pushed to base branch --> next[next daily run]
```

## Rules worth knowing

| Rule | How |
|---|---|
| When | one time for all projects (Settings, default 03:00, in the UI time zone). Each project and local date is decided once. A hub that was down catches up when it starts; a project's very first check only marks the day. |
| Who | only the project's test worker (Tests page), which must be one of its workers |
| One open | one `test` and one `triage` task per project; at most one `merge` or `fix` running per project |
| Results | one per automatic test of the approved versions given at the claim. Fail and blocked need a log. Kept with version, commit, run and worker. |
| No results | a run where no test passed or failed. After a run with results: no triage, the project is in Needs you (an outage, like a registry that is down). The first run ever, or a second in a row: triage, and it counts for fixes in a row. |
| Triage | only tests of `failing` requirements, not covered by a waiting, ready, running or failed fix, not held, and not fixed after the run was claimed |
| Held | a reason why not, or three fixes in a row (`done` or `skipped`) followed by a failing run that may start triage. "Allow more fixes" clears both; so does a pass. |
| After a fix | no test run starts; the next daily run checks it, or start one by hand |

## Claim content

| Kind | Key | Holds |
|---|---|---|
| `test` | `test` | `command`, `tests` (numbers). Claim with `kinds: ["test"]` alone: the test slot. |
| `triage` | `triage` | `tests` (with `requirement`, `result`, `log`, `commit`, `last_pass_commit`), `merged_since`, `bugfix_queue`, `cancelled_fixes`, `capabilities` (the list a fix's capabilities come from) |
| `fix` | `fix` | `title`, `brief`, `criteria`, `tests` as triage, `requirements`, `capabilities`, `comments`, `test_command`, `instruction` |

## Report fields

| Kind | Fields |
|---|---|
| `test` | `commit` (base branch), `results`: `test`, `result` (`pass`, `fail`, `blocked`), `log` (at most 64 KB) |
| `triage` | `fixes`: `title`, `brief`, `criteria`, `priority`, `tests`, `capabilities`. `add_to`: `task`, `tests` (an unfinished fix). `not_fixed`: `test`, `reason`. Each test once. |
| `fix` | as build: `commit` on the base branch or `skip_reason`, `comment_answers`, `task_change`, `test_command`; plus `changed_tests`: `test`, `reason` |
| `merge` | adds `with_claude`; true, or left out by a 0.4.0 worker, starts a test run |

## The whole suite as one command (T10)

Run `FACTORY_RESULTS=dir scripts/test-results.sh [project dir]` (no network). It runs `go test -json ./...` and writes to `dir`:

| File | Holds |
|---|---|
| `go-test.xml` | one case per Go test and subtest. A test that started but never finished (killed, a panic elsewhere, a timeout) gets an `<error>` case ("test did not finish"), never a pass; the suite's `errors` attribute counts them |
| `go-test.json` | the raw `go test -json` stream, written as it arrives |
| `suite.xml` | one case, `T10: the whole test suite passes` |

The T10 case fails if a test failed (with or without a T number), a package does not build, or a package fails without a failing test (a panic, a timeout). Its log lists "Failed tests:", "Build errors:" and "Failed packages:". A test skipped with "podman" in its message does not fail the suite; it is listed under "Skipped, podman missing:" (in the failure, or in the log of a passing case).

The log has its own section for each further reason the case fails:

- "go test was killed:" go test ended by a signal, or test-results itself got SIGTERM or SIGINT and stopped it.
- "go test ended with an error:" a non-zero exit code that no failed test or build error explains (with the exit code and stderr).
- "No tests ran:" no test has a run event (a project that builds but has no tests).
- "Packages without a final result:" a package has events but no final pass, fail or skip.
- "Unfinished tests:" each test (with its package) that started but has no result.

On SIGTERM or SIGINT, test-results sends SIGTERM to go test's process group (SIGKILL after 3 seconds), still writes the XML, and exits 1. Leftover processes in the group are killed at the end. Exit code: 0 pass, 1 fail, 2 if `FACTORY_RESULTS` is unset.

## The sample hub (for tests and reviews only)

`go run ./cmd/sample-hub` starts the real hub pages on fixed sample data (a fixed clock, so two starts give the same pages) with a stand-in sign-in, with no network. A headless browser opens any page by its URL alone. It is not part of the released hub: `cmd/factory-hub` and the Dockerfile do not use it.

| | |
|---|---|
| `-addr` | default `127.0.0.1:8400`; any address that is not loopback is refused |
| Output | one line with the address and the main pages, the epic reviewed with screenshots first |
| Data | a project with requirements and tests; epics proposed, active, and in review (with screenshots, and with a reason for none); a writing session with an image; a worker |
| Stop | SIGINT or SIGTERM; its temporary folders are removed |

Example: start it, take a phone and a computer picture of the reviewed epic, stop it (use the browser the box has):

```bash
go build -o /tmp/sample-hub ./cmd/sample-hub && /tmp/sample-hub -addr 127.0.0.1:8400 > /tmp/sample.log & sleep 3
P=$(grep -o 'pages: [^ ]*' /tmp/sample.log | cut -d' ' -f2)
chromium --headless --no-sandbox --window-size=390,844 --screenshot=/tmp/phone.png http://127.0.0.1:8400$P
chromium --headless --no-sandbox --window-size=1280,900 --screenshot=/tmp/computer.png http://127.0.0.1:8400$P
kill -INT %1
```

If the base branch has no sample hub yet, copy `cmd/sample-hub` and `internal/samplehub` from the commit under review into a scratch copy of the base branch, and run it there. It needs `internal/fakeworker`, which the base branch has.
