PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE schema_version (version INTEGER PRIMARY KEY);
INSERT INTO schema_version VALUES(1);
INSERT INTO schema_version VALUES(2);
INSERT INTO schema_version VALUES(3);
INSERT INTO schema_version VALUES(4);
CREATE TABLE users (
    id             INTEGER PRIMARY KEY,          -- homeauth numeric user ID
    email          TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,                -- RFC3339 UTC
    last_login_at  TEXT NOT NULL DEFAULT ''      -- RFC3339 UTC
);
INSERT INTO users VALUES(42,'alice@example.com','2026-12-19T09:51:54Z','2026-12-19T09:51:54Z');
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
, breakdown_checklist TEXT NOT NULL DEFAULT '', next_epic_number INTEGER NOT NULL DEFAULT 1, test_command TEXT NOT NULL DEFAULT '');
INSERT INTO projects VALUES(1,'p','git@example.com:p','main','unit tests',4,4,'2026-12-01T09:00:00.000Z','',3,'npm test');
CREATE TABLE requirements (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO requirements VALUES(1,1,1,'2026-12-01T09:00:00.000Z');
INSERT INTO requirements VALUES(2,1,2,'2026-12-01T09:00:00.000Z');
INSERT INTO requirements VALUES(3,1,3,'2026-12-01T09:00:00.000Z');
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
INSERT INTO requirement_versions VALUES(1,1,1,'approved','Snake moves','Snake moves text',3,'2026-12-01T09:00:00.000Z','user:1','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_versions VALUES(2,2,1,'approved','Looks','It looks good',2,'2026-12-01T09:00:00.000Z','user:1','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_versions VALUES(3,3,1,'approved','Food','Food text',3,'2026-12-01T09:00:00.000Z','user:1','2026-12-01T09:00:00.000Z','user:1');
CREATE TABLE tests (
    id              INTEGER PRIMARY KEY,
    project_id      INTEGER NOT NULL REFERENCES projects(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    number          INTEGER NOT NULL,
    UNIQUE (project_id, number)
);
INSERT INTO tests VALUES(1,1,1,1);
INSERT INTO tests VALUES(2,1,2,2);
INSERT INTO tests VALUES(3,1,3,3);
CREATE TABLE test_versions (
    version_id  INTEGER NOT NULL REFERENCES requirement_versions(id),
    test_id     INTEGER NOT NULL REFERENCES tests(id),
    title       TEXT NOT NULL CHECK (title <> ''),
    how         TEXT NOT NULL CHECK (how <> ''),
    expected    TEXT NOT NULL CHECK (expected <> ''),
    automatic   INTEGER NOT NULL CHECK (automatic IN (0, 1)),
    PRIMARY KEY (version_id, test_id)
);
INSERT INTO test_versions VALUES(1,1,'Check Snake moves','run it','it works',1);
INSERT INTO test_versions VALUES(2,2,'Look at it','open it','nice',0);
INSERT INTO test_versions VALUES(3,3,'Check Food','run it','it works',1);
CREATE TABLE requirement_events (
    id              INTEGER PRIMARY KEY,
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    action          TEXT NOT NULL,      -- created, edited, approved, discarded, replaced, retired
    at              TEXT NOT NULL,
    who             TEXT NOT NULL
);
INSERT INTO requirement_events VALUES(1,1,1,'created','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(2,1,1,'approved','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(3,2,2,'created','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(4,2,2,'approved','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(5,3,3,'created','2026-12-01T09:00:00.000Z','user:1');
INSERT INTO requirement_events VALUES(6,3,3,'approved','2026-12-01T09:00:00.000Z','user:1');
CREATE TABLE workers (
    id               INTEGER PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE CHECK (name <> ''),
    token_hash       TEXT UNIQUE,
    created_at       TEXT NOT NULL,
    last_contact_at  TEXT NOT NULL DEFAULT ''
, claim_kinds TEXT NOT NULL DEFAULT '', kinds_reason TEXT NOT NULL DEFAULT '', kinds_until TEXT NOT NULL DEFAULT '');
INSERT INTO workers VALUES(1,'W','674f998ff276d068696c4922f83705a4bc8a6b03e625b4a6376b6bb15f405c30','2026-12-01T09:00:00.000Z','2026-12-01T09:00:00.000Z','write,plan,split,check,build,merge','','');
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
CREATE TABLE tasks (
    id               INTEGER PRIMARY KEY,
    kind             TEXT NOT NULL,
    project_id       INTEGER NOT NULL REFERENCES projects(id),
    session_id       INTEGER REFERENCES writing_sessions(id),
    state            TEXT NOT NULL CHECK (state IN ('waiting', 'ready', 'running', 'done', 'skipped', 'failed', 'cancelled')),
    priority         INTEGER NOT NULL DEFAULT 3 CHECK (priority BETWEEN 1 AND 5),
    failed_attempts  INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT NOT NULL
, epic_id INTEGER REFERENCES epics(id), round INTEGER NOT NULL DEFAULT 0, breakdown_id INTEGER REFERENCES breakdowns(id), title TEXT NOT NULL DEFAULT '', brief TEXT NOT NULL DEFAULT '', criteria TEXT NOT NULL DEFAULT '', tests TEXT NOT NULL DEFAULT '', cycle INTEGER NOT NULL DEFAULT 1);
INSERT INTO tasks VALUES(1,'plan',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',NULL,0,NULL,'','','','',1);
INSERT INTO tasks VALUES(2,'split',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',1,1,NULL,'','','','',1);
INSERT INTO tasks VALUES(3,'check',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',1,1,1,'','','','',1);
INSERT INTO tasks VALUES(4,'build',1,NULL,'done',4,0,'2026-12-01T09:00:00.000Z',1,0,1,'Skeleton','Make it run','It starts','T1 start test',1);
INSERT INTO tasks VALUES(5,'build',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',1,0,1,'Saving','Save state','State survives','T2 save test',1);
INSERT INTO tasks VALUES(6,'build',1,NULL,'done',2,0,'2026-12-01T09:00:00.000Z',1,0,1,'Menu','Add a menu','Menu shows','',1);
INSERT INTO tasks VALUES(7,'merge',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',1,0,NULL,'','','','',1);
INSERT INTO tasks VALUES(8,'plan',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',NULL,0,NULL,'','','','',1);
INSERT INTO tasks VALUES(9,'split',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',2,1,NULL,'','','','',1);
INSERT INTO tasks VALUES(10,'check',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',2,1,2,'','','','',1);
INSERT INTO tasks VALUES(11,'build',1,NULL,'done',4,0,'2026-12-01T09:00:00.000Z',2,0,2,'Skeleton','Make it run','It starts','T1 start test',1);
INSERT INTO tasks VALUES(12,'build',1,NULL,'done',3,0,'2026-12-01T09:00:00.000Z',2,0,2,'Saving','Save state','State survives','T2 save test',1);
INSERT INTO tasks VALUES(13,'build',1,NULL,'done',2,0,'2026-12-01T09:00:00.000Z',2,0,2,'Menu','Add a menu','Menu shows','',1);
INSERT INTO tasks VALUES(14,'plan',1,NULL,'running',3,0,'2026-12-01T09:00:00.000Z',NULL,0,NULL,'','','','',1);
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
, skip_reason TEXT NOT NULL DEFAULT '', try_steps TEXT NOT NULL DEFAULT '');
INSERT INTO runs VALUES(1,1,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','planned','','87c8433748e90b8c4a581ebef694298598f8579c653b030929e1c817c515686c',200,'{"accepted":true,"run_id":1,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(2,2,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','split','','1dbcd46b3b16d4d99f50c985e0c3fcd0ad7391d24a317dca4de93d0a6fb46b31',200,'{"accepted":true,"run_id":2,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(3,3,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','checked','','c5b6b16a7ef06b5b8c012f11c833b78490600668588bdcf2cc10557b301b9459',200,'{"accepted":true,"run_id":3,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(4,4,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','aaaaaaaa1','f66ef9937d25f24d694cfb6a96000659a6ddffd19ddeac7dffeb24f80c34e465',200,'{"accepted":true,"run_id":4,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(5,5,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','bbbbbbbb1','4ed9a9f8d9aa227667d7c696a9e3d7707d34f9498b7c1c137965e1b046c4cb95',200,'{"accepted":true,"run_id":5,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(6,6,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','cccccccc1','889057fb987f6bdb54a6825b27e4c601b7f7981fa4a8efb1507133aefebc9de2',200,'{"accepted":true,"run_id":6,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(7,7,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','merged','ffff0001','306271dfdf0266789bf6b1c93964ec0bb8fdae427d68ff102e7c79c5532ae740',200,'{"accepted":true,"run_id":7,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(8,8,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','planned','','f3c7df35ab804e6dc431eb982371ddf5b2ce2e6d41dfc68e5005ebea2d186721',200,'{"accepted":true,"run_id":8,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(9,9,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','split','','1dbcd46b3b16d4d99f50c985e0c3fcd0ad7391d24a317dca4de93d0a6fb46b31',200,'{"accepted":true,"run_id":9,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(10,10,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','checked','','c5b6b16a7ef06b5b8c012f11c833b78490600668588bdcf2cc10557b301b9459',200,'{"accepted":true,"run_id":10,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(11,11,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','aaaaaaaa2','53d95dbf5eb410b0b495343d96de4e4283b02fa0745dbe1d61432f468f8df3f0',200,'{"accepted":true,"run_id":11,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(12,12,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','bbbbbbbb2','9f6ff7ae50179df9772efc7cef4b0b29c2e22a067c81d26bab1f45b318765ebd',200,'{"accepted":true,"run_id":12,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(13,13,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z','2026-12-01T09:00:00.000Z','success','built','cccccccc2','cc846006aa02a01dd7a33d73a81041468e7a045c16eff7e419fb273af3d77ce4',200,'{"accepted":true,"run_id":13,"task_state":"done"}','','','','','','');
INSERT INTO runs VALUES(14,14,1,'work','2026-12-01T09:00:00.000Z','2026-12-01T09:15:00.000Z',NULL,'','','','',0,'','','','','','','');
CREATE TABLE task_events (
    id          INTEGER PRIMARY KEY,
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);
INSERT INTO task_events VALUES(1,1,'','ready','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(2,1,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 1');
INSERT INTO task_events VALUES(3,1,'running','done','2026-12-01T09:00:00.000Z','worker:1','proposed 1 epics');
INSERT INTO task_events VALUES(4,2,'','waiting','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(5,2,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(6,2,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 2');
INSERT INTO task_events VALUES(7,2,'running','done','2026-12-01T09:00:00.000Z','worker:1','breakdown version 1');
INSERT INTO task_events VALUES(8,3,'','ready','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(9,3,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 3');
INSERT INTO task_events VALUES(10,3,'running','done','2026-12-01T09:00:00.000Z','worker:1','check done');
INSERT INTO task_events VALUES(11,4,'','ready','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(12,5,'','waiting','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(13,6,'','waiting','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(14,4,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 4');
INSERT INTO task_events VALUES(15,4,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 4 succeeded');
INSERT INTO task_events VALUES(16,5,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(17,6,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(18,5,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 5');
INSERT INTO task_events VALUES(19,5,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 5 succeeded');
INSERT INTO task_events VALUES(20,6,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 6');
INSERT INTO task_events VALUES(21,6,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 6 succeeded');
INSERT INTO task_events VALUES(22,7,'','ready','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(23,7,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 7');
INSERT INTO task_events VALUES(24,7,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 7 merged ffff0001');
INSERT INTO task_events VALUES(25,8,'','ready','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(26,8,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 8');
INSERT INTO task_events VALUES(27,8,'running','done','2026-12-01T09:00:00.000Z','worker:1','proposed 1 epics');
INSERT INTO task_events VALUES(28,9,'','waiting','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(29,9,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(30,9,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 9');
INSERT INTO task_events VALUES(31,9,'running','done','2026-12-01T09:00:00.000Z','worker:1','breakdown version 1');
INSERT INTO task_events VALUES(32,10,'','ready','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(33,10,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 10');
INSERT INTO task_events VALUES(34,10,'running','done','2026-12-01T09:00:00.000Z','worker:1','check done');
INSERT INTO task_events VALUES(35,11,'','ready','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(36,12,'','waiting','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(37,13,'','waiting','2026-12-01T09:00:00.000Z','server','created');
INSERT INTO task_events VALUES(38,11,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 11');
INSERT INTO task_events VALUES(39,11,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 11 succeeded');
INSERT INTO task_events VALUES(40,12,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(41,13,'waiting','ready','2026-12-01T09:00:00.000Z','server','dependencies finished');
INSERT INTO task_events VALUES(42,12,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 12');
INSERT INTO task_events VALUES(43,12,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 12 succeeded');
INSERT INTO task_events VALUES(44,13,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 13');
INSERT INTO task_events VALUES(45,13,'running','done','2026-12-01T09:00:00.000Z','worker:1','run 13 succeeded');
INSERT INTO task_events VALUES(46,14,'','ready','2026-12-01T09:00:00.000Z','user:42','created');
INSERT INTO task_events VALUES(47,14,'ready','running','2026-12-01T09:00:00.000Z','worker:1','run 14');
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
    created_at      TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', cycle INTEGER NOT NULL DEFAULT 1, accepted_commit TEXT NOT NULL DEFAULT '',
    UNIQUE (project_id, number),
    UNIQUE (project_id, branch)
);
INSERT INTO epics VALUES(1,1,1,'done','Snake moves','Snake moves works','unit tests',3,'epic/1-snake-moves',1,5,'2026-12-01T09:00:00.000Z','Snake moves',1,'cccccccc1');
INSERT INTO epics VALUES(2,1,2,'review','Food','Food works','unit tests',3,'epic/2-food',8,5,'2026-12-01T09:00:00.000Z','Food',1,'');
CREATE TABLE epic_requirements (
    epic_id         INTEGER NOT NULL REFERENCES epics(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (epic_id, requirement_id)
);
INSERT INTO epic_requirements VALUES(1,1,1);
INSERT INTO epic_requirements VALUES(2,3,3);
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
INSERT INTO epic_events VALUES(1,1,'','proposed','2026-12-01T09:00:00.000Z','worker:1','created');
INSERT INTO epic_events VALUES(2,1,'proposed','approved','2026-12-01T09:00:00.000Z','user:42','');
INSERT INTO epic_events VALUES(3,1,'approved','active','2026-12-01T09:00:00.000Z','server','the check found nothing blocking');
INSERT INTO epic_events VALUES(4,1,'active','review','2026-12-01T09:00:00.000Z','server','all its work is finished');
INSERT INTO epic_events VALUES(5,1,'review','accepted','2026-12-01T09:00:00.000Z','user:42','accepted commit cccccccc1');
INSERT INTO epic_events VALUES(6,1,'accepted','done','2026-12-01T09:00:00.000Z','server','merged as ffff0001');
INSERT INTO epic_events VALUES(7,2,'','proposed','2026-12-01T09:00:00.000Z','worker:1','created');
INSERT INTO epic_events VALUES(8,2,'proposed','approved','2026-12-01T09:00:00.000Z','user:42','');
INSERT INTO epic_events VALUES(9,2,'approved','active','2026-12-01T09:00:00.000Z','server','the check found nothing blocking');
INSERT INTO epic_events VALUES(10,2,'active','review','2026-12-01T09:00:00.000Z','server','all its work is finished');
CREATE TABLE task_dependencies (
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    depends_on  INTEGER NOT NULL REFERENCES tasks(id),
    PRIMARY KEY (task_id, depends_on)
);
INSERT INTO task_dependencies VALUES(5,4);
INSERT INTO task_dependencies VALUES(6,4);
INSERT INTO task_dependencies VALUES(12,11);
INSERT INTO task_dependencies VALUES(13,11);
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
INSERT INTO plan_requirements VALUES(8,3);
INSERT INTO plan_requirements VALUES(14,2);
CREATE TABLE run_versions (
    run_id          INTEGER NOT NULL REFERENCES runs(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (run_id, requirement_id)
);
INSERT INTO run_versions VALUES(1,1,1);
INSERT INTO run_versions VALUES(8,1,1);
INSERT INTO run_versions VALUES(8,2,2);
INSERT INTO run_versions VALUES(8,3,3);
INSERT INTO run_versions VALUES(14,1,1);
INSERT INTO run_versions VALUES(14,2,2);
INSERT INTO run_versions VALUES(14,3,3);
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
INSERT INTO breakdowns VALUES(1,1,1,2,'Small Go program.','2026-12-01T09:00:00.000Z');
INSERT INTO breakdowns VALUES(2,2,1,9,'Small Go program.','2026-12-01T09:00:00.000Z');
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
INSERT INTO breakdown_drafts VALUES(1,1,'D1','Skeleton','Make it run','It starts','T1 start test',4,4);
INSERT INTO breakdown_drafts VALUES(2,1,'D2','Saving','Save state','State survives','T2 save test',3,5);
INSERT INTO breakdown_drafts VALUES(3,1,'D3','Menu','Add a menu','Menu shows','',2,6);
INSERT INTO breakdown_drafts VALUES(4,2,'D1','Skeleton','Make it run','It starts','T1 start test',4,11);
INSERT INTO breakdown_drafts VALUES(5,2,'D2','Saving','Save state','State survives','T2 save test',3,12);
INSERT INTO breakdown_drafts VALUES(6,2,'D3','Menu','Add a menu','Menu shows','',2,13);
CREATE TABLE draft_dependencies (
    draft_id    INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    depends_on  INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    PRIMARY KEY (draft_id, depends_on)
);
INSERT INTO draft_dependencies VALUES(2,1);
INSERT INTO draft_dependencies VALUES(3,1);
INSERT INTO draft_dependencies VALUES(5,4);
INSERT INTO draft_dependencies VALUES(6,4);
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
CREATE TABLE test_command_events (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    command     TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL
);
INSERT INTO test_command_events VALUES(1,1,'npm test','2026-12-01T09:00:00.000Z','user:1');
CREATE TABLE task_comments (
    id             INTEGER PRIMARY KEY,
    task_id        INTEGER NOT NULL REFERENCES tasks(id),
    body           TEXT NOT NULL CHECK (body <> ''),
    at             TEXT NOT NULL,
    who            TEXT NOT NULL,
    delivered_run  INTEGER REFERENCES runs(id)
);
CREATE TABLE comment_answers (
    comment_id  INTEGER PRIMARY KEY REFERENCES task_comments(id),
    run_id      INTEGER NOT NULL REFERENCES runs(id),
    answer      TEXT NOT NULL CHECK (answer <> ''),
    at          TEXT NOT NULL
);
CREATE TABLE task_changes (
    id            INTEGER PRIMARY KEY,
    task_id       INTEGER NOT NULL REFERENCES tasks(id),
    run_id        INTEGER NOT NULL REFERENCES runs(id),
    old_brief     TEXT NOT NULL,
    old_criteria  TEXT NOT NULL,
    new_brief     TEXT NOT NULL,
    new_criteria  TEXT NOT NULL,
    reason        TEXT NOT NULL CHECK (reason <> ''),
    at            TEXT NOT NULL
);
CREATE TABLE merge_conflicts (
    id          INTEGER PRIMARY KEY,
    run_id      INTEGER NOT NULL REFERENCES runs(id),
    path        TEXT NOT NULL CHECK (path <> ''),
    resolution  TEXT NOT NULL CHECK (resolution <> '')
);
CREATE TABLE test_results (
    id          INTEGER PRIMARY KEY,
    test_id     INTEGER NOT NULL REFERENCES tests(id),
    version_id  INTEGER NOT NULL REFERENCES requirement_versions(id),
    commit_sha  TEXT NOT NULL,
    result      TEXT NOT NULL CHECK (result IN ('pass', 'fail', 'blocked')),
    note        TEXT NOT NULL DEFAULT '',
    at          TEXT NOT NULL,
    who         TEXT NOT NULL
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
CREATE UNIQUE INDEX task_one_running_merge ON tasks(project_id) WHERE kind = 'merge' AND state = 'running';
CREATE UNIQUE INDEX task_one_open_merge ON tasks(epic_id) WHERE kind = 'merge' AND state NOT IN ('done', 'cancelled');
CREATE INDEX test_results_by_test ON test_results(test_id, version_id, at);
COMMIT;
