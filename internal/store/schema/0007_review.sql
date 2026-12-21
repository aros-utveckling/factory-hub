-- Slice 6: a review run in a box before the human's review (R3 to R8).
-- Only adds; nothing in 0001 to 0006 changes, so hub 0.6.x can still run
-- on an upgraded database.

-- The exact commit a review task is for.
ALTER TABLE tasks ADD COLUMN review_commit TEXT NOT NULL DEFAULT '';

-- Why the epic went to the human without a review, or ''.
ALTER TABLE epics ADD COLUMN not_reviewed TEXT NOT NULL DEFAULT '';

-- One open review task per epic.
CREATE UNIQUE INDEX task_one_open_review ON tasks(epic_id) WHERE kind = 'review' AND state NOT IN ('done', 'cancelled');

-- R5: what the review tried in each area.
CREATE TABLE review_tried (
    run_id  INTEGER NOT NULL REFERENCES runs(id),
    area    TEXT NOT NULL,
    text    TEXT NOT NULL,
    PRIMARY KEY (run_id, area)
);

-- R5: each finding, blocking or minor, with optional proof.
CREATE TABLE review_findings (
    run_id         INTEGER NOT NULL REFERENCES runs(id),
    number         INTEGER NOT NULL,
    severity       TEXT NOT NULL CHECK (severity IN ('blocking', 'minor')),
    text           TEXT NOT NULL,
    proof_command  TEXT NOT NULL DEFAULT '',
    proof_result   TEXT NOT NULL DEFAULT '',
    downgraded     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, number)
);
