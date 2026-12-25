package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Keys of the steps that can run without the human (R45).
const (
	StepApproveDrafts    = "approve_drafts"
	StepStartPlanning    = "start_planning"
	StepApproveEpics     = "approve_epics"
	StepAcceptEpics      = "accept_epics"
	StepApproveProtected = "approve_protected"
	StepRelease          = "release"
)

// AutoStep is one step that can run without the human, and whether it is on
// for a project. Available is false for steps built in a later epic.
type AutoStep struct {
	Key       string
	Label     string
	Available bool
	On        bool
}

// autoStepList names the six steps in page order.
var autoStepList = []AutoStep{
	{Key: StepApproveDrafts, Label: "approve requirement drafts", Available: true},
	{Key: StepStartPlanning, Label: "start planning", Available: true},
	{Key: StepApproveEpics, Label: "approve proposed epics", Available: true},
	{Key: StepAcceptEpics, Label: "accept finished epics", Available: true},
	{Key: StepApproveProtected, Label: "approve protected files", Available: true},
	{Key: StepRelease, Label: "tag and deploy"},
}

// AutoStepEvent is one change of one step (R45).
type AutoStepEvent struct {
	Step  string
	Label string
	On    bool
	At    string
	Who   string
}

// AutoSteps returns the six steps with their state for a project.
func (s *Store) AutoSteps(projectID int64) ([]AutoStep, error) {
	return autoSteps(s.db, projectID)
}

type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func autoSteps(q queryer, projectID int64) ([]AutoStep, error) {
	rows, err := q.Query(`SELECT step FROM auto_steps WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	on := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		on[k] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]AutoStep, len(autoStepList))
	copy(out, autoStepList)
	for i := range out {
		out[i].On = on[out[i].Key]
	}
	return out, nil
}

// stepOn says if a step is on for a project; it works inside a transaction.
func stepOn(q querier, projectID int64, step string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM auto_steps WHERE project_id = ? AND step = ?`, projectID, step).Scan(&n)
	return n > 0, err
}

// AutoStepEvents returns a project's tick changes, newest first.
func (s *Store) AutoStepEvents(projectID int64) ([]AutoStepEvent, error) {
	rows, err := s.db.Query(`SELECT step, turned_on, at, who FROM auto_step_events WHERE project_id = ? ORDER BY id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutoStepEvent
	for rows.Next() {
		var e AutoStepEvent
		if err := rows.Scan(&e.Step, &e.On, &e.At, &e.Who); err != nil {
			return nil, err
		}
		e.Label = e.Step
		for _, st := range autoStepList {
			if st.Key == e.Step {
				e.Label = st.Label
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetAutoSteps makes the given keys the whole set of steps that are on for a
// project, by the human. It records an event only for steps that change. An
// unknown or unavailable step saves nothing.
func (s *Store) SetAutoSteps(projectID int64, steps []string, who string) error {
	want := map[string]bool{}
	for _, k := range steps {
		found := false
		for _, st := range autoStepList {
			if st.Key == k {
				found = true
				if !st.Available {
					return &ValidationError{Problems: []string{fmt.Sprintf("the step %q comes later and can't be turned on yet", st.Label)}}
				}
			}
		}
		if !found {
			return &ValidationError{Problems: []string{fmt.Sprintf("unknown step %q", k)}}
		}
		want[k] = true
	}
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRow(`SELECT 1 FROM projects WHERE id = ?`, projectID).Scan(&one); err == sql.ErrNoRows {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		now := ts(s.Now())
		cur, err := autoSteps(tx, projectID)
		if err != nil {
			return err
		}
		for _, st := range cur {
			if st.On == want[st.Key] {
				continue
			}
			if want[st.Key] {
				_, err = tx.Exec(`INSERT INTO auto_steps(project_id, step) VALUES (?, ?)`, projectID, st.Key)
			} else {
				_, err = tx.Exec(`DELETE FROM auto_steps WHERE project_id = ? AND step = ?`, projectID, st.Key)
			}
			if err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT INTO auto_step_events(project_id, step, turned_on, at, who) VALUES (?, ?, ?, ?, ?)`,
				projectID, st.Key, want[st.Key], now, who); err != nil {
				return err
			}
		}
		return applyAutoSteps(tx, projectID, limits.RoundLimit, now)
	})
}

func isWorkerActor(a string) bool { return strings.HasPrefix(a, "worker:") }

// applyAutoSteps does what the project's ticks allow for what is waiting:
// approve worker drafts, then proposed epics. It is safe to repeat.
func applyAutoSteps(tx *sql.Tx, projectID int64, roundLimit int, now string) error {
	steps, err := autoSteps(tx, projectID)
	if err != nil {
		return err
	}
	on := map[string]bool{}
	for _, st := range steps {
		on[st.Key] = st.On
	}
	if on[StepApproveDrafts] {
		reqs, err := loadRequirements(tx, projectID, 0)
		if err != nil {
			return err
		}
		for _, r := range reqs {
			d := r.Draft
			if d == nil || len(d.Tests) == 0 || !isWorkerActor(d.CreatedBy) || !isWorkerActor(d.UpdatedBy) {
				continue
			}
			if err := approveDraftTx(tx, r, SettingActor, now); err != nil {
				return err
			}
		}
	}
	if on[StepApproveEpics] {
		approved := false
		epics, err := loadEpics(tx, projectID, 0)
		if err != nil {
			return err
		}
		for _, e := range epics {
			if e.State != EpicProposed {
				continue
			}
			if err := approveEpicTx(tx, e, roundLimit, SettingActor, now); err != nil {
				return err
			}
			approved = true
		}
		if approved {
			if err := refreshReadiness(tx, projectID, ServerActor, now); err != nil {
				return err
			}
		}
	}
	if on[StepAcceptEpics] {
		if err := autoAcceptEpics(tx, projectID, now); err != nil {
			return err
		}
	}
	if on[StepStartPlanning] {
		return autoPlan(tx, projectID, now)
	}
	return nil
}

// autoPlan makes one plan task for the uncovered requirements whose approved
// version no plan task has held. It waits while a plan task is unfinished.
func autoPlan(tx *sql.Tx, projectID int64, now string) error {
	var open int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE project_id = ? AND kind = ? AND state NOT IN (?, ?)`,
		projectID, KindPlan, TaskDone, TaskCancelled).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return nil
	}
	reqs, err := loadRequirements(tx, projectID, 0)
	if err != nil {
		return err
	}
	var ids []int64
	for _, r := range reqs {
		if r.Progress != ProgressUncovered || r.Approved == nil {
			continue
		}
		var held int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM plan_versions WHERE version_id = ?`, r.Approved.ID).Scan(&held); err != nil {
			return err
		}
		if held == 0 {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err = createPlanTask(tx, projectID, ids, SettingActor, now)
	return err
}
