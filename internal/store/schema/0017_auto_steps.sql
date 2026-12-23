-- E20: steps that run without the human. Only adds tables, so the previous
-- hub still runs on the upgraded database. A row in auto_steps means the
-- step is on for that project; no row means off, so every project starts off.

CREATE TABLE auto_steps (
    project_id INTEGER NOT NULL REFERENCES projects(id),
    step       TEXT NOT NULL,
    PRIMARY KEY (project_id, step)
);

CREATE TABLE auto_step_events (
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    step       TEXT NOT NULL,
    turned_on  INTEGER NOT NULL,
    at         TEXT NOT NULL,
    who        TEXT NOT NULL
);
CREATE INDEX auto_step_events_project ON auto_step_events(project_id, id);
