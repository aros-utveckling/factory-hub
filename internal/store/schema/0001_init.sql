-- Users known to factory-hub, keyed by homeauth's numeric user ID (the JWT
-- "sub" claim). homeauth owns identity and this service's own roles (see
-- internal/auth); this table is a plain cache of every identity homeauth has
-- verified for us, refreshed on every login. Email is best-effort display
-- metadata for admin convenience — never consulted for access control.
CREATE TABLE users (
    id             INTEGER PRIMARY KEY,          -- homeauth numeric user ID
    email          TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,                -- RFC3339 UTC
    last_login_at  TEXT NOT NULL DEFAULT ''      -- RFC3339 UTC
);

-- App-level configuration. Everything cmpy would keep in JSON files at its
-- data root lives here instead; only bootstrap settings needed before the
-- DB is open (data dir, listen addresses, homeauth URL) are env vars.
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL                 -- RFC3339 UTC
);
