# Code style

This repo is the reference. Follow the patterns in its code. No frameworks.

## Dependencies

- Standard library only: `net/http` with method + pattern routing (`"GET /things/{id}"`, `r.PathValue`). See `internal/web/server.go`.
- No web framework, router, ORM, query builder, config or logging library.
- Allowed direct deps: `modernc.org/sqlite` (pure Go, `CGO_ENABLED=0` arm64 builds), `house-auth-client`, `house-app`, `house-style`.

## Store

- `internal/store` owns all SQL. Raw `database/sql`, `ON CONFLICT` upserts (see `users.go`), `tx.Begin()` + `defer tx.Rollback()`, `querier` interface for helpers.
- Before the first production deployment: exactly one migration, `schema/0001_init.sql`. Edit it in place.
- After it: never edit an applied migration. Add the next number (`0002_*`).

## Config

- Env only, bootstrap settings only: data dir, listen address, `AUTH_URL`, `AUTH_SERVICE_KEY`, `AUTH_SERVICE_URL`. See `envOr` in `cmd/factory-hub/main.go`.
- Everything else lives in the `settings` table. No JSON config files.

## Program shape

See `cmd/factory-hub/main.go`.

- `main() → run() error`. `--version`/`--help` before env parsing.
- Signal-based graceful shutdown, 10s timeout.
- Build metadata via `-ldflags -X` into `internal/version`.
- Errors: `fmt.Errorf("context: %w", err)`, sentinel errors for branches. Logging: stdlib `log`.

## Web

- `html/template` via `//go:embed`. `layout.html` is the shell, pages define `content`.
- htmx: on `HX-Request` return a fragment (plus `hx-swap-oob` for a second region), else 303 redirect.
- In-memory sessions, `requireSession` middleware (see `internal/web/server.go`).
- Styling, htmx and icons come from `house-style` at `/house/`. `static/app.css` only overrides variables and styles this app's own screens.
