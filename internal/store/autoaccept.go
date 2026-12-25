package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// waitReasons lists every reason an epic in review must wait for the human
// instead of being accepted by the project's setting (R49). Empty means it
// can be accepted. Anything the hub can't confirm is a reason.
func waitReasons(q querier, e Epic, approveProtected bool) ([]string, error) {
	var out []string
	runID, last, err := reviewRun(q, e.ID)
	if err != nil {
		return nil, err
	}
	if last == "" {
		out = append(out, "The epic has no commit to merge.")
	}
	if e.NotReviewed != "" {
		out = append(out, "The epic was not reviewed: "+e.NotReviewed+".")
	} else {
		rs, err := reviewReasons(q, e, last)
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
	}
	if runID != 0 && !approveProtected {
		ask, err := askFilesOf(q, runID)
		if err != nil {
			return nil, err
		}
		if len(ask) > 0 {
			paths := make([]string, len(ask))
			for i, f := range ask {
				paths[i] = f.Path
			}
			out = append(out, "Protected files need your approval: "+strings.Join(paths, ", ")+".")
		}
	}
	return out, nil
}

// reviewReasons checks the newest review report of the epic's cycle.
func reviewReasons(q querier, e Epic, last string) ([]string, error) {
	var taskID int64
	var state, commit string
	var round int
	err := q.QueryRow(`SELECT id, state, review_commit, round FROM tasks WHERE epic_id = ? AND kind = 'review' AND cycle = ? ORDER BY id DESC LIMIT 1`,
		e.ID, e.Cycle).Scan(&taskID, &state, &commit, &round)
	if err == sql.ErrNoRows {
		return []string{"The epic was not reviewed: there is no review of this cycle."}, nil
	}
	if err != nil {
		return nil, err
	}
	if state != TaskDone {
		return []string{"The epic was not reviewed: the newest review is " + state + "."}, nil
	}
	var run sql.NullInt64
	if err := q.QueryRow(`SELECT MAX(r.id) FROM runs r WHERE r.task_id = ? AND r.outcome = 'success'
		AND EXISTS (SELECT 1 FROM review_tried x WHERE x.run_id = r.id)`, taskID).Scan(&run); err != nil {
		return nil, err
	}
	if !run.Valid {
		return []string{"The epic was not reviewed: the hub has no stored review report to confirm."}, nil
	}
	if commit == "" {
		return []string{"The epic was not reviewed: the hub can't confirm which commit the review looked at."}, nil
	}
	var out []string
	rr := ReviewReport{RunID: run.Int64, Round: round}
	if rr.Round < 1 {
		rr.Round = 1
	}
	if rr.Findings, err = reviewFindingsOf(q, rr.RunID, false); err != nil {
		return nil, err
	}
	if err := fixedAndLeft(q, &rr); err != nil {
		return nil, err
	}
	if len(rr.Left) > 0 {
		out = append(out, fmt.Sprintf("A blocking finding is left (%d).", len(rr.Left)))
	}
	if last != "" && commit != last {
		out = append(out, fmt.Sprintf("The newest commit %s was not reviewed; the review looked at %s.", last, commit))
	}
	return out, nil
}

// autoAcceptEpics accepts every epic of the project in review that has no
// reason to wait, by the project's setting, when accept finished epics is on.
// Call it only when a run's outcome and commit are stored (R49).
func autoAcceptEpics(tx *sql.Tx, projectID int64, now string) error {
	on, err := stepOn(tx, projectID, StepAcceptEpics)
	if err != nil || !on {
		return err
	}
	approve, err := stepOn(tx, projectID, StepApproveProtected)
	if err != nil {
		return err
	}
	epics, err := loadEpics(tx, projectID, 0)
	if err != nil {
		return err
	}
	for _, e := range epics {
		if e.State != EpicReview {
			continue
		}
		reasons, err := waitReasons(tx, e, approve)
		if err != nil {
			return err
		}
		if len(reasons) > 0 {
			continue
		}
		_, last, err := reviewRun(tx, e.ID)
		if err != nil {
			return err
		}
		if err := acceptEpicTx(tx, e, last, "", SettingActor, now); err != nil {
			return err
		}
	}
	return nil
}

// EpicWaitReasons returns why an epic in review is not accepted
// automatically, or none when it is not in review or the step is off.
func (s *Store) EpicWaitReasons(epicID int64) ([]string, error) {
	e, err := epicByID(s.db, epicID)
	if err != nil {
		return nil, err
	}
	if e.State != EpicReview {
		return nil, nil
	}
	on, err := stepOn(s.db, e.ProjectID, StepAcceptEpics)
	if err != nil || !on {
		return nil, err
	}
	approve, err := stepOn(s.db, e.ProjectID, StepApproveProtected)
	if err != nil {
		return nil, err
	}
	return waitReasons(s.db, e, approve)
}
