-- E5 D1: the reviewer's summary in six parts, and one explanation for
-- each changed ask file. Only adds.

CREATE TABLE review_parts (
    run_id  INTEGER NOT NULL REFERENCES runs(id),
    part    TEXT NOT NULL,
    text    TEXT NOT NULL,
    PRIMARY KEY (run_id, part)
);

CREATE TABLE review_ask_notes (
    run_id       INTEGER NOT NULL REFERENCES runs(id),
    path         TEXT NOT NULL,
    explanation  TEXT NOT NULL,
    PRIMARY KEY (run_id, path)
);
