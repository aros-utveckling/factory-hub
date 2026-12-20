-- Slice 5: releases from the hub, and ask files approved at review.
-- Only adds; nothing in 0001 to 0005 changes, so hub 0.5.x can still run
-- on an upgraded database (RL-19).

-- RL-25: one release per release task, kept for good.
CREATE TABLE releases (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    task_id     INTEGER NOT NULL UNIQUE REFERENCES tasks(id),
    version     TEXT NOT NULL,
    commit_sha  TEXT NOT NULL,
    going_back  INTEGER NOT NULL DEFAULT 0,  -- RL-17: no new tag
    warnings    TEXT NOT NULL DEFAULT '',    -- RL-3: shown when pressed
    created_by  TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    -- Set from the report: success or failure, a summary, and the rescue
    -- command of the failed step (RL-27). Empty until reported.
    outcome     TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT '',
    rescue      TEXT NOT NULL DEFAULT '',
    reported_at TEXT NOT NULL DEFAULT '',
    -- RL-17, RL-26: the release that ran before, as the worker found it;
    -- going back deploys it.
    previous        TEXT NOT NULL DEFAULT '',
    previous_commit TEXT NOT NULL DEFAULT ''
);

-- RL-25: each step's result, in order.
CREATE TABLE release_steps (
    release_id  INTEGER NOT NULL REFERENCES releases(id),
    position    INTEGER NOT NULL,
    name        TEXT NOT NULL,
    outcome     TEXT NOT NULL,               -- pass, fail or skipped
    log         TEXT NOT NULL DEFAULT '',
    rescue      TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL DEFAULT '',
    ended_at    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (release_id, position)
);

-- RL-4: one unfinished release per project.
CREATE UNIQUE INDEX task_one_open_release ON tasks(project_id) WHERE kind = 'release' AND state NOT IN ('done', 'cancelled', 'failed');

-- RL-29: the ask files a build run's commit changes against the base
-- branch, with their diffs.
CREATE TABLE run_ask_files (
    run_id  INTEGER NOT NULL REFERENCES runs(id),
    path    TEXT NOT NULL,
    diff    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, path)
);

-- RL-30, RL-31: the commit whose ask files the human approved.
ALTER TABLE epics ADD COLUMN ask_approved_commit TEXT NOT NULL DEFAULT '';

-- RL-32: what a fix that needs protected files said; the planning button
-- uses it.
ALTER TABLE runs ADD COLUMN needs_planning TEXT NOT NULL DEFAULT '';

-- RL-31: why a merge run sent its epic back to review; its commit, on the
-- epic branch, is then the one to review.
ALTER TABLE runs ADD COLUMN review TEXT NOT NULL DEFAULT '';

-- The version a worker last claimed with, for the workers page.
ALTER TABLE workers ADD COLUMN version TEXT NOT NULL DEFAULT '';
