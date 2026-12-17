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
| `internal/store` | all SQL, `schema/0001_init.sql` |
| `internal/clock` | the time source; tests use a fake clock |
| `internal/fakeworker` | a test worker that uses the real API |
| `cmd/factory-worker`, `internal/worker` | the worker program; never imports `store` or `web` |
| `internal/worker/fakeclaude` | a fake `claude` for worker tests |
| `internal/roles` | role names (`user`, `admin`) |
| `internal/version` | build info |

## Pages

| Route | Shows |
|---|---|
| `/` | Needs you: requirement drafts, failed tasks |
| `/projects`, `/projects/{id}` | projects; a project's requirements, session, tasks |
| `/projects/{id}/requirements/{n}` | versions, tests, history; approve, discard, retire |
| `/sessions/{id}` | conversation and drafts, updated every 2 s |
| `/tasks/{id}` | runs and history; retry, cancel |
| `/workers`, `/settings` | workers, tokens, capabilities; lease length, attempt limit, idle time |

Also `/login`, `/login/oidc`, `/oidc/callback`, `POST /logout`, `/healthz`. Worker calls: see the worker API doc in this folder. Running a worker: see the worker doc.

## Tables

| Group | Tables |
|---|---|
| Auth and config | `users`, `settings` |
| Requirements | `projects`, `requirements`, `requirement_versions`, `tests`, `test_versions`, `requirement_events` |
| Workers | `workers`, `capabilities`, `worker_capabilities`, `worker_projects` |
| Work | `writing_sessions`, `messages`, `tasks`, `runs`, `task_events` |

Rules held by unique indexes: one open session per project and per worker, one unfinished write task per session, one open lease per task, one open lease per worker and slot.

## Leases

- A claim starts a run with a lease. A renewal restarts it at full length.
- A 10-second sweeper, and every worker call, expires late leases as failed attempts.
- On start-up every open lease gets at least one full lease length.
