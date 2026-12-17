# Login

Two ways in. Both end in `finishLogin`, which needs the `user` role.

```mermaid
sequenceDiagram
  Browser->>App: GET /login/oidc
  App->>Homeauth: redirect (PKCE)
  Homeauth->>App: GET /oidc/callback?code
  App->>Browser: session cookie
```

```mermaid
sequenceDiagram
  Homeauth->>App: GET /?homeauth_token
  App->>Homeauth: POST /services/verify
  App->>Browser: session cookie
```

Roles are granted in homeauth's admin console, not here.
