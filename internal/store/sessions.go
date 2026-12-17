package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Session is a writing session (RQ-20).
type Session struct {
	ID             int64
	ProjectID      int64
	WorkerID       int64
	OpenedAt       string
	ClosedAt       string
	LastActivityAt string
}

// Open reports whether the session is open.
func (s Session) Open() bool { return s.ClosedAt == "" }

// Message is one message in a writing session.
type Message struct {
	ID     int64
	Author string // "human" or "worker"
	Who    string
	Text   string
	At     string
	// Received is false for a human message no run has received yet.
	Received bool
}

const sessionCols = `id, project_id, worker_id, opened_at, COALESCE(closed_at, ''), last_activity_at`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.ProjectID, &s.WorkerID, &s.OpenedAt, &s.ClosedAt, &s.LastActivityAt)
	return s, err
}

func sessionByID(q querier, id int64) (Session, error) {
	s, err := scanSession(q.QueryRow(`SELECT `+sessionCols+` FROM writing_sessions WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return s, ErrNotFound
	}
	return s, err
}

// Session returns one session, or ErrNotFound.
func (s *Store) Session(id int64) (Session, error) { return sessionByID(s.db, id) }

// Sessions returns a project's sessions, newest first.
func (s *Store) Sessions(projectID int64) ([]Session, error) {
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM writing_sessions WHERE project_id = ? ORDER BY id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		ss, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// checkAllocation refuses a worker that is not one of the project's
// workers, or that already has another open session (RQ-20).
func checkAllocation(tx *sql.Tx, projectID, workerID, sessionID int64) error {
	var linked bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM worker_projects WHERE worker_id = ? AND project_id = ?)`, workerID, projectID).Scan(&linked); err != nil {
		return err
	}
	if !linked {
		return conflict("that worker is not one of this project's workers")
	}
	var other bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM writing_sessions WHERE worker_id = ? AND closed_at IS NULL AND id <> ?)`, workerID, sessionID).Scan(&other); err != nil {
		return err
	}
	if other {
		return conflict("that worker is already allocated to another open session")
	}
	return nil
}

// sessionUniqueError turns a unique-index refusal into the reason.
func sessionUniqueError(err error) error {
	if !isUniqueViolation(err) {
		return err
	}
	if strings.Contains(err.Error(), "project_id") {
		return conflict("this project already has an open session")
	}
	return conflict("that worker is already allocated to another open session")
}

// OpenSession opens a writing session in a project with one of its
// workers. A project and a worker each have at most one open session; the
// database enforces it as well (RQ-20).
func (s *Store) OpenSession(projectID, workerID int64) (int64, error) {
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		if _, err := projectByID(tx, projectID); err != nil {
			return err
		}
		var open bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM writing_sessions WHERE project_id = ? AND closed_at IS NULL)`, projectID).Scan(&open); err != nil {
			return err
		}
		if open {
			return conflict("this project already has an open session")
		}
		if err := checkAllocation(tx, projectID, workerID, 0); err != nil {
			return err
		}
		now := ts(s.Now())
		res, err := tx.Exec(`INSERT INTO writing_sessions(project_id, worker_id, opened_at, last_activity_at) VALUES (?, ?, ?, ?)`, projectID, workerID, now, now)
		if err != nil {
			return sessionUniqueError(err)
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// CloseSession closes an open session and cancels its unfinished write
// task, which frees the worker.
func (s *Store) CloseSession(sessionID int64, who string) error {
	return s.write(func(tx *sql.Tx) error { return closeSession(tx, sessionID, who, ts(s.Now())) })
}

func closeSession(tx *sql.Tx, sessionID int64, who, now string) error {
	ss, err := sessionByID(tx, sessionID)
	if err != nil {
		return err
	}
	if !ss.Open() {
		return conflict("the session is already closed")
	}
	task, err := openWriteTask(tx, sessionID)
	if err != nil {
		return err
	}
	if task != nil {
		if err := cancelTask(tx, *task, who, "session closed", now); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE writing_sessions SET closed_at = ? WHERE id = ?`, now, sessionID)
	return err
}

// ReopenSession opens a closed session again with a worker, continuing
// the same conversation (RQ-27). Unanswered human messages get a write
// task at once.
func (s *Store) ReopenSession(sessionID, workerID int64) error {
	return s.write(func(tx *sql.Tx) error {
		ss, err := sessionByID(tx, sessionID)
		if err != nil {
			return err
		}
		if ss.Open() {
			return conflict("the session is already open")
		}
		var open bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM writing_sessions WHERE project_id = ? AND closed_at IS NULL)`, ss.ProjectID).Scan(&open); err != nil {
			return err
		}
		if open {
			return conflict("this project already has an open session")
		}
		if err := checkAllocation(tx, ss.ProjectID, workerID, sessionID); err != nil {
			return err
		}
		now := ts(s.Now())
		_, err = tx.Exec(`UPDATE writing_sessions SET closed_at = NULL, worker_id = ?, last_activity_at = ? WHERE id = ?`, workerID, now, sessionID)
		if err != nil {
			return sessionUniqueError(err)
		}
		// Human messages newer than the worker's last reply get a write
		// task at once (RQ-27).
		var unanswered bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM messages WHERE session_id = ? AND author = 'human'
			AND id > COALESCE((SELECT MAX(id) FROM messages WHERE session_id = ? AND author = 'worker'), 0))`, sessionID, sessionID).Scan(&unanswered); err != nil {
			return err
		}
		if !unanswered {
			return nil
		}
		task, err := openWriteTask(tx, sessionID)
		if err != nil || task != nil {
			return err
		}
		_, err = createTask(tx, KindWrite, ss.ProjectID, sessionID, ServerActor, now)
		return err
	})
}

// MoveSession allocates an open session to another worker. A run the old
// worker holds ends without counting as a failed attempt, and the task is
// ready for the new worker.
func (s *Store) MoveSession(sessionID, workerID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		ss, err := sessionByID(tx, sessionID)
		if err != nil {
			return err
		}
		if !ss.Open() {
			return conflict("the session is closed; reopen it instead")
		}
		if ss.WorkerID == workerID {
			return nil
		}
		if err := checkAllocation(tx, ss.ProjectID, workerID, sessionID); err != nil {
			return err
		}
		now := ts(s.Now())
		task, err := openWriteTask(tx, sessionID)
		if err != nil {
			return err
		}
		if task != nil && task.State == TaskRunning {
			if _, err := tx.Exec(`UPDATE runs SET ended_at = ?, outcome = 'moved' WHERE task_id = ? AND ended_at IS NULL`, now, task.ID); err != nil {
				return err
			}
			if err := setTaskState(tx, task.ID, TaskRunning, TaskReady, who, "session moved to another worker", now); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE writing_sessions SET worker_id = ?, last_activity_at = ? WHERE id = ?`, workerID, now, sessionID)
		return sessionUniqueError(err)
	})
}

// openWriteTask returns the session's task that is not done or cancelled.
func openWriteTask(q querier, sessionID int64) (*Task, error) {
	t, err := scanTask(q.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE session_id = ? AND state NOT IN ('done', 'cancelled')`, sessionID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// OpenWriteTask returns the session's unfinished write task, or nil.
func (s *Store) OpenWriteTask(sessionID int64) (*Task, error) { return openWriteTask(s.db, sessionID) }

// SendMessage adds a human message to an open session. It creates a write
// task unless the session has one that is not done or cancelled (RQ-21).
// It returns the allocated worker, to wake if it is waiting.
func (s *Store) SendMessage(sessionID int64, who, text string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, &ValidationError{Problems: []string{"the message is empty"}}
	}
	var workerID int64
	err := s.write(func(tx *sql.Tx) error {
		ss, err := sessionByID(tx, sessionID)
		if err != nil {
			return err
		}
		if !ss.Open() {
			return conflict("the session is closed; reopen it to send messages")
		}
		workerID = ss.WorkerID
		now := ts(s.Now())
		if _, err := tx.Exec(`INSERT INTO messages(session_id, author, who, body, created_at) VALUES (?, 'human', ?, ?, ?)`, sessionID, who, text, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE writing_sessions SET last_activity_at = ? WHERE id = ?`, now, sessionID); err != nil {
			return err
		}
		task, err := openWriteTask(tx, sessionID)
		if err != nil || task != nil {
			return err
		}
		_, err = createTask(tx, KindWrite, ss.ProjectID, sessionID, who, now)
		return err
	})
	return workerID, err
}

// finishWrite stores a write run's reply to the human.
func finishWrite(tx *sql.Tx, task Task, runID int64, who, reply, now string) error {
	_, err := tx.Exec(`INSERT INTO messages(session_id, author, who, body, created_at, written_by_run) VALUES (?, 'worker', ?, ?, ?, ?)`,
		task.SessionID, who, reply, now, runID)
	return err
}

// followUpWrite creates the next write task as soon as one ends, if the
// session has human messages no run has received (RQ-21).
func followUpWrite(tx *sql.Tx, task Task, now string) error {
	var pending bool
	err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM messages m JOIN writing_sessions s ON s.id = m.session_id
		WHERE m.session_id = ? AND m.author = 'human' AND m.received_by_run IS NULL AND s.closed_at IS NULL)`, task.SessionID).Scan(&pending)
	if err != nil || !pending {
		return err
	}
	_, err = createTask(tx, KindWrite, task.ProjectID, task.SessionID, ServerActor, now)
	return err
}

// Messages returns a session's conversation, oldest first.
func (s *Store) Messages(sessionID int64) ([]Message, error) {
	rows, err := s.db.Query(`SELECT id, author, who, body, created_at, author = 'worker' OR received_by_run IS NOT NULL
		FROM messages WHERE session_id = ? ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.Author, &m.Who, &m.Text, &m.At, &m.Received); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CloseIdleSessions closes every open session with no message and no run
// activity for the idle time, and frees its worker. A session whose write
// task is waiting, ready or running never closes by itself (RQ-26).
func (s *Store) CloseIdleSessions() error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		now := s.Now()
		rows, err := tx.Query(`SELECT s.id FROM writing_sessions s WHERE s.closed_at IS NULL AND s.last_activity_at <= ?
			AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.session_id = s.id AND t.state IN ('waiting', 'ready', 'running'))`, ts(now.Add(-limits.SessionIdle)))
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if err := closeSession(tx, id, ServerActor, ts(now)); err != nil {
				return fmt.Errorf("close idle session %d: %w", id, err)
			}
		}
		return rows.Err()
	})
}
