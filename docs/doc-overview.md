# Overview

One Go binary. Server-rendered HTML with htmx, SQLite on disk, sign-in via homeauth.

```mermaid
flowchart LR
  browser --> web[internal/web]
  web --> store[internal/store] --> db[(SQLite)]
  web --> homeauth
  main[cmd/main.go] -- registers roles --> homeauth
```

| Path | Holds |
|---|---|
| `cmd/factory-hub` | wiring, homeauth registration, shutdown |
| `internal/web` | handlers, templates, sessions |
| `internal/store` | all SQL, `schema/0001_init.sql` |
| `internal/roles` | role names (`user`, `admin`) |
| `internal/version` | build info |

Routes: `/`, `/login`, `/login/oidc`, `/oidc/callback`, `POST /logout`, `/healthz`.

Tables: `users` (cache of homeauth identities), `settings` (key-value config).
