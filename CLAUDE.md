# CLAUDE.md — factory-hub

Small Go web app with strict code rules. The rules live in `reqs/`. Read them before changing code.

## Build & test

```bash
make build      # ./bin/factory-hub
make run        # local run, plain-HTTP cookies
make test       # go test ./...
```

Verify runtime changes with the `/verify` skill (`.claude/skills/verify/SKILL.md`). A green build is not proof.

## Documentation

Two folders. Nothing else holds docs besides this file and `README.md` (both under 200 lines).

| Folder | Written by | For | Files |
|---|---|---|---|
| `reqs/` | human | AI | `req-<name>[-<sub>][-<n>].md` (hard rules), `vision-<name>[-<sub>][-<n>].md` (loose intent) |
| `docs/` | AI | human | `doc-<name>[-<sub>][-<n>].md` |

- `reqs/` is the source of truth. `req-*` is binding. `vision-*` guides choices when `req-*` is silent.
- Do not edit `reqs/` unless asked. If code and a req disagree, ask.
- An approved requirement in the hub wins over `reqs/` if they disagree. The factory never edits `reqs/`: it follows the requirement and names the rule in its report, so the human can update it.
- `docs/` must be very short. Humans skim. Less is more.
- Use mermaid, but keep each graph small (about 8 nodes max). Split big ones.
- Prefer tables and one-line bullets over prose.
- Update the matching `doc-*` when a change makes it wrong.
- Names are lowercase, hyphen-separated.
- Never list or name specific `docs/` or `reqs/` files in this file or `README.md`.
