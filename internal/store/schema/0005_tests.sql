-- Slice 4: daily test runs, triage and fixes. Only adds; nothing in 0001
-- to 0004 changes, so hub 0.4.0 can still run on an upgraded database.

-- RQ-13: the one worker that runs a project's tests. NULL: none chosen.
ALTER TABLE projects ADD COLUMN test_worker_id INTEGER REFERENCES workers(id);

-- RQ-12: each project's daily run is decided once per local date, at the
-- first check after the set time: a task is created, or the day is
-- skipped because the project could not have one. task_id is NULL then.
CREATE TABLE test_days (
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    day         TEXT NOT NULL,           -- YYYY-MM-DD in the human's time zone
    task_id     INTEGER REFERENCES tasks(id),
    note        TEXT NOT NULL DEFAULT '',
    at          TEXT NOT NULL,
    PRIMARY KEY (project_id, day)
);

-- RQ-12: one open test task per project. RQ-31: one open triage task.
CREATE UNIQUE INDEX task_one_open_test ON tasks(project_id) WHERE kind = 'test' AND state NOT IN ('done', 'cancelled');
CREATE UNIQUE INDEX task_one_open_triage ON tasks(project_id) WHERE kind = 'triage' AND state NOT IN ('done', 'cancelled');

-- RQ-31, TQ-59: the tests a triage task must cover, and the tests a fix
-- task covers. A triage report can add tests to an unfinished fix.
CREATE TABLE task_tests (
    task_id  INTEGER NOT NULL REFERENCES tasks(id),
    test_id  INTEGER NOT NULL REFERENCES tests(id),
    at       TEXT NOT NULL,
    PRIMARY KEY (task_id, test_id)
);
CREATE INDEX task_tests_by_test ON task_tests(test_id);

-- RQ-14, RQ-16: a result from a test run keeps its run and log. A
-- human's result has run_id NULL and no log.
ALTER TABLE test_results ADD COLUMN run_id INTEGER REFERENCES runs(id);
ALTER TABLE test_results ADD COLUMN log TEXT NOT NULL DEFAULT '';
CREATE INDEX test_results_by_run ON test_results(run_id);

-- RQ-33: a triage report's reason why a test gets no fix.
CREATE TABLE triage_reasons (
    id       INTEGER PRIMARY KEY,
    run_id   INTEGER NOT NULL REFERENCES runs(id),
    test_id  INTEGER NOT NULL REFERENCES tests(id),
    reason   TEXT NOT NULL CHECK (reason <> ''),
    at       TEXT NOT NULL
);

-- RQ-31, RQ-34: the human allows more fixes for a test. It clears both
-- the stop after three fixes and a reason why not.
CREATE TABLE fix_allowances (
    id       INTEGER PRIMARY KEY,
    test_id  INTEGER NOT NULL REFERENCES tests(id),
    at       TEXT NOT NULL,
    who      TEXT NOT NULL
);

-- WK-56: a test a fix run changed, and why it disagreed with its
-- requirement. Only ever inserted into.
CREATE TABLE fix_test_changes (
    id           INTEGER PRIMARY KEY,
    run_id       INTEGER NOT NULL REFERENCES runs(id),
    test_number  INTEGER NOT NULL,
    reason       TEXT NOT NULL CHECK (reason <> '')
);

-- RQ-38: whether a merge needed Claude: 1 yes, 0 no, NULL not said (a
-- worker before 0.5.0).
ALTER TABLE runs ADD COLUMN with_claude INTEGER;

-- TQ-41: at most one running merge or fix per project.
CREATE UNIQUE INDEX task_one_running_base_writer ON tasks(project_id) WHERE kind IN ('merge', 'fix') AND state = 'running';
