package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// MergeContext is the extra content of a merge claim (TQ-34): the epic
// with its branch and the commit the human accepted.
type MergeContext struct {
	Epic   Epic
	Commit string
	// BuildTasks are every build task of the epic, also cancelled ones,
	// so the worker can delete their rescue branches after the merge.
	BuildTasks  []int64
	Instruction string // TQ-60
	// AskApproved is the commit whose ask files the human approved, or
	// empty (RL-31).
	AskApproved string
}

// ConflictInput is one conflict a merge run solved, and how (WK-47).
type ConflictInput struct {
	Path       string `json:"path"`
	Resolution string `json:"resolution"`
}

// Conflict is a stored ConflictInput.
type Conflict struct {
	RunID      int64
	Path       string
	Resolution string
}

// AcceptEpic accepts an epic in review and creates its one merge task
// (TQ-26, TQ-51). commit is the last commit the review page showed: if
// the epic has a newer one, the page was out of date and the accept is
// refused. The merge uses exactly this commit.
func (s *Store) AcceptEpic(epicID int64, commit, who string) error {
	return s.AcceptEpicAsk(epicID, commit, "", who)
}

// AcceptEpicAsk is AcceptEpic with the separate tick for ask files: when
// the commit changes ask files, askCommit must be that same commit
// (RL-30).
func (s *Store) AcceptEpicAsk(epicID int64, commit, askCommit, who string) error {
	commit = strings.TrimSpace(commit)
	askCommit = strings.TrimSpace(askCommit)
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		if e.State != EpicReview {
			return conflict(fmt.Sprintf("epic E%d is %s; only an epic in review can be accepted", e.Number, e.State))
		}
		last, err := lastBuildCommit(tx, e.ID)
		if err != nil {
			return err
		}
		if last == "" {
			return conflict(fmt.Sprintf("epic E%d has no commit to merge", e.Number))
		}
		if commit != last {
			return conflict(fmt.Sprintf("the page was out of date: the epic's last commit is now %s, not %s. Look at the epic again before you accept it.", last, commit))
		}
		var runID int64
		if err := tx.QueryRow(`SELECT r.id FROM runs r JOIN tasks t ON t.id = r.task_id
			WHERE t.epic_id = ? AND t.kind = 'build' AND r.outcome = 'success' AND r.commit_sha = ?
			ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, e.ID, commit).Scan(&runID); err != nil {
			return err
		}
		ask, err := askFilesOf(tx, runID)
		if err != nil {
			return err
		}
		approved := ""
		if len(ask) > 0 {
			if askCommit != commit {
				return conflict(fmt.Sprintf("epic E%d changes %d protected ask files: tick that you approve them for commit %s before you accept", e.Number, len(ask), short(commit)))
			}
			approved = commit
		}
		now := ts(s.Now())
		if err := setEpicState(tx, e, EpicAccepted, who, "accepted commit "+commit, now, EpicReview); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE epics SET ask_approved_commit = ? WHERE id = ?`, approved, e.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE epics SET accepted_commit = ? WHERE id = ?`, commit, e.ID); err != nil {
			return err
		}
		_, err = insertTask(tx, Task{Kind: KindMerge, ProjectID: e.ProjectID, EpicID: e.ID, Cycle: e.Cycle, Priority: 3}, TaskReady, who, now)
		return err
	})
}

// lastBuildCommit is the newest commit a build run of the epic reported.
func lastBuildCommit(q querier, epicID int64) (string, error) {
	var c string
	err := q.QueryRow(`SELECT r.commit_sha FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'build' AND r.outcome = 'success' AND r.commit_sha <> ''
		ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, epicID).Scan(&c)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return c, err
}

// mergeContext assembles a merge claim's content.
func (s *Store) mergeContext(task Task) (*MergeContext, error) {
	e, err := s.Epic(task.EpicID)
	if err != nil {
		return nil, err
	}
	mc := &MergeContext{Epic: e, Commit: e.AcceptedCommit, Instruction: TestScope}
	if mc.AskApproved, err = askApproved(s.db, e.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id FROM tasks WHERE epic_id = ? AND kind = 'build' ORDER BY id`, e.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		mc.BuildTasks = append(mc.BuildTasks, id)
	}
	return mc, rows.Err()
}

// checkMergeFields lists what is wrong with a merge report's own fields
// (TQ-15, WK-47).
func checkMergeFields(rep *Report) []string {
	var p []string
	rep.Commit = strings.TrimSpace(rep.Commit)
	if rep.Outcome == OutcomeFailure {
		if len(rep.Conflicts) > 0 || rep.WithClaude != nil {
			p = append(p, "a failure report carries only a summary and maybe a commit")
		}
		return p
	}
	if rep.Commit == "" {
		p = append(p, "a successful merge report needs the merge commit on the base branch")
	}
	for i := range rep.Conflicts {
		c := &rep.Conflicts[i]
		c.Path, c.Resolution = strings.TrimSpace(c.Path), strings.TrimSpace(c.Resolution)
		if c.Path == "" || c.Resolution == "" {
			p = append(p, fmt.Sprintf("conflict %d: give the file's path and how the conflict was solved", i+1))
		}
	}
	return p
}

// acceptMerge applies a merge task's success report: its conflicts are
// kept, the task is done, the epic is done, and epics that depend on it
// can get their breakdown (TQ-15, TQ-46).
func acceptMerge(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) error {
	for _, c := range rep.Conflicts {
		if _, err := tx.Exec(`INSERT INTO merge_conflicts(run_id, path, resolution) VALUES (?, ?, ?)`, runID, c.Path, c.Resolution); err != nil {
			return err
		}
	}
	if err := setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("run %d merged %s", runID, rep.Commit), now); err != nil {
		return err
	}
	e, err := epicByID(tx, task.EpicID)
	if err != nil {
		return err
	}
	if err := setEpicState(tx, e, EpicDone, ServerActor, "merged as "+rep.Commit, now, EpicAccepted); err != nil {
		return err
	}
	// RQ-38: a merge that needed Claude is tested at once. A worker before
	// 0.5.0 does not say; a test costs no usage, so it is tested too.
	if rep.WithClaude == nil || *rep.WithClaude {
		if _, _, err := createTestTask(tx, task.ProjectID, ServerActor, now); err != nil {
			return err
		}
	}
	return refreshReadiness(tx, task.ProjectID, ServerActor, now)
}

// MergeConflicts returns the conflicts a task's runs solved.
func (s *Store) MergeConflicts(taskID int64) ([]Conflict, error) {
	rows, err := s.db.Query(`SELECT c.run_id, c.path, c.resolution FROM merge_conflicts c JOIN runs r ON r.id = c.run_id
		WHERE r.task_id = ? ORDER BY c.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		if err := rows.Scan(&c.RunID, &c.Path, &c.Resolution); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MergeWork is an accepted or done epic's merge task and its runs, for the
// epic's page.
type MergeWork struct {
	Task      Task
	Runs      []Run
	Conflicts []Conflict
}

// EpicMerge returns the epic's newest merge task, or nil.
func (s *Store) EpicMerge(epicID int64) (*MergeWork, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'merge' ORDER BY id DESC LIMIT 1`, epicID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m := &MergeWork{Task: t}
	if m.Runs, err = s.Runs(t.ID); err != nil {
		return nil, err
	}
	if m.Conflicts, err = s.MergeConflicts(t.ID); err != nil {
		return nil, err
	}
	return m, nil
}
