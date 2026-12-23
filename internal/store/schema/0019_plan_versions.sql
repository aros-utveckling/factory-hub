-- E20: every requirement version a plan task has held, so automatic planning
-- plans each version at most once. Only adds a table.

CREATE TABLE plan_versions (
    task_id         INTEGER NOT NULL REFERENCES tasks(id),
    requirement_id  INTEGER NOT NULL REFERENCES requirements(id),
    version_id      INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (task_id, version_id)
);
CREATE INDEX plan_versions_version ON plan_versions(version_id);

-- (a) the version approved when the task was created
INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
SELECT p.task_id, p.requirement_id,
       (SELECT e.version_id FROM requirement_events e
         WHERE e.requirement_id = p.requirement_id AND e.action = 'approved' AND e.at <= t.created_at
         ORDER BY e.id DESC LIMIT 1)
FROM plan_requirements p JOIN tasks t ON t.id = p.task_id
WHERE (SELECT e.version_id FROM requirement_events e
         WHERE e.requirement_id = p.requirement_id AND e.action = 'approved' AND e.at <= t.created_at
         ORDER BY e.id DESC LIMIT 1) IS NOT NULL;

-- (b) the versions its runs were given, for the requirements it holds
INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
SELECT r.task_id, rv.requirement_id, rv.version_id
FROM run_versions rv JOIN runs r ON r.id = rv.run_id
JOIN plan_requirements p ON p.task_id = r.task_id AND p.requirement_id = rv.requirement_id;

-- (c) the versions its epics link to
INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
SELECT e.plan_task_id, er.requirement_id, er.version_id
FROM epics e JOIN epic_requirements er ON er.epic_id = e.id
WHERE e.plan_task_id IS NOT NULL;
