PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE schema_version (version INTEGER PRIMARY KEY);
INSERT INTO schema_version VALUES(1);
CREATE TABLE users (
    id             INTEGER PRIMARY KEY,          -- homeauth numeric user ID
    email          TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,                -- RFC3339 UTC
    last_login_at  TEXT NOT NULL DEFAULT ''      -- RFC3339 UTC
);
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL                 -- RFC3339 UTC
);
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
INSERT INTO projects VALUES(1,'game','git@example.com:game.git','main','unit tests',3,3,'2026-12-18T10:10:16.506Z');
CREATE TABLE requirements (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO requirements VALUES(1,1,1,'2026-12-18T10:10:16.507Z');
INSERT INTO requirements VALUES(2,1,2,'2026-12-18T10:10:16.507Z');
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
INSERT INTO requirement_versions VALUES(1,1,1,'approved','Save game','The game can be saved.',4,'2026-12-18T10:10:16.507Z','user:1','2026-12-18T10:10:16.507Z','user:1');
INSERT INTO requirement_versions VALUES(2,2,1,'draft','Menu','A start menu.',2,'2026-12-18T10:10:16.507Z','user:1','2026-12-18T10:10:16.507Z','user:1');
CREATE TABLE tests (
    id              INTEGER PRIMARY KEY,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    number          INTEGER NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO tests VALUES(1,1,1,1);
INSERT INTO tests VALUES(2,1,2,2);
CREATE TABLE test_versions (
    version_id  INTEGER NOT NULL REFERENCES requirement_versions(id),
    test_id     INTEGER NOT NULL REFERENCES tests(id),
    title       TEXT NOT NULL CHECK (title <> ''),
    how         TEXT NOT NULL CHECK (how <> ''),
    expected    TEXT NOT NULL CHECK (expected <> ''),
    automatic   INTEGER NOT NULL CHECK (automatic IN (0, 1)),
    PRIMARY KEY (version_id, test_id)
);
INSERT INTO test_versions VALUES(1,1,'Saves','save and load','same state',1);
INSERT INTO test_versions VALUES(2,2,'Menu shows','start','menu',0);
CREATE TABLE requirement_events (
    id              INTEGER PRIMARY KEY,
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    action          TEXT NOT NULL,      -- created, edited, approved, discarded, replaced, retired
    at              TEXT NOT NULL,
    who             TEXT NOT NULL
);
INSERT INTO requirement_events VALUES(1,1,1,'created','2026-12-18T10:10:16.507Z','user:1');
INSERT INTO requirement_events VALUES(2,1,1,'approved','2026-12-18T10:10:16.507Z','user:1');
INSERT INTO requirement_events VALUES(3,2,2,'created','2026-12-18T10:10:16.507Z','user:1');
CREATE TABLE workers (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE CHECK (name <> ''),
    token_hash       TEXT UNIQUE,
    created_at       TEXT NOT NULL,
    last_contact_at  TEXT NOT NULL DEFAULT ''
);
INSERT INTO workers VALUES(1,'laptop','14aa75042db2601a32989d3bee0b98143cba84d2232fec8d80090fc4e891acdc','2026-12-18T10:10:16.508Z','');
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
INSERT INTO worker_projects VALUES(1,1);
CREATE TABLE writing_sessions (
    id                INTEGER PRIMARY KEY,
    project_id        INTEGER NOT NULL REFERENCES projects(id),
    worker_id         INTEGER NOT NULL REFERENCES workers(id),
    opened_at         TEXT NOT NULL,
    closed_at         TEXT,
    last_activity_at  TEXT NOT NULL
);
INSERT INTO writing_sessions VALUES(1,1,1,'2026-12-18T10:10:16.508Z',NULL,'2026-12-18T10:10:16.509Z');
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
INSERT INTO tasks VALUES(1,'write',1,1,'running',3,0,'2026-12-18T10:10:16.508Z');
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
INSERT INTO runs VALUES(1,1,1,'work','2026-12-18T10:10:16.509Z','2026-12-18T10:25:16.509Z',NULL,'','','','',0,'','','','','');
CREATE TABLE task_events (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);
INSERT INTO task_events VALUES(1,1,'','ready','2026-12-18T10:10:16.508Z','user:1','created');
INSERT INTO task_events VALUES(2,1,'ready','running','2026-12-18T10:10:16.509Z','worker:1','run 1');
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
INSERT INTO messages VALUES(1,1,'human','user:1','Add a pause menu.','2026-12-18T10:10:16.508Z',1,NULL);
CREATE UNIQUE INDEX requirement_one_draft ON requirement_versions(requirement_id) WHERE state = 'draft';
CREATE UNIQUE INDEX requirement_one_approved ON requirement_versions(requirement_id) WHERE state = 'approved';
CREATE UNIQUE INDEX session_one_open_per_project ON writing_sessions(project_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX session_one_open_per_worker ON writing_sessions(worker_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX task_one_open_per_session ON tasks(session_id) WHERE state NOT IN ('done', 'cancelled');
CREATE UNIQUE INDEX run_one_lease_per_task ON runs(task_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX run_one_lease_per_worker_slot ON runs(worker_id, slot) WHERE ended_at IS NULL;
COMMIT;
