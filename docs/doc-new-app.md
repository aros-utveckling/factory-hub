# New app from template

```bash
./scripts/init.sh my-app    # --org / --domain / --public / -y
cd ../my-app && go mod tidy && make test
```

Creates the GitHub repo, copies files, renames tokens, pushes:

| Token | Becomes |
|---|---|
| `factory-hub` | `my-app` (module, binary, image, subdomain) |
| `FACTORY_HUB` | `MY_APP` (env prefix) |
| `factory_hub` | `my_app` (cookie) |
| `aros-utveckling` | `--org` |
| `factory-hub.kallsaby.se` | `--domain` |

Known bug: `--org` other than `aros-utveckling` also rewrites the shared module imports. Revert those by hand.
