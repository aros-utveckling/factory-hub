# Deploy

The app repo publishes an image. The `home-server` repo runs it on the Pi
(`10.13.37.109`, arm64) behind Traefik on `*.factory-hub.kallsaby.se`.

```mermaid
flowchart LR
  tag[git tag 0.1.0] --> ci[CI: test + build] --> ghcr[ghcr.io image]
  ghcr --> script[home-server/deploy/app.sh] --> pi[Pi container]
  pi --> traefik[Traefik route]
```

## Release

```bash
git tag 0.1.0 && git push origin 0.1.0   # semver, no "v"
```

CI pushes `ghcr.io/aros-utveckling/factory-hub` as `:0.1.0.N`, `:0.1.0`, `:latest`.

## Wire into home-server (once per app)

| From `deploy/home-server/` | To `home-server/` |
|---|---|
| `docker-compose.yml` | `factory-hub/docker-compose.yml` |
| `.env.example` | `factory-hub/.env.example` |
| `deploy.sh` | `deploy/factory-hub.sh` (`chmod +x`, needs `deploy/lib.sh`) |
| `dynamic.toml.snippet` | paste into `traefik/dynamic.toml` |

- Host port `8400` is a placeholder. Taken: `8088, 8222, 8280/8281, 8290, 8380/8381, 8390/8391, 9080`. Set it in compose and toml.
- Add `factory-hub/data/` to `home-server/.gitignore`.

## Run

```bash
./deploy/factory-hub.sh            # or FACTORY_HUB_TAG=0.1.0 ... -y
```

Then grant users the `user` role in homeauth's admin console.
Use an mTLS gate only if unauthenticated clients must not reach the app at all.
