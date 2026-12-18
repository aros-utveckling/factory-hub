-- Slice 3B: accept, send back and merge. Only adds; nothing in 0001 to
-- 0003 changes, so hub 0.3.0 can still run on an upgraded database.

-- TQ-27: an epic's title, at most 60 characters (checked in code). Epics
-- made before get one from the first line of their goal, cut at a word.
-- Branch names stay as they are (TQ-53).
ALTER TABLE epics ADD COLUMN title TEXT NOT NULL DEFAULT '';
UPDATE epics SET title = (
    WITH RECURSIVE
        line(s) AS (SELECT trim(CASE WHEN instr(epics.goal, char(10)) > 0
            THEN substr(epics.goal, 1, instr(epics.goal, char(10)) - 1) ELSE epics.goal END)),
        -- From character 61 down to the first space: the cut.
        cut(n) AS (SELECT 61 UNION ALL SELECT n - 1 FROM cut, line WHERE n > 1 AND substr(line.s, n, 1) <> ' ')
    SELECT CASE
        WHEN length(s) <= 60 THEN s
        WHEN (SELECT MIN(n) FROM cut) > 1 THEN rtrim(substr(s, 1, (SELECT MIN(n) FROM cut) - 1), ' ,;:-')
        ELSE substr(s, 1, 60) END
    FROM line);

-- TQ-64: a send back starts a new cycle. Rounds count within a cycle, so
-- round 1 starts again; split and check tasks keep the cycle they ran in.
ALTER TABLE epics ADD COLUMN cycle INTEGER NOT NULL DEFAULT 1;
ALTER TABLE tasks ADD COLUMN cycle INTEGER NOT NULL DEFAULT 1;

-- Accept stores the exact commit the review page showed; the merge uses
-- it. Empty until the epic is accepted.
ALTER TABLE epics ADD COLUMN accepted_commit TEXT NOT NULL DEFAULT '';

-- TQ-41: at most one running merge task per project; one open per epic.
CREATE UNIQUE INDEX task_one_running_merge ON tasks(project_id) WHERE kind = 'merge' AND state = 'running';
CREATE UNIQUE INDEX task_one_open_merge ON tasks(epic_id) WHERE kind = 'merge' AND state NOT IN ('done', 'cancelled');

-- WK-47: each conflict a merge run solved, and how. Only ever inserted into.
CREATE TABLE merge_conflicts (
    id          INTEGER PRIMARY KEY,
    run_id      INTEGER NOT NULL REFERENCES runs(id),
    path        TEXT NOT NULL CHECK (path <> ''),
    resolution  TEXT NOT NULL CHECK (resolution <> '')
);

-- RQ-15, RQ-16: test results with the requirement version, commit, time
-- and who. Only ever inserted into.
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
CREATE INDEX test_results_by_test ON test_results(test_id, version_id, at);
