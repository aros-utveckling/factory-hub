-- E19: which writing session wrote or edited a draft version. Only adds a
-- table, so the previous hub still runs on the upgraded database.

CREATE TABLE session_drafts (
    session_id INTEGER NOT NULL REFERENCES writing_sessions(id),
    version_id INTEGER NOT NULL REFERENCES requirement_versions(id),
    PRIMARY KEY (session_id, version_id)
);
CREATE INDEX session_drafts_version ON session_drafts(version_id);

-- Backfill: a 'created' or 'edited' event by worker:<id> belongs to that
-- worker's successful write run that started last, not after the event
-- (ties: highest run id). Times are not matched for equality.
INSERT OR IGNORE INTO session_drafts(session_id, version_id)
SELECT t.session_id, e.version_id
FROM requirement_events e
JOIN runs r ON r.id = (
    SELECT r2.id FROM runs r2 JOIN tasks t2 ON t2.id = r2.task_id
    WHERE 'worker:' || r2.worker_id = e.who AND r2.outcome = 'success'
      AND t2.kind = 'write' AND t2.session_id IS NOT NULL
      AND r2.started_at <= e.at
    ORDER BY r2.started_at DESC, r2.id DESC LIMIT 1)
JOIN tasks t ON t.id = r.task_id
WHERE e.action IN ('created', 'edited') AND e.who LIKE 'worker:%';
