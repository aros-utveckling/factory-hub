PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE schema_version (version INTEGER PRIMARY KEY);
INSERT INTO schema_version VALUES(1);
INSERT INTO schema_version VALUES(2);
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
, breakdown_checklist TEXT NOT NULL DEFAULT '', next_epic_number INTEGER NOT NULL DEFAULT 1);
INSERT INTO projects VALUES(1,'snake','git@example.com:snake.git','main','unit and browser tests',2,2,'2026-12-18T12:00:00.000Z','',2);
CREATE TABLE requirements (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO requirements VALUES(1,1,1,'2026-12-18T12:00:00.000Z');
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
INSERT INTO requirement_versions VALUES(1,1,1,'approved','Moves','The snake moves.',3,'2026-12-18T12:00:00.000Z','user:1','2026-12-18T12:00:00.000Z','user:1');
CREATE TABLE tests (
    id              INTEGER PRIMARY KEY,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    number          INTEGER NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO tests VALUES(1,1,1,1);
CREATE TABLE test_versions (
    version_id  INTEGER NOT NULL REFERENCES requirement_versions(id),
    test_id     INTEGER NOT NULL REFERENCES tests(id),
    title       TEXT NOT NULL CHECK (title <> ''),
    how         TEXT NOT NULL CHECK (how <> ''),
    expected    TEXT NOT NULL CHECK (expected <> ''),
    automatic   INTEGER NOT NULL CHECK (automatic IN (0, 1)),
    PRIMARY KEY (version_id, test_id)
);
INSERT INTO test_versions VALUES(1,1,'Step','step once','head moved',1);
CREATE TABLE requirement_events (
    id              INTEGER PRIMARY KEY,
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    action          TEXT NOT NULL,      -- created, edited, approved, discarded, replaced, retired
    at              TEXT NOT NULL,
    who             TEXT NOT NULL
);
INSERT INTO requirement_events VALUES(1,1,1,'created','2026-12-18T12:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(2,1,1,'approved','2026-12-18T12:00:00.000Z','user:1');
CREATE TABLE workers (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE CHECK (name <> ''),
    token_hash       TEXT UNIQUE,
    created_at       TEXT NOT NULL,
    last_contact_at  TEXT NOT NULL DEFAULT ''
, claim_kinds TEXT NOT NULL DEFAULT '', kinds_reason TEXT NOT NULL DEFAULT '', kinds_until TEXT NOT NULL DEFAULT '');
INSERT INTO workers VALUES(1,'laptop','e5d2fcb85abba4090ce38247ee103599a7c6974fc3b774917dc604541f2a8561','2026-12-18T12:00:00.000Z','','write,plan,split,check','','');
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
INSERT INTO writing_sessions VALUES(1,1,1,'2026-12-18T12:00:00.000Z',NULL,'2026-12-18T12:00:00.000Z');
CREATE TABLE tasks (
    id               INTEGER PRIMARY KEY,
    kind             TEXT NOT NULL,
    project_id       INTEGER NOT NULL REFERENCES projects(id),
    session_id       INTEGER REFERENCES writing_sessions(id),
    state            TEXT NOT NULL CHECK (state IN ('waiting', 'ready', 'running', 'done', 'skipped', 'failed', 'cancelled')),
    priority         INTEGER NOT NULL DEFAULT 3 CHECK (priority BETWEEN 1 AND 5),
    failed_attempts  INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT NOT NULL
, epic_id INTEGER REFERENCES epics(id), round INTEGER NOT NULL DEFAULT 0, breakdown_id INTEGER REFERENCES breakdowns(id), title TEXT NOT NULL DEFAULT '', brief TEXT NOT NULL DEFAULT '', criteria TEXT NOT NULL DEFAULT '', tests TEXT NOT NULL DEFAULT '');
INSERT INTO tasks VALUES(1,'plan',1,NULL,'done',3,0,'2026-12-18T12:00:00.000Z',NULL,0,NULL,'','','','');
INSERT INTO tasks VALUES(2,'split',1,NULL,'done',3,0,'2026-12-18T12:00:00.000Z',1,1,NULL,'','','','');
INSERT INTO tasks VALUES(3,'check',1,NULL,'done',3,0,'2026-12-18T12:00:00.000Z',1,1,1,'','','','');
INSERT INTO tasks VALUES(4,'build',1,NULL,'ready',4,0,'2026-12-18T12:00:00.000Z',1,0,1,'Game logic','Write game.js','step works','T1');
INSERT INTO tasks VALUES(5,'build',1,NULL,'waiting',3,0,'2026-12-18T12:00:00.000Z',1,0,1,'Page','Write index.html','it shows','');
INSERT INTO tasks VALUES(6,'write',1,1,'running',3,0,'2026-12-18T12:00:00.000Z',NULL,0,NULL,'','','','');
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
INSERT INTO runs VALUES(1,1,1,'work','2026-12-18T12:00:00.000Z','2026-12-18T12:15:00.000Z','2026-12-18T12:00:00.000Z','success','planned','','35e98e0d35c1c84ee5b38ca8aeb08ef6e6a5aa1e90a38b93ed1aabd02603de65',200,'{"accepted":true,"run_id":1,"task_state":"done"}','','','','');
INSERT INTO runs VALUES(2,2,1,'work','2026-12-18T12:00:00.000Z','2026-12-18T12:15:00.000Z','2026-12-18T12:00:00.000Z','success','split','','7cddcc4c8578b1a1e3aaa64485048cfd934a2c2fcf00a7ce59ea1e98eabfc0d1',200,'{"accepted":true,"run_id":2,"task_state":"done"}','','','','');
INSERT INTO runs VALUES(3,3,1,'work','2026-12-18T12:00:00.000Z','2026-12-18T12:15:00.000Z','2026-12-18T12:00:00.000Z','success','checked','','c5b6b16a7ef06b5b8c012f11c833b78490600668588bdcf2cc10557b301b9459',200,'{"accepted":true,"run_id":3,"task_state":"done"}','','','','');
INSERT INTO runs VALUES(4,6,1,'work','2026-12-18T12:00:00.000Z','2026-12-18T12:15:00.000Z',NULL,'','','','',0,'','','','','');
CREATE TABLE task_events (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);
INSERT INTO task_events VALUES(1,1,'','ready','2026-12-18T12:00:00.000Z','user:1','created');
INSERT INTO task_events VALUES(2,1,'ready','running','2026-12-18T12:00:00.000Z','worker:1','run 1');
INSERT INTO task_events VALUES(3,1,'running','done','2026-12-18T12:00:00.000Z','worker:1','proposed 1 epics');
INSERT INTO task_events VALUES(4,2,'','waiting','2026-12-18T12:00:00.000Z','user:1','created');
INSERT INTO task_events VALUES(5,2,'waiting','ready','2026-12-18T12:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(6,2,'ready','running','2026-12-18T12:00:00.000Z','worker:1','run 2');
INSERT INTO task_events VALUES(7,2,'running','done','2026-12-18T12:00:00.000Z','worker:1','breakdown version 1');
INSERT INTO task_events VALUES(8,3,'','ready','2026-12-18T12:00:00.000Z','server','created');
INSERT INTO task_events VALUES(9,3,'ready','running','2026-12-18T12:00:00.000Z','worker:1','run 3');
INSERT INTO task_events VALUES(10,3,'running','done','2026-12-18T12:00:00.000Z','worker:1','check done');
INSERT INTO task_events VALUES(11,4,'','ready','2026-12-18T12:00:00.000Z','server','created');
INSERT INTO task_events VALUES(12,5,'','waiting','2026-12-18T12:00:00.000Z','server','created');
INSERT INTO task_events VALUES(13,6,'','ready','2026-12-18T12:00:00.000Z','user:1','created');
INSERT INTO task_events VALUES(14,6,'ready','running','2026-12-18T12:00:00.000Z','worker:1','run 4');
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
INSERT INTO messages VALUES(1,1,'human','user:1','Add a score.','2026-12-18T12:00:00.000Z',4,NULL);
CREATE TABLE epics (
    id              INTEGER PRIMARY KEY,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    number          INTEGER NOT NULL,
    state           TEXT NOT NULL CHECK (state IN ('proposed', 'approved', 'rejected', 'active', 'paused', 'review', 'accepted', 'done', 'cancelled')),
    goal            TEXT NOT NULL CHECK (goal <> ''),
    criteria        TEXT NOT NULL CHECK (criteria <> ''),
    test_note       TEXT NOT NULL CHECK (test_note <> ''),
    priority        INTEGER NOT NULL CHECK (priority BETWEEN 1 AND 5),
    branch          TEXT NOT NULL CHECK (branch <> ''),
    plan_task_id    INTEGER REFERENCES tasks(id),
    rounds_allowed  INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL,
    UNIQUE (project_id, number),
    UNIQUE (project_id, branch)
);
INSERT INTO epics VALUES(1,1,1,'active','Playable snake','It plays','unit tests',3,'epic/1-playable-snake',1,5,'2026-12-18T12:00:00.000Z');
CREATE TABLE epic_requirements (
    epic_id         INTEGER NOT NULL REFERENCES epics(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (epic_id, requirement_id)
);
INSERT INTO epic_requirements VALUES(1,1,1);
CREATE TABLE epic_dependencies (
    epic_id     INTEGER NOT NULL REFERENCES epics(id),
    depends_on  INTEGER NOT NULL REFERENCES epics(id),
    PRIMARY KEY (epic_id, depends_on)
);
CREATE TABLE epic_events (
    id          INTEGER PRIMARY KEY,
    epic_id     INTEGER NOT NULL REFERENCES epics(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);
INSERT INTO epic_events VALUES(1,1,'','proposed','2026-12-18T12:00:00.000Z','worker:1','created');
INSERT INTO epic_events VALUES(2,1,'proposed','approved','2026-12-18T12:00:00.000Z','user:1','');
INSERT INTO epic_events VALUES(3,1,'approved','active','2026-12-18T12:00:00.000Z','server','the check found nothing blocking');
CREATE TABLE task_dependencies (
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    depends_on  INTEGER NOT NULL REFERENCES tasks(id),
    PRIMARY KEY (task_id, depends_on)
);
INSERT INTO task_dependencies VALUES(5,4);
CREATE TABLE task_capabilities (
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    capability  TEXT NOT NULL,
    PRIMARY KEY (task_id, capability)
);
CREATE TABLE plan_requirements (
    task_id         INTEGER NOT NULL REFERENCES tasks(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    PRIMARY KEY (task_id, requirement_id)
);
INSERT INTO plan_requirements VALUES(1,1);
CREATE TABLE run_versions (
    run_id          INTEGER NOT NULL REFERENCES runs(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (run_id, requirement_id)
);
INSERT INTO run_versions VALUES(1,1,1);
CREATE TABLE plan_reasons (
    task_id         INTEGER NOT NULL REFERENCES tasks(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    reason          TEXT NOT NULL CHECK (reason <> ''),
    at              TEXT NOT NULL,
    PRIMARY KEY (task_id, requirement_id)
);
CREATE TABLE breakdowns (
    id             INTEGER PRIMARY KEY,
    epic_id        INTEGER NOT NULL REFERENCES epics(id),
    version        INTEGER NOT NULL,
    split_task_id  INTEGER NOT NULL REFERENCES tasks(id),
    approach       TEXT NOT NULL CHECK (approach <> ''),
    created_at     TEXT NOT NULL,
    UNIQUE (epic_id, version)
);
INSERT INTO breakdowns VALUES(1,1,1,2,'One page, plain scripts.','2026-12-18T12:00:00.000Z');
CREATE TABLE breakdown_drafts (
    id            INTEGER PRIMARY KEY,
    breakdown_id  INTEGER NOT NULL REFERENCES breakdowns(id),
    key           TEXT NOT NULL CHECK (key <> ''),
    title         TEXT NOT NULL CHECK (title <> ''),
    brief         TEXT NOT NULL CHECK (brief <> ''),
    criteria      TEXT NOT NULL CHECK (criteria <> ''),
    tests         TEXT NOT NULL DEFAULT '',
    priority      INTEGER NOT NULL CHECK (priority BETWEEN 1 AND 5),
    task_id       INTEGER REFERENCES tasks(id),
    UNIQUE (breakdown_id, key)
);
INSERT INTO breakdown_drafts VALUES(1,1,'D1','Game logic','Write game.js','step works','T1',4,4);
INSERT INTO breakdown_drafts VALUES(2,1,'D2','Page','Write index.html','it shows','',3,5);
CREATE TABLE draft_dependencies (
    draft_id    INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    depends_on  INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    PRIMARY KEY (draft_id, depends_on)
);
INSERT INTO draft_dependencies VALUES(2,1);
CREATE TABLE draft_capabilities (
    draft_id    INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    capability  TEXT NOT NULL,
    PRIMARY KEY (draft_id, capability)
);
CREATE TABLE findings (
    id             INTEGER PRIMARY KEY,
    epic_id        INTEGER NOT NULL REFERENCES epics(id),
    number         INTEGER NOT NULL,
    breakdown_id   INTEGER NOT NULL REFERENCES breakdowns(id),
    check_task_id  INTEGER NOT NULL REFERENCES tasks(id),
    blocking       INTEGER NOT NULL CHECK (blocking IN (0, 1)),
    draft_key      TEXT NOT NULL DEFAULT '',
    text           TEXT NOT NULL CHECK (text <> ''),
    created_at     TEXT NOT NULL,
    UNIQUE (epic_id, number)
);
CREATE TABLE finding_answers (
    finding_id    INTEGER NOT NULL REFERENCES findings(id),
    breakdown_id  INTEGER NOT NULL REFERENCES breakdowns(id),
    answer        TEXT NOT NULL CHECK (answer <> ''),
    PRIMARY KEY (finding_id, breakdown_id)
);
CREATE TABLE finding_verdicts (
    finding_id     INTEGER NOT NULL REFERENCES findings(id),
    check_task_id  INTEGER NOT NULL REFERENCES tasks(id),
    solved         INTEGER NOT NULL CHECK (solved IN (0, 1)),
    note           TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (finding_id, check_task_id)
);
CREATE UNIQUE INDEX requirement_one_draft ON requirement_versions(requirement_id) WHERE state = 'draft';
CREATE UNIQUE INDEX requirement_one_approved ON requirement_versions(requirement_id) WHERE state = 'approved';
CREATE UNIQUE INDEX session_one_open_per_project ON writing_sessions(project_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX session_one_open_per_worker ON writing_sessions(worker_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX task_one_open_per_session ON tasks(session_id) WHERE state NOT IN ('done', 'cancelled');
CREATE UNIQUE INDEX run_one_lease_per_task ON runs(task_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX run_one_lease_per_worker_slot ON runs(worker_id, slot) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX task_one_open_plan ON tasks(project_id) WHERE kind = 'plan' AND state NOT IN ('done', 'cancelled');
CREATE UNIQUE INDEX task_one_open_breakdown ON tasks(epic_id) WHERE kind IN ('split', 'check') AND state NOT IN ('done', 'cancelled');
COMMIT;
