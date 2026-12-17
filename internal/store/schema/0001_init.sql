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

-- Times below are UTC text in the fixed-width form 2006-01-02T15:04:05.000Z,
-- so they sort as text. "Who" columns hold an actor: user:<id>,
-- worker:<id> or server.

-- A project is one thing being built, in one git repo (TQ-39). Requirement
-- and test numbers come from the counters here, so they are never reused.
CREATE TABLE projects (
    id                       INTEGER PRIMARY KEY,
    name                     TEXT NOT NULL CHECK (name <> ''),
    repo_url                 TEXT NOT NULL CHECK (repo_url <> ''),
    base_branch              TEXT NOT NULL CHECK (base_branch <> ''),
    test_approach            TEXT NOT NULL CHECK (test_approach <> ''),
    next_requirement_number  INTEGER NOT NULL DEFAULT 1,
    next_test_number         INTEGER NOT NULL DEFAULT 1,
    created_at               TEXT NOT NULL
);

CREATE TABLE requirements (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (project_id, number)
);

-- One row per version. A version includes its tests (test_versions).
CREATE TABLE requirement_versions (
    id              INTEGER PRIMARY KEY,
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version         INTEGER NOT NULL,
    state           TEXT NOT NULL CHECK (state IN ('draft', 'approved', 'discarded', 'replaced', 'retired')),
    title           TEXT NOT NULL CHECK (title <> ''),
    body            TEXT NOT NULL CHECK (body <> ''),
    priority        INTEGER NOT NULL CHECK (priority BETWEEN 1 AND 5),
    created_at      TEXT NOT NULL,
    created_by      TEXT NOT NULL,
    updated_at      TEXT NOT NULL,
    updated_by      TEXT NOT NULL,
    UNIQUE (requirement_id, version)
);
CREATE UNIQUE INDEX requirement_one_draft ON requirement_versions(requirement_id) WHERE state = 'draft';
CREATE UNIQUE INDEX requirement_one_approved ON requirement_versions(requirement_id) WHERE state = 'approved';

-- A test keeps its number across versions; its text lives per version.
CREATE TABLE tests (
    id              INTEGER PRIMARY KEY,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    number          INTEGER NOT NULL,
    UNIQUE (project_id, number)
);

CREATE TABLE test_versions (
    version_id  INTEGER NOT NULL REFERENCES requirement_versions(id),
    test_id     INTEGER NOT NULL REFERENCES tests(id),
    title       TEXT NOT NULL CHECK (title <> ''),
    how         TEXT NOT NULL CHECK (how <> ''),
    expected    TEXT NOT NULL CHECK (expected <> ''),
    automatic   INTEGER NOT NULL CHECK (automatic IN (0, 1)),
    PRIMARY KEY (version_id, test_id)
);

-- History of requirement changes. Only ever inserted into.
CREATE TABLE requirement_events (
    id              INTEGER PRIMARY KEY,
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    action          TEXT NOT NULL,      -- created, edited, approved, discarded, replaced, retired
    at              TEXT NOT NULL,
    who             TEXT NOT NULL
);

-- Workers call the server with a bearer token. Only its SHA-256 is kept;
-- NULL means revoked.
CREATE TABLE workers (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE CHECK (name <> ''),
    token_hash       TEXT UNIQUE,
    created_at       TEXT NOT NULL,
    last_contact_at  TEXT NOT NULL DEFAULT ''
);

-- The one list of capabilities the human keeps (TQ-38).
CREATE TABLE capabilities (
    name  TEXT PRIMARY KEY CHECK (name <> '')
);

CREATE TABLE worker_capabilities (
    worker_id   INTEGER NOT NULL REFERENCES workers(id),
    capability  TEXT NOT NULL REFERENCES capabilities(name),
    PRIMARY KEY (worker_id, capability)
);

CREATE TABLE worker_projects (
    worker_id   INTEGER NOT NULL REFERENCES workers(id),
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    PRIMARY KEY (worker_id, project_id)
);

-- A writing session: a conversation with one allocated worker. Closing
-- sets closed_at; reopening clears it and keeps the same conversation.
CREATE TABLE writing_sessions (
    id                INTEGER PRIMARY KEY,
    project_id        INTEGER NOT NULL REFERENCES projects(id),
    worker_id         INTEGER NOT NULL REFERENCES workers(id),
    opened_at         TEXT NOT NULL,
    closed_at         TEXT,
    last_activity_at  TEXT NOT NULL
);
-- RQ-20: at most one open session per project and per worker.
CREATE UNIQUE INDEX session_one_open_per_project ON writing_sessions(project_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX session_one_open_per_worker ON writing_sessions(worker_id) WHERE closed_at IS NULL;

-- Any kind of task. Kind-specific links are nullable columns: session_id
-- for write tasks; later kinds add their own.
CREATE TABLE tasks (
    id               INTEGER PRIMARY KEY,
    kind             TEXT NOT NULL,
    project_id       INTEGER NOT NULL REFERENCES projects(id),
    session_id       INTEGER REFERENCES writing_sessions(id),
    state            TEXT NOT NULL CHECK (state IN ('waiting', 'ready', 'running', 'done', 'skipped', 'failed', 'cancelled')),
    priority         INTEGER NOT NULL DEFAULT 3 CHECK (priority BETWEEN 1 AND 5),
    failed_attempts  INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT NOT NULL
);
-- RQ-21: one write task per session that is not done or cancelled.
CREATE UNIQUE INDEX task_one_open_per_session ON tasks(session_id) WHERE state NOT IN ('done', 'cancelled');

-- One attempt at a task. The lease is active while ended_at IS NULL.
-- slot is "test" for test tasks and "work" for every other kind (TQ-12).
CREATE TABLE runs (
    id               INTEGER PRIMARY KEY,
    task_id          INTEGER NOT NULL REFERENCES tasks(id),
    worker_id        INTEGER NOT NULL REFERENCES workers(id),
    slot             TEXT NOT NULL CHECK (slot IN ('test', 'work')),
    started_at       TEXT NOT NULL,
    lease_end        TEXT NOT NULL,
    ended_at         TEXT,
    outcome          TEXT NOT NULL DEFAULT '' CHECK (outcome IN ('', 'success', 'failure', 'expired', 'cancelled', 'moved', 'given_back')),
    summary          TEXT NOT NULL DEFAULT '',
    commit_sha       TEXT NOT NULL DEFAULT '',
    report_hash      TEXT NOT NULL DEFAULT '',  -- SHA-256 of the accepted report
    report_status    INTEGER NOT NULL DEFAULT 0,
    report_response  TEXT NOT NULL DEFAULT '',  -- the answer given, repeated for a resent report (TQ-22)
    late_at          TEXT NOT NULL DEFAULT '',  -- a report that came after the lease ended (TQ-21)
    late_report      TEXT NOT NULL DEFAULT '',
    give_back_reason TEXT NOT NULL DEFAULT '',  -- why the worker gave the task back (TQ-61)
    available_at     TEXT NOT NULL DEFAULT ''   -- when it said it can work again, if it did
);
-- TQ-11: one lease per task. TQ-12: one lease per worker and slot.
CREATE UNIQUE INDEX run_one_lease_per_task ON runs(task_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX run_one_lease_per_worker_slot ON runs(worker_id, slot) WHERE ended_at IS NULL;

-- Task state history. Only ever inserted into.
CREATE TABLE task_events (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);

-- Messages in a writing session. A human message records the run that
-- first received it; a worker message records the run that wrote it.
CREATE TABLE messages (
    id               INTEGER PRIMARY KEY,
    session_id       INTEGER NOT NULL REFERENCES writing_sessions(id),
    author           TEXT NOT NULL CHECK (author IN ('human', 'worker')),
    who              TEXT NOT NULL,
    body             TEXT NOT NULL CHECK (body <> ''),
    created_at       TEXT NOT NULL,
    received_by_run  INTEGER REFERENCES runs(id),
    written_by_run   INTEGER REFERENCES runs(id)
);
