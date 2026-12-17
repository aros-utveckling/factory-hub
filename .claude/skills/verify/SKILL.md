---
name: verify
description: Build, launch, and drive factory-hub locally to verify changes end-to-end (local homeauth, curl session).
---

# Verifying factory-hub

Sign-in uses homeauth's OpenID Connect flow, so run a real homeauth from
`~/src/house-auth` locally rather than a stub. Its admin API (second port) has no
auth, which makes granting roles a one-liner.

## Launch

```bash
S=<scratchpad>
(cd ~/src/house-auth && go build -o $S/homeauth ./cmd/homeauth)
go build -o $S/factory-hub ./cmd/factory-hub
rm -rf $S/ha $S/ta

HOMEAUTH_DATA_DIR=$S/ha HOMEAUTH_LOGIN_ADDR=127.0.0.1:8099 \
HOMEAUTH_ADMIN_ADDR=127.0.0.1:8098 HOMEAUTH_OIDC_ISSUER=http://127.0.0.1:8099 \
$S/homeauth > $S/ha.log 2>&1 &

curl -s -XPOST 127.0.0.1:8099/register -H 'Content-Type: application/json' \
  -d '{"email":"me@x.se","password":"secretpw1"}'

FACTORY_HUB_DATA_DIR=$S/ta FACTORY_HUB_ADDR=127.0.0.1:8400 \
AUTH_URL=http://127.0.0.1:8099 AUTH_SERVICE_URL=http://127.0.0.1:8400/ \
FACTORY_HUB_INSECURE_COOKIES=1 $S/factory-hub > $S/ta.log 2>&1 &

# user 1 = me@x.se
curl -XPUT 127.0.0.1:8098/admin/services/factory-hub/users/1/roles/user
```

`ha.log` shows `service connected: key=factory-hub` once registration
worked. Stop the servers by PID afterwards; `pkill -f scratchpad/...` also
matches (and kills) the shell running it.

## Session

```bash
cd $S
loc=$(curl -s -c jar -b jar -o /dev/null -w '%{redirect_url}' 127.0.0.1:8400/login/oidc)
ret=$(python3 -c "import sys,urllib.parse as u;print(u.urlsplit(sys.argv[1]).query)" "$loc")
cb=$(curl -s -c jar -b jar -o /dev/null -w '%{redirect_url}' \
  --data-urlencode email=me@x.se --data-urlencode password=secretpw1 \
  --data-urlencode "return=$ret" 127.0.0.1:8099/oidc/login)
cb=$(curl -s -c jar -b jar -o /dev/null -w '%{redirect_url}' "$cb")
curl -s -c jar -b jar -o /dev/null -w '%{http_code} -> %{redirect_url}\n' "$cb"   # 303 -> /
```

`jar` now holds `factory_hub_session`.

## Flows worth driving

- `GET /healthz` → `ok`.
- `GET /login` → page with a "Sign in with homeauth" link to `/login/oidc`.
- Without the role grant, homeauth's own authorize page refuses access and
  never redirects back.
- With the grant: callback → 303 to `/`; `GET /` with the jar shows the email.
- Replaying the callback URL without the flow cookie → "cancelled or expired".
- `POST /logout` clears the session; `GET /` redirects to `/login` again.
- Dashboard launch (`/?homeauth_token=`) is covered by `TestDashboardLaunch`.

## Adding a feature

When you add domain routes, drive them here too. The house style: handlers
branch on the `HX-Request` header — render an HTML fragment for htmx (with
`hx-swap-oob` where a second region must update), otherwise a 303 redirect.
A screenshot you don't view proves nothing — actually load the page.
