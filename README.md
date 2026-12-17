# factory-hub

Starting point for small self-hosted apps on `*.factory-hub.kallsaby.se`. One Go binary, htmx UI, SQLite, sign-in via homeauth.

## Run locally

```bash
make test
make run      # :8080, DB in ./data
```

Needs a homeauth. Use `AUTH_URL=https://auth.factory-hub.kallsaby.se make run`, or a local one (see `/verify` skill). Grant yourself the `user` role in homeauth first.

## Config (env)

| Variable | Default |
|---|---|
| `FACTORY_HUB_DATA_DIR` | `./data` |
| `FACTORY_HUB_ADDR` | `:8080` |
| `AUTH_URL` | `https://auth.factory-hub.kallsaby.se` |
| `AUTH_SERVICE_KEY` | `factory-hub` |
| `AUTH_SERVICE_URL` | `https://factory-hub.factory-hub.kallsaby.se/` |
| `AUTH_SERVICE_SECRET` | unset (recovery only) |
| `FACTORY_HUB_INSECURE_COOKIES` | unset (`1` for local HTTP) |

## Docs

- `docs/` — short docs for humans, written by AI. Files: `doc-<name>[-<sub>][-<n>].md`.
- `reqs/` — how the system must work, written by humans for AI. Files: `req-<name>[-<sub>][-<n>].md` (hard rules), `vision-<name>[-<sub>][-<n>].md` (loose intent).
