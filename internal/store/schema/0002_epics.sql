-- Slice 2: planning, epics and the breakdown loop. Only adds; nothing in
-- 0001 changes, so hub 0.1.0 can still run on an upgraded database.

-- TQ-39: what a good breakdown must meet. Epic numbers are never reused.
ALTER TABLE projects ADD COLUMN breakdown_checklist TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN next_epic_number INTEGER NOT NULL DEFAULT 1;

-- TQ-62: what the worker said with its last claim.
ALTER TABLE workers ADD COLUMN claim_kinds TEXT NOT NULL DEFAULT '';   -- comma-separated
ALTER TABLE workers ADD COLUMN kinds_reason TEXT NOT NULL DEFAULT '';  -- why it left kinds out
ALTER TABLE workers ADD COLUMN kinds_until TEXT NOT NULL DEFAULT '';   -- until when

-- TQ-26, TQ-27, TQ-53. rounds_allowed is set from the round limit when
-- the epic is approved and grows when the human allows more (TQ-57).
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

-- An epic fulfils requirement versions. A link to a version that is no
-- longer approved marks the epic "requirement changed" (RQ-5).
CREATE TABLE epic_requirements (
    epic_id         INTEGER NOT NULL REFERENCES epics(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (epic_id, requirement_id)
);

-- TQ-46: same project, no circle (checked in code).
CREATE TABLE epic_dependencies (
    epic_id     INTEGER NOT NULL REFERENCES epics(id),
    depends_on  INTEGER NOT NULL REFERENCES epics(id),
    PRIMARY KEY (epic_id, depends_on)
);

-- Epic history: state changes and edits (TQ-23). Only ever inserted into.
CREATE TABLE epic_events (
    id          INTEGER PRIMARY KEY,
    epic_id     INTEGER NOT NULL REFERENCES epics(id),
    from_state  TEXT NOT NULL,
    to_state    TEXT NOT NULL,
    at          TEXT NOT NULL,
    who         TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT ''
);

-- Kind-specific task links and fields. epic_id: split, check and build.
-- round: split and check. breakdown_id: the version a check reviews, or
-- the one a build task came from. title, brief, criteria, tests: build.
ALTER TABLE tasks ADD COLUMN epic_id INTEGER REFERENCES epics(id);
ALTER TABLE tasks ADD COLUMN round INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN breakdown_id INTEGER REFERENCES breakdowns(id);
ALTER TABLE tasks ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN brief TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN criteria TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN tests TEXT NOT NULL DEFAULT '';
-- RQ-7: one plan task per project that is not done or cancelled.
CREATE UNIQUE INDEX task_one_open_plan ON tasks(project_id) WHERE kind = 'plan' AND state NOT IN ('done', 'cancelled');
-- One split or check per epic that is not done or cancelled.
CREATE UNIQUE INDEX task_one_open_breakdown ON tasks(epic_id) WHERE kind IN ('split', 'check') AND state NOT IN ('done', 'cancelled');

-- TQ-4, TQ-32 for build tasks; TQ-38 capabilities.
CREATE TABLE task_dependencies (
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    depends_on  INTEGER NOT NULL REFERENCES tasks(id),
    PRIMARY KEY (task_id, depends_on)
);
CREATE TABLE task_capabilities (
    task_id     INTEGER NOT NULL REFERENCES tasks(id),
    capability  TEXT NOT NULL,
    PRIMARY KEY (task_id, capability)
);

-- RQ-7: the requirements a plan task holds.
CREATE TABLE plan_requirements (
    task_id         INTEGER NOT NULL REFERENCES tasks(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    PRIMARY KEY (task_id, requirement_id)
);

-- The approved versions a claim gave, so a report links epics to what
-- the worker saw (RQ-5).
CREATE TABLE run_versions (
    run_id          INTEGER NOT NULL REFERENCES runs(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (run_id, requirement_id)
);

-- RQ-10: why a plan did not cover a requirement.
CREATE TABLE plan_reasons (
    task_id         INTEGER NOT NULL REFERENCES tasks(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    reason          TEXT NOT NULL CHECK (reason <> ''),
    at              TEXT NOT NULL,
    PRIMARY KEY (task_id, requirement_id)
);

-- TQ-42, TQ-54: one row per breakdown version. Only ever inserted into.
CREATE TABLE breakdowns (
    id             INTEGER PRIMARY KEY,
    epic_id        INTEGER NOT NULL REFERENCES epics(id),
    version        INTEGER NOT NULL,
    split_task_id  INTEGER NOT NULL REFERENCES tasks(id),
    approach       TEXT NOT NULL CHECK (approach <> ''),
    created_at     TEXT NOT NULL,
    UNIQUE (epic_id, version)
);

-- A drafted build task. key (D1, D2, ...) names it within its version.
-- task_id is set when the server creates the build task (TQ-56).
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
CREATE TABLE draft_dependencies (
    draft_id    INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    depends_on  INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    PRIMARY KEY (draft_id, depends_on)
);
CREATE TABLE draft_capabilities (
    draft_id    INTEGER NOT NULL REFERENCES breakdown_drafts(id),
    capability  TEXT NOT NULL,
    PRIMARY KEY (draft_id, capability)
);

-- TQ-55: a check's findings on one breakdown version. number (F1, F2, ...)
-- is unique in the epic. draft_key is empty for the whole breakdown.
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

-- TQ-42: a split's answer to a finding, kept with the version it made.
CREATE TABLE finding_answers (
    finding_id    INTEGER NOT NULL REFERENCES findings(id),
    breakdown_id  INTEGER NOT NULL REFERENCES breakdowns(id),
    answer        TEXT NOT NULL CHECK (answer <> ''),
    PRIMARY KEY (finding_id, breakdown_id)
);

-- TQ-55: a check's verdict on a blocking finding from the round before.
CREATE TABLE finding_verdicts (
    finding_id     INTEGER NOT NULL REFERENCES findings(id),
    check_task_id  INTEGER NOT NULL REFERENCES tasks(id),
    solved         INTEGER NOT NULL CHECK (solved IN (0, 1)),
    note           TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (finding_id, check_task_id)
);
