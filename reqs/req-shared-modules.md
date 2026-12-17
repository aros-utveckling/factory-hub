# Shared modules

Under `github.com/aros-utveckling/`. They hold shared plumbing.

- `house-auth-client`: homeauth register, OIDC, verify. Stdlib only.
- `house-app`: `store.Open`/`Migrate`/`Settings`, `web.Templates`/`Render`/`Store[T]`.
- `house-style`: CSS tokens, components, fonts, icons, `house.js`, htmx. `{{house "x.css"}}`, `{{icon "menu"}}`. Stdlib only.

Rules:

- Nothing app-specific goes in them (routes, handlers, tables, templates, role names).
- `db.go`, `settings.go`, `render.go`, `session.go` are thin wrappers. Fix logic in the module, tag it, `go get` it.
- Never copy component CSS into `app.css`. Add missing reusable components to `house-style`.
- Class and variable names in `house-style` are public API. Renaming is a breaking change.
