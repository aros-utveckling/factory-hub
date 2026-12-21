-- E5 D2: fix rounds. A fix build task holds the blocking findings of one
-- review run, may answer that a finding is wrong, and the next review
-- gives a verdict on each. Only adds.

ALTER TABLE tasks ADD COLUMN fixes_run INTEGER REFERENCES runs(id);

CREATE TABLE fix_answers (
    task_id  INTEGER NOT NULL REFERENCES tasks(id),
    run_id   INTEGER NOT NULL REFERENCES runs(id),
    finding  INTEGER NOT NULL,
    answer   TEXT NOT NULL,
    PRIMARY KEY (task_id, finding)
);

CREATE TABLE review_verdicts (
    run_id   INTEGER NOT NULL REFERENCES runs(id),
    finding  INTEGER NOT NULL,
    solved   INTEGER NOT NULL,
    note     TEXT NOT NULL,
    PRIMARY KEY (run_id, finding)
);
