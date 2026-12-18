package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Comment is a human's note on a build or fix task (TQ-47), with the
// worker's answer once a report gave one (TQ-49).
type Comment struct {
	ID           int64
	TaskID       int64
	Body         string
	At           string
	Who          string
	DeliveredRun int64 // the first run that got it; 0 before any
	Answer       *CommentAnswer
}

// CommentAnswer is what a worker did about a comment, or why nothing.
type CommentAnswer struct {
	RunID int64
	Text  string
	At    string
}

// commentableStates are the task states that take comments (TQ-47).
var commentableStates = map[string]bool{TaskWaiting: true, TaskReady: true, TaskRunning: true, TaskFailed: true}

// AddComment adds the human's comment to a build or fix task (TQ-47). It
// never changes the task's state: comments never hold up a task.
func (s *Store) AddComment(taskID int64, body, who string) (int64, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, &ValidationError{Problems: []string{"the comment is empty"}}
	}
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		task, err := taskByID(tx, taskID)
		if err != nil {
			return err
		}
		if task.Kind != KindBuild && task.Kind != "fix" {
			return conflict(fmt.Sprintf("a %s task takes no comments", task.Kind))
		}
		if !commentableStates[task.State] {
			return conflict(fmt.Sprintf("task %d is %s and takes no more comments", taskID, task.State))
		}
		res, err := tx.Exec(`INSERT INTO task_comments(task_id, body, at, who) VALUES (?, ?, ?, ?)`, taskID, body, ts(s.Now()), who)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// Comments returns a task's comments with their answers, oldest first.
func (s *Store) Comments(taskID int64) ([]Comment, error) {
	return loadComments(s.db, `c.task_id = ?`, taskID)
}

func loadComments(q querier, where string, args ...any) ([]Comment, error) {
	rows, err := q.Query(`SELECT c.id, c.task_id, c.body, c.at, c.who, COALESCE(c.delivered_run, 0),
		COALESCE(a.run_id, 0), COALESCE(a.answer, ''), COALESCE(a.at, '')
		FROM task_comments c LEFT JOIN comment_answers a ON a.comment_id = c.id
		WHERE `+where+` ORDER BY c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Comment
	for rows.Next() {
		var c Comment
		var a CommentAnswer
		if err := rows.Scan(&c.ID, &c.TaskID, &c.Body, &c.At, &c.Who, &c.DeliveredRun, &a.RunID, &a.Text, &a.At); err != nil {
			return nil, err
		}
		if a.RunID != 0 {
			c.Answer = &a
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
