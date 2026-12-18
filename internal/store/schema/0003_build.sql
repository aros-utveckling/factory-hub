-- Slice 3A: build tasks. Only adds; nothing in 0001 or 0002 changes, so
-- hub 0.2.0 can still run on an upgraded database.

-- RQ-30: the project's test command, set by the human or a build report.
ALTER TABLE projects ADD COLUMN test_command TEXT NOT NULL DEFAULT '';
-- Every change of it, with who and when. Only ever inserted into.
CREATE TABLE test_command_events (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    command     TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL
);

-- TQ-47, TQ-48: comments on build and fix tasks. delivered_run is the
-- first run that received the comment.
CREATE TABLE task_comments (
    id             INTEGER PRIMARY KEY,
    task_id        INTEGER NOT NULL REFERENCES tasks(id),
    body           TEXT NOT NULL CHECK (body <> ''),
    at             TEXT NOT NULL,
    who            TEXT NOT NULL,
    delivered_run  INTEGER REFERENCES runs(id)
);
-- TQ-49: a comment is answered once, by the run whose report answered it.
CREATE TABLE comment_answers (
    comment_id  INTEGER PRIMARY KEY REFERENCES task_comments(id),
    run_id      INTEGER NOT NULL REFERENCES runs(id),
    answer      TEXT NOT NULL CHECK (answer <> ''),
    at          TEXT NOT NULL
);

-- TQ-3: a worker's change to a task's brief and acceptance criteria. The
-- text before the change stays readable. Only ever inserted into.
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

-- TQ-16, TQ-50: a skip is stored as outcome 'success' with its reason,
-- since the runs outcome check of 0001 has no 'skipped'.
ALTER TABLE runs ADD COLUMN skip_reason TEXT NOT NULL DEFAULT '';
-- TQ-63: how the human can try the epic, as one build report set it.
-- The epic page shows the newest.
ALTER TABLE runs ADD COLUMN try_steps TEXT NOT NULL DEFAULT '';
