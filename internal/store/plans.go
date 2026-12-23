package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// PlanReason is why a plan did not cover a requirement (RQ-10).
type PlanReason struct {
	TaskID  int64
	Version int
	Reason  string
	At      string
}

// NotCoveredInput is a plan report's reason why a requirement has no epic.
type NotCoveredInput struct {
	Requirement int64  `json:"requirement"`
	Reason      string `json:"reason"`
}

// PlanContext is what a plan claim adds (RQ-8). Each requirement holds
// only the approved version the claim gave.
type PlanContext struct {
	ToPlan   []Requirement
	Others   []Requirement
	Epics    []Epic
	Rejected []RejectedEpic
	// Note is the text a plan started from a fix carries (RL-32).
	Note string
}

// RejectedEpic is a rejected epic with the human's feedback.
type RejectedEpic struct {
	Number   int64
	Title    string
	Goal     string
	Feedback string
}

// StartPlanning creates one plan task holding the picked requirements,
// which must be uncovered or failing (RQ-7).
func (s *Store) StartPlanning(projectID int64, numbers []int64, who string) (int64, error) {
	if len(numbers) == 0 {
		return 0, &ValidationError{Problems: []string{"pick at least one requirement to plan"}}
	}
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		reqs, err := loadRequirements(tx, projectID, 0)
		if err != nil {
			return err
		}
		byNumber := map[int64]Requirement{}
		for _, r := range reqs {
			byNumber[r.Number] = r
		}
		var p []string
		for _, n := range numbers {
			r, ok := byNumber[n]
			if !ok || (r.Progress != ProgressUncovered && r.Progress != ProgressFailing) {
				p = append(p, fmt.Sprintf("R%d is not uncovered or failing, so it cannot be planned", n))
			}
		}
		if len(p) > 0 {
			return &ValidationError{Problems: p}
		}
		var ids []int64
		for _, n := range numbers {
			ids = append(ids, byNumber[n].ID)
		}
		id, err = createPlanTask(tx, projectID, ids, who, ts(s.Now()))
		return err
	})
	return id, err
}

// createPlanTask makes one ready plan task holding the requirements and
// records the approved versions it holds (once-per-version planning).
func createPlanTask(tx *sql.Tx, projectID int64, reqIDs []int64, who, now string) (int64, error) {
	id, err := insertTask(tx, Task{Kind: KindPlan, ProjectID: projectID, Priority: 3}, TaskReady, who, now)
	if isUniqueViolation(err) {
		return 0, conflict("this project already has a plan task that is not done or cancelled")
	}
	if err != nil {
		return 0, err
	}
	for _, rid := range reqIDs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO plan_requirements(task_id, requirement_id) VALUES (?, ?)`, id, rid); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
			SELECT ?, requirement_id, id FROM requirement_versions WHERE requirement_id = ? AND state = 'approved'`, id, rid); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// recordPlanVersions adds the versions a plan claim gave for the
// requirements the task holds.
func recordPlanVersions(tx *sql.Tx, runID, taskID int64) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
		SELECT ?, rv.requirement_id, rv.version_id FROM run_versions rv
		JOIN plan_requirements p ON p.task_id = ? AND p.requirement_id = rv.requirement_id
		WHERE rv.run_id = ?`, taskID, taskID, runID)
	return err
}

// PlanRequirements returns the numbers of the requirements a plan task
// holds.
func (s *Store) PlanRequirements(taskID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT r.number FROM plan_requirements p JOIN requirements r ON r.id = p.requirement_id WHERE p.task_id = ? ORDER BY r.number`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// recordRunVersions keeps the approved versions a plan claim gives, so its
// report links epics to what the worker saw (RQ-5).
func recordRunVersions(tx *sql.Tx, runID, projectID int64) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO run_versions(run_id, requirement_id, version_id)
		SELECT ?, r.id, v.id FROM requirements r JOIN requirement_versions v ON v.requirement_id = r.id
		WHERE r.project_id = ? AND v.state = 'approved'`, runID, projectID)
	return err
}

// runVersions maps requirement number to the version ID a run was given.
func runVersions(q querier, runID int64) (map[int64]int64, error) {
	rows, err := q.Query(`SELECT r.number, rv.version_id FROM run_versions rv JOIN requirements r ON r.id = rv.requirement_id WHERE rv.run_id = ?`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var n, v int64
		if err := rows.Scan(&n, &v); err != nil {
			return nil, err
		}
		out[n] = v
	}
	return out, rows.Err()
}

// planContext assembles a plan claim's content from the versions the run
// was given.
func (s *Store) planContext(task Task, runID int64) (*PlanContext, error) {
	given, err := runVersions(s.db, runID)
	if err != nil {
		return nil, err
	}
	toPlan, err := s.PlanRequirements(task.ID)
	if err != nil {
		return nil, err
	}
	planned := map[int64]bool{}
	for _, n := range toPlan {
		planned[n] = true
	}
	all, err := s.Requirements(task.ProjectID)
	if err != nil {
		return nil, err
	}
	pc := &PlanContext{Note: task.Brief}
	for _, r := range all {
		vid, ok := given[r.Number]
		if !ok {
			continue
		}
		for _, v := range r.Versions {
			if v.ID == vid {
				r.Versions = []Version{v}
				break
			}
		}
		if planned[r.Number] {
			pc.ToPlan = append(pc.ToPlan, r)
		} else {
			pc.Others = append(pc.Others, r)
		}
	}
	if pc.Epics, err = s.Epics(task.ProjectID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT e.number, e.title, e.goal, ev.note FROM epic_events ev JOIN epics e ON e.id = ev.epic_id
		WHERE e.project_id = ? AND ev.to_state = 'rejected' ORDER BY e.number`, task.ProjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r RejectedEpic
		if err := rows.Scan(&r.Number, &r.Title, &r.Goal, &r.Feedback); err != nil {
			return nil, err
		}
		pc.Rejected = append(pc.Rejected, r)
	}
	return pc, rows.Err()
}

// acceptPlan checks a plan success report and creates all its epics as
// proposed in one step (RQ-9, RQ-10).
func acceptPlan(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) ([]string, error) {
	given, err := runVersions(tx, runID)
	if err != nil {
		return nil, err
	}
	var toPlan []int64
	rows, err := tx.Query(`SELECT r.number FROM plan_requirements p JOIN requirements r ON r.id = p.requirement_id WHERE p.task_id = ? ORDER BY r.number`, task.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		toPlan = append(toPlan, n)
	}
	rows.Close()
	existing, err := epicIDsByNumber(tx, task.ProjectID)
	if err != nil {
		return nil, err
	}

	var p []string
	keys := map[string]bool{}
	covered := map[int64]bool{}
	deps := map[string][]string{}
	for i := range rep.Epics {
		in := &rep.Epics[i]
		label := fmt.Sprintf("epic %d", i+1)
		p = append(p, in.clean(label, true)...)
		if in.Key == "" {
			in.Key = fmt.Sprintf("E%d", i+1)
		}
		if keys[in.Key] {
			p = append(p, fmt.Sprintf("%s: key %q is given twice", label, in.Key))
		}
		keys[in.Key] = true
		p = append(p, checkEpicImages(label, in.Images)...)
		for _, n := range in.Requirements {
			if _, ok := given[n]; !ok {
				p = append(p, fmt.Sprintf("%s: R%d was not given to this task as an approved requirement", label, n))
			}
			covered[n] = true
		}
		for _, n := range in.DependsOnEpics {
			if _, ok := existing[n]; !ok {
				p = append(p, fmt.Sprintf("%s: there is no epic E%d in this project", label, n))
			}
		}
		deps[in.Key] = in.DependsOn
	}
	for _, in := range rep.Epics {
		for _, k := range in.DependsOn {
			if !keys[k] {
				p = append(p, fmt.Sprintf("epic %s: depends on %q, which is not an epic in this report", in.Key, k))
			}
		}
	}
	if hasCircle(deps) {
		p = append(p, "the epic dependencies form a circle")
	}
	reasons := map[int64]string{}
	inPlan := map[int64]bool{}
	for _, n := range toPlan {
		inPlan[n] = true
	}
	for _, nc := range rep.NotCovered {
		nc.Reason = strings.TrimSpace(nc.Reason)
		if !inPlan[nc.Requirement] {
			p = append(p, fmt.Sprintf("R%d is not a requirement to plan in this task", nc.Requirement))
		}
		if nc.Reason == "" {
			p = append(p, fmt.Sprintf("R%d: the reason why it is not covered is empty", nc.Requirement))
		}
		reasons[nc.Requirement] = nc.Reason
	}
	for _, n := range toPlan {
		if !covered[n] && reasons[n] == "" {
			p = append(p, fmt.Sprintf("R%d is neither covered by an epic nor given a reason why not", n))
		}
	}
	if len(p) > 0 {
		return p, nil
	}

	ids := map[string]int64{}
	for _, in := range rep.Epics {
		links := map[int64]int64{}
		for _, n := range in.Requirements {
			links[n] = given[n]
		}
		id, _, err := insertEpic(tx, task.ProjectID, task.ID, in, links, who, now)
		if err != nil {
			return nil, err
		}
		ids[in.Key] = id
		if _, err := tx.Exec(`INSERT OR IGNORE INTO plan_versions(task_id, requirement_id, version_id)
			SELECT ?, requirement_id, version_id FROM epic_requirements WHERE epic_id = ?`, task.ID, id); err != nil {
			return nil, err
		}
		if err := insertEpicImages(tx, id, in.Images, who, now); err != nil {
			return nil, err
		}
	}
	for _, in := range rep.Epics {
		var d []int64
		for _, k := range in.DependsOn {
			d = append(d, ids[k])
		}
		for _, n := range in.DependsOnEpics {
			d = append(d, existing[n])
		}
		if err := setEpicDependencies(tx, ids[in.Key], d); err != nil {
			return nil, err
		}
	}
	for n, reason := range reasons {
		if _, err := tx.Exec(`INSERT INTO plan_reasons(task_id, requirement_id, version_id, reason, at)
			SELECT ?, requirement_id, id, ?, ? FROM requirement_versions WHERE id = ?`, task.ID, reason, now, given[n]); err != nil {
			return nil, err
		}
	}
	return nil, setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("proposed %d epics", len(rep.Epics)), now)
}

// checkEpicImages lists what is wrong with an epic's diagrams.
func checkEpicImages(label string, imgs []ReportImage) []string {
	var p []string
	if len(imgs) > MaxReportImages {
		p = append(p, fmt.Sprintf("%s: an epic can have %d diagrams at most, and %d were sent", label, MaxReportImages, len(imgs)))
	}
	for i := range imgs {
		imgs[i].Name = CleanImageName(imgs[i].Name)
		if why := CheckCaption(imgs[i].Caption); why != "" {
			p = append(p, fmt.Sprintf("%s, image %d: %s", label, i+1, why))
		}
	}
	return p
}
