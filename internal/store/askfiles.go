package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// AskFileInput is one ask file a build run's commit changes against the
// base branch, with its diff (RL-29).
type AskFileInput struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// maxAskDiff caps one stored diff; the worker cuts it first.
const maxAskDiff = 64 << 10

func checkAskFiles(rep *Report) []string {
	var p []string
	if len(rep.AskFiles) > 200 {
		p = append(p, "a build report lists at most 200 ask files")
	}
	seen := map[string]bool{}
	for i := range rep.AskFiles {
		f := &rep.AskFiles[i]
		f.Path = strings.TrimSpace(f.Path)
		if f.Path == "" || seen[f.Path] {
			p = append(p, fmt.Sprintf("ask file %d needs a path of its own", i+1))
		}
		seen[f.Path] = true
		f.Diff = clipText(f.Diff, maxAskDiff)
	}
	return p
}

func saveAskFiles(tx *sql.Tx, runID int64, files []AskFileInput) error {
	for _, f := range files {
		if _, err := tx.Exec(`INSERT INTO run_ask_files(run_id, path, diff) VALUES (?, ?, ?)`, runID, f.Path, f.Diff); err != nil {
			return err
		}
	}
	return nil
}

// EpicAskFiles returns the ask files the epic's last build commit changes,
// with that commit (RL-30). The review page shows them first.
func (s *Store) EpicAskFiles(epicID int64) (string, []AskFileInput, error) {
	var runID int64
	var commit string
	err := s.db.QueryRow(`SELECT r.id, r.commit_sha FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'build' AND r.outcome = 'success' AND r.commit_sha <> ''
		ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, epicID).Scan(&runID, &commit)
	if err == sql.ErrNoRows {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	files, err := askFilesOf(s.db, runID)
	return commit, files, err
}

func askFilesOf(q querier, runID int64) ([]AskFileInput, error) {
	rows, err := q.Query(`SELECT path, diff FROM run_ask_files WHERE run_id = ? ORDER BY path`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AskFileInput
	for rows.Next() {
		var f AskFileInput
		if err := rows.Scan(&f.Path, &f.Diff); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// askApproved is the commit whose ask files the human approved.
func askApproved(q querier, epicID int64) (string, error) {
	var c string
	err := q.QueryRow(`SELECT ask_approved_commit FROM epics WHERE id = ?`, epicID).Scan(&c)
	return c, err
}

// StartPlanningFromFix starts a plan task for the requirements of a fix's
// tests, with the text the fix gave on why it needs protected files
// (RL-32).
func (s *Store) StartPlanningFromFix(taskID int64, who string) (int64, error) {
	task, err := s.Task(taskID)
	if err != nil {
		return 0, err
	}
	if task.Kind != KindFix {
		return 0, conflict("only a fix task can start planning this way")
	}
	note, err := s.FixNeedsPlanning(taskID)
	if err != nil {
		return 0, err
	}
	if note == "" {
		return 0, conflict("this fix did not say that it needs planning")
	}
	tests, err := failedTests(s.db, taskID)
	if err != nil {
		return 0, err
	}
	seen := map[int64]bool{}
	var numbers []int64
	for _, t := range tests {
		if !seen[t.RequirementNumber] {
			seen[t.RequirementNumber] = true
			numbers = append(numbers, t.RequirementNumber)
		}
	}
	id, err := s.StartPlanning(task.ProjectID, numbers, who)
	if err != nil {
		return 0, err
	}
	brief := fmt.Sprintf("Started from fix task #%d, which needs protected files:\n%s", taskID, note)
	return id, s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE tasks SET brief = ? WHERE id = ?`, brief, id)
		return err
	})
}

// FixNeedsPlanning is the newest text a fix run gave on why it needs
// protected files, or empty.
func (s *Store) FixNeedsPlanning(taskID int64) (string, error) {
	var note string
	err := s.db.QueryRow(`SELECT needs_planning FROM runs WHERE task_id = ? AND needs_planning <> '' ORDER BY id DESC LIMIT 1`, taskID).Scan(&note)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return note, err
}
