# Auth

- homeauth (`AUTH_URL`, default `https://auth.factory-hub.kallsaby.se`) owns identity and this app's roles (`user`, `admin` in `internal/roles`).
- Every boot registers the service key, the full role list and `<AUTH_SERVICE_URL>/oidc/callback` via `POST /services/register`. It is a full sync.
- The issued secret is cached in `settings`. `AUTH_SERVICE_SECRET` only overrides it for recovery.
- Sign-in paths: OpenID Connect with PKCE (`/login/oidc` → `/oidc/callback`), and homeauth dashboard launch (`/?homeauth_token=` redeemed via `/services/verify`). Both end in `finishLogin`.
- Never parse homeauth tokens ourselves. Identity and roles come only from `house-auth-client`.
- Sign-in requires the `user` role. Roles are granted in homeauth's admin console. No local role admin.
- No password ever reaches this app.
