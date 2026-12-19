package store

// WorkerStatus is what the UI shows about a worker's work (TQ-45).
type WorkerStatus struct {
	// CurrentTaskID is the task the worker holds a lease on, or 0.
	CurrentTaskID   int64
	CurrentTaskKind string
	// CurrentTestTaskID is the test task it holds a lease on, or 0
	// (TQ-12).
	CurrentTestTaskID int64
	// SessionID and SessionProjectID name the open session the worker is
	// allocated to, or 0.
	SessionID        int64
	SessionProjectID int64
}

// WorkerStatus returns a worker's current task and session allocation.
func (s *Store) WorkerStatus(workerID int64) (WorkerStatus, error) {
	var st WorkerStatus
	err := s.db.QueryRow(`SELECT
		COALESCE((SELECT t.id FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.worker_id = ? AND r.ended_at IS NULL AND r.slot = 'work'), 0),
		COALESCE((SELECT t.kind FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.worker_id = ? AND r.ended_at IS NULL AND r.slot = 'work'), ''),
		COALESCE((SELECT id FROM writing_sessions WHERE worker_id = ? AND closed_at IS NULL), 0),
		COALESCE((SELECT project_id FROM writing_sessions WHERE worker_id = ? AND closed_at IS NULL), 0),
		COALESCE((SELECT r.task_id FROM runs r WHERE r.worker_id = ? AND r.ended_at IS NULL AND r.slot = 'test'), 0)`,
		workerID, workerID, workerID, workerID, workerID).Scan(&st.CurrentTaskID, &st.CurrentTaskKind, &st.SessionID, &st.SessionProjectID, &st.CurrentTestTaskID)
	return st, err
}
