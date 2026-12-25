package store

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Epic states (req-task-queue.md, "Epic states").
const (
	EpicProposed  = "proposed"
	EpicApproved  = "approved"
	EpicRejected  = "rejected"
	EpicActive    = "active"
	EpicPaused    = "paused"
	EpicReview    = "review"
	EpicAccepted  = "accepted"
	EpicDone      = "done"
	EpicCancelled = "cancelled"
)

// Epic is a larger goal in one project (TQ-27).
type Epic struct {
	ID            int64
	ProjectID     int64
	Number        int64
	State         string
	Title         string
	Goal          string
	Criteria      string
	TestNote      string
	Priority      int
	Branch        string
	PlanTaskID    int64
	RoundsAllowed int
	CreatedAt     string
	// Cycle counts send backs: 1 until the first (TQ-64).
	Cycle int
	// AcceptedCommit is the commit the human accepted; the merge uses it.
	AcceptedCommit string
	// NotReviewed is why the epic went to the human without a review, or "".
	NotReviewed string

	Requirements []EpicRequirement
	DependsOn    []EpicRef

	// Worked out on load.
	Finished, Total int  // build tasks: finished of those not cancelled (TQ-36)
	Stuck           bool // it has a stuck task (TQ-36)
	Round           int  // the latest split round in this cycle, 0 before the first
	AtLimit         bool // the last check blocked in the last allowed round (TQ-57)
}

// EpicRequirement is the requirement version an epic fulfils. Changed is
// set when that version is no longer the approved one (RQ-5).
type EpicRequirement struct {
	RequirementID int64
	Number        int64
	VersionID     int64
	Version       int
	Title         string
	Changed       bool
}

// EpicRef names another epic.
type EpicRef struct {
	ID     int64
	Number int64
	Title  string
	State  string
}

// RequirementChanged says if any requirement the epic links to has a newer
// approved version, or none (RQ-5).
func (e Epic) RequirementChanged() bool {
	for _, r := range e.Requirements {
		if r.Changed {
			return true
		}
	}
	return false
}

// Live says if the epic still counts for its requirements: it is not
// rejected or cancelled.
func (e Epic) Live() bool { return e.State != EpicRejected && e.State != EpicCancelled }

// Final says if the epic can no longer change state.
func (e Epic) Final() bool {
	return e.State == EpicDone || e.State == EpicRejected || e.State == EpicCancelled
}

// MaxTitle is the longest an epic's title may be, in characters (TQ-27).
const MaxTitle = 60

// TitleFrom makes a title from a goal: its first line, cut at a word to at
// most MaxTitle characters. Migration 0004 does the same in SQL.
func TitleFrom(goal string) string {
	line, _, _ := strings.Cut(goal, "\n")
	r := []rune(strings.Trim(line, " "))
	if len(r) <= MaxTitle {
		return string(r)
	}
	for i := MaxTitle; i >= 1; i-- {
		if r[i] == ' ' {
			return strings.TrimRight(string(r[:i]), " ,;:-")
		}
	}
	return string(r[:MaxTitle])
}

// checkTitle lists what TQ-27 finds wrong with a title.
func checkTitle(label, title string) []string {
	if title == "" {
		return []string{label + ": title is required"}
	}
	if n := utf8.RuneCountInString(title); n > MaxTitle {
		return []string{fmt.Sprintf("%s: the title has %d characters; at most %d are allowed", label, n, MaxTitle)}
	}
	return nil
}

// EpicInput is an epic as the human's form or a plan report gives it.
type EpicInput struct {
	// Key names the epic within one plan report (E1, E2, ...), so other
	// epics in it can depend on it.
	Key      string `json:"key,omitempty"`
	Title    string `json:"title,omitempty"`
	Goal     string `json:"goal"`
	Criteria string `json:"criteria"`
	TestNote string `json:"test_note"`
	Priority int    `json:"priority"`
	// Requirements are requirement numbers.
	Requirements []int64 `json:"requirements"`
	// DependsOn are keys of epics in the same report.
	DependsOn []string `json:"depends_on,omitempty"`
	// DependsOnEpics are numbers of epics that already exist.
	DependsOnEpics []int64 `json:"depends_on_epics,omitempty"`
	// Images are diagrams with captions, in a plan report only (RQ-9).
	Images []ReportImage `json:"images,omitempty"`
}

// clean trims the input and lists what TQ-27 finds wrong with it. With
// fromGoal, a missing title is made from the goal, as for a plan report
// from a worker that sends none; a title that is too long is still
// refused.
func (in *EpicInput) clean(label string, fromGoal bool) []string {
	in.Key = strings.TrimSpace(in.Key)
	in.Title = strings.TrimSpace(in.Title)
	in.Goal = strings.TrimSpace(in.Goal)
	in.Criteria = strings.TrimSpace(in.Criteria)
	in.TestNote = strings.TrimSpace(in.TestNote)
	if in.Title == "" && fromGoal {
		in.Title = TitleFrom(in.Goal)
	}
	p := checkTitle(label, in.Title)
	if in.Goal == "" {
		p = append(p, label+": goal is required")
	}
	if in.Criteria == "" {
		p = append(p, label+": acceptance criteria are required")
	}
	if in.TestNote == "" {
		p = append(p, label+": test note is required")
	}
	if in.Priority < 1 || in.Priority > 5 {
		p = append(p, label+": priority must be 1 to 5")
	}
	if len(in.Requirements) == 0 {
		p = append(p, label+": at least one requirement is required")
	}
	return p
}

// EpicEvent is one line of an epic's history.
type EpicEvent struct {
	From string
	To   string
	At   string
	Who  string
	Note string
}

func addEpicEvent(tx *sql.Tx, epicID int64, from, to, who, note, now string) error {
	_, err := tx.Exec(`INSERT INTO epic_events(epic_id, from_state, to_state, at, who, note) VALUES (?, ?, ?, ?, ?, ?)`,
		epicID, from, to, now, who, note)
	return err
}

// setEpicState moves an epic from one of the given states and records it.
func setEpicState(tx *sql.Tx, e Epic, to, who, note, now string, from ...string) error {
	ok := false
	for _, f := range from {
		ok = ok || e.State == f
	}
	if !ok {
		return conflict(fmt.Sprintf("epic E%d is %s and cannot become %s", e.Number, e.State, to))
	}
	if _, err := tx.Exec(`UPDATE epics SET state = ? WHERE id = ? AND state = ?`, to, e.ID, e.State); err != nil {
		return err
	}
	return addEpicEvent(tx, e.ID, e.State, to, who, note, now)
}

// branchName makes an epic branch name, unique in the project because it
// holds the epic's number (TQ-53). It is made once, when the epic is
// created; a later title change never changes it.
func branchName(number int64, title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 30 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return fmt.Sprintf("epic/%d", number)
	}
	return fmt.Sprintf("epic/%d-%s", number, slug)
}

// insertEpic adds a proposed epic. links maps requirement number to the
// version to link. Dependencies are added by the caller.
func insertEpic(tx *sql.Tx, projectID, planTaskID int64, in EpicInput, links map[int64]int64, who, now string) (int64, int64, error) {
	number, err := nextNumber(tx, projectID, "next_epic_number")
	if err != nil {
		return 0, 0, err
	}
	var plan any
	if planTaskID != 0 {
		plan = planTaskID
	}
	res, err := tx.Exec(`INSERT INTO epics(project_id, number, state, title, goal, criteria, test_note, priority, branch, plan_task_id, created_at)
		VALUES (?, ?, 'proposed', ?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID, number, in.Title, in.Goal, in.Criteria, in.TestNote, in.Priority, branchName(number, in.Title), plan, now)
	if err != nil {
		return 0, 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, 0, err
	}
	if err := linkRequirements(tx, id, links); err != nil {
		return 0, 0, err
	}
	return id, number, addEpicEvent(tx, id, "", EpicProposed, who, "created", now)
}

// linkRequirements replaces an epic's requirement links.
func linkRequirements(tx *sql.Tx, epicID int64, links map[int64]int64) error {
	if _, err := tx.Exec(`DELETE FROM epic_requirements WHERE epic_id = ?`, epicID); err != nil {
		return err
	}
	for _, versionID := range links {
		if _, err := tx.Exec(`INSERT INTO epic_requirements(epic_id, requirement_id, version_id)
			SELECT ?, requirement_id, id FROM requirement_versions WHERE id = ?`, epicID, versionID); err != nil {
			return err
		}
	}
	return nil
}

// approvedVersions maps requirement number to approved version ID.
func approvedVersions(q querier, projectID int64) (map[int64]int64, error) {
	rows, err := q.Query(`SELECT r.number, v.id FROM requirements r JOIN requirement_versions v ON v.requirement_id = r.id
		WHERE r.project_id = ? AND v.state = 'approved'`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var n, id int64
		if err := rows.Scan(&n, &id); err != nil {
			return nil, err
		}
		out[n] = id
	}
	return out, rows.Err()
}

// epicIDsByNumber maps a project's epic numbers to IDs.
func epicIDsByNumber(q querier, projectID int64) (map[int64]int64, error) {
	rows, err := q.Query(`SELECT number, id FROM epics WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var n, id int64
		if err := rows.Scan(&n, &id); err != nil {
			return nil, err
		}
		out[n] = id
	}
	return out, rows.Err()
}

// setEpicDependencies replaces an epic's dependencies and refuses a circle
// (TQ-46). All IDs must be epics in the same project.
func setEpicDependencies(tx *sql.Tx, epicID int64, dependsOn []int64) error {
	if _, err := tx.Exec(`DELETE FROM epic_dependencies WHERE epic_id = ?`, epicID); err != nil {
		return err
	}
	for _, d := range dependsOn {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO epic_dependencies(epic_id, depends_on) VALUES (?, ?)`, epicID, d); err != nil {
			return err
		}
	}
	return epicCircle(tx, epicID)
}

// epicCircle refuses a dependency circle that goes through epicID.
func epicCircle(q querier, epicID int64) error {
	var circle bool
	err := q.QueryRow(`WITH RECURSIVE reach(id) AS (
			SELECT depends_on FROM epic_dependencies WHERE epic_id = ?
			UNION SELECT d.depends_on FROM epic_dependencies d JOIN reach ON d.epic_id = reach.id)
		SELECT EXISTS (SELECT 1 FROM reach WHERE id = ?)`, epicID, epicID).Scan(&circle)
	if err != nil {
		return err
	}
	if circle {
		return &ValidationError{Problems: []string{"these dependencies form a circle"}}
	}
	return nil
}

// UpdateEpic saves the human's edit (TQ-26). The title can change in
// every state that is not final, and never changes the branch name. The
// rest depends on the state: everything while proposed; priority and
// dependencies while approved; priority while active or paused.
func (s *Store) UpdateEpic(epicID int64, in EpicInput, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		now := ts(s.Now())
		in.Title = strings.TrimSpace(in.Title)
		var changed []string
		switch e.State {
		case EpicProposed:
			if p := in.clean("epic", false); len(p) > 0 {
				return &ValidationError{Problems: p}
			}
			approved, err := approvedVersions(tx, e.ProjectID)
			if err != nil {
				return err
			}
			links := map[int64]int64{}
			var p []string
			for _, n := range in.Requirements {
				v, ok := approved[n]
				if !ok {
					p = append(p, fmt.Sprintf("R%d has no approved version", n))
				}
				links[n] = v
			}
			if len(p) > 0 {
				return &ValidationError{Problems: p}
			}
			if _, err := tx.Exec(`UPDATE epics SET goal = ?, criteria = ?, test_note = ? WHERE id = ?`, in.Goal, in.Criteria, in.TestNote, e.ID); err != nil {
				return err
			}
			if err := linkRequirements(tx, e.ID, links); err != nil {
				return err
			}
			changed = append(changed, "goal, criteria, test note, requirements")
		case EpicApproved, EpicActive, EpicPaused:
			p := checkTitle("epic", in.Title)
			if in.Priority < 1 || in.Priority > 5 {
				p = append(p, "priority must be 1 to 5")
			}
			if len(p) > 0 {
				return &ValidationError{Problems: p}
			}
		case EpicReview, EpicAccepted:
			if p := checkTitle("epic", in.Title); len(p) > 0 {
				return &ValidationError{Problems: p}
			}
			in.Priority = e.Priority
		default:
			return conflict(fmt.Sprintf("epic E%d is %s and cannot be edited", e.Number, e.State))
		}
		if in.Title != e.Title {
			if _, err := tx.Exec(`UPDATE epics SET title = ? WHERE id = ?`, in.Title, e.ID); err != nil {
				return err
			}
			changed = append(changed, fmt.Sprintf("title %q to %q", e.Title, in.Title))
		}
		if in.Priority != e.Priority {
			if _, err := tx.Exec(`UPDATE epics SET priority = ? WHERE id = ?`, in.Priority, e.ID); err != nil {
				return err
			}
			changed = append(changed, fmt.Sprintf("priority %d to %d", e.Priority, in.Priority))
		}
		if e.State == EpicProposed || e.State == EpicApproved {
			ids, err := epicIDsByNumber(tx, e.ProjectID)
			if err != nil {
				return err
			}
			var deps []int64
			for _, n := range in.DependsOnEpics {
				id, ok := ids[n]
				if !ok {
					return &ValidationError{Problems: []string{fmt.Sprintf("there is no epic E%d in this project", n)}}
				}
				deps = append(deps, id)
			}
			if err := setEpicDependencies(tx, e.ID, deps); err != nil {
				return err
			}
			changed = append(changed, "dependencies")
		}
		if len(changed) == 0 {
			changed = append(changed, "nothing changed")
		}
		if err := addEpicEvent(tx, e.ID, e.State, e.State, who, "edited: "+strings.Join(changed, "; "), now); err != nil {
			return err
		}
		return refreshReadiness(tx, e.ProjectID, who, now)
	})
}

// ApproveEpic approves a proposed epic and creates its first split task
// (TQ-40).
func (s *Store) ApproveEpic(epicID int64, who string) error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		now := ts(s.Now())
		if err := approveEpicTx(tx, e, limits.RoundLimit, who, now); err != nil {
			return err
		}
		return refreshReadiness(tx, e.ProjectID, who, now)
	})
}

// approveEpicTx approves a proposed epic and creates its first split task.
func approveEpicTx(tx *sql.Tx, e Epic, roundLimit int, who, now string) error {
	if err := setEpicState(tx, e, EpicApproved, who, "", now, EpicProposed); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE epics SET rounds_allowed = ? WHERE id = ?`, roundLimit, e.ID); err != nil {
		return err
	}
	_, err := createEpicTask(tx, KindSplit, e, 1, 0, who, now)
	return err
}

// RejectEpic rejects a proposed epic. Feedback is required (TQ-26).
func (s *Store) RejectEpic(epicID int64, feedback, who string) error {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return &ValidationError{Problems: []string{"feedback is required to reject an epic"}}
	}
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		return setEpicState(tx, e, EpicRejected, who, feedback, ts(s.Now()), EpicProposed)
	})
}

// SendBackEpic sends an epic in review back with the human's feedback, or
// an accepted one whose merge task failed (TQ-26). Feedback is required.
// The epic starts a new cycle: a new split task at round 1, which builds
// on the epic branch; earlier rounds stay readable but no longer count
// (TQ-40, TQ-64). A failed merge task is cancelled (TQ-43).
func (s *Store) SendBackEpic(epicID int64, feedback, who string) error {
	return s.SendBackEpicImages(epicID, feedback, who, nil)
}

// SendBackEpicImages is SendBackEpic with images attached to the feedback.
// The state change, image rows and links are made in one transaction; the
// images are linked to the send-back event itself.
func (s *Store) SendBackEpicImages(epicID int64, feedback, who string, images []Image) error {
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return &ValidationError{Problems: []string{"feedback is required to send an epic back"}}
	}
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		now := ts(s.Now())
		if e.State == EpicAccepted {
			merges, err := queryTasks(tx, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'merge' AND state NOT IN ('done', 'cancelled')`, e.ID)
			if err != nil {
				return err
			}
			if len(merges) == 0 || merges[0].State != TaskFailed {
				return conflict(fmt.Sprintf("epic E%d is accepted; it can be sent back only once its merge task has failed", e.Number))
			}
			if err := cancelTask(tx, merges[0], who, "epic sent back", now); err != nil {
				return err
			}
		}
		if err := setEpicState(tx, e, EpicApproved, who, feedback, now, EpicReview, EpicAccepted); err != nil {
			return err
		}
		if len(images) > 0 {
			var evID int64
			if err := tx.QueryRow(`SELECT id FROM epic_events WHERE epic_id = ? ORDER BY id DESC LIMIT 1`, e.ID).Scan(&evID); err != nil {
				return err
			}
			for i, im := range images {
				id, err := insertImage(tx, im, who, now)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO epic_event_images(event_id, image_id, position) VALUES (?, ?, ?)`, evID, id, i+1); err != nil {
					return err
				}
			}
		}
		failedReviews, err := queryTasks(tx, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'review' AND state = 'failed'`, e.ID)
		if err != nil {
			return err
		}
		for _, t := range failedReviews {
			if err := cancelTask(tx, t, who, "epic sent back", now); err != nil {
				return err
			}
		}
		e.Cycle++
		e.State = EpicApproved
		if _, err := tx.Exec(`UPDATE epics SET cycle = ?, rounds_allowed = ?, accepted_commit = '', ask_approved_commit = '', not_reviewed = '' WHERE id = ?`, e.Cycle, limits.RoundLimit, e.ID); err != nil {
			return err
		}
		if _, err := createEpicTask(tx, KindSplit, e, 1, 0, who, now); err != nil {
			return err
		}
		return refreshReadiness(tx, e.ProjectID, who, now)
	})
}

// PauseEpic pauses an active epic. Runs in progress carry on (TQ-28).
func (s *Store) PauseEpic(epicID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		return setEpicState(tx, e, EpicPaused, who, "", ts(s.Now()), EpicActive)
	})
}

// ResumeEpic makes a paused epic active again.
func (s *Store) ResumeEpic(epicID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		return setEpicState(tx, e, EpicActive, who, "", ts(s.Now()), EpicPaused)
	})
}

// CancelEpic cancels an epic and every task in it that is waiting, ready,
// running or failed (TQ-30), without contacting any worker (TQ-20).
func (s *Store) CancelEpic(epicID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		now := ts(s.Now())
		if err := setEpicState(tx, e, EpicCancelled, who, "", now, EpicProposed, EpicApproved, EpicActive, EpicPaused, EpicReview); err != nil {
			return err
		}
		tasks, err := queryTasks(tx, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND state IN ('waiting', 'ready', 'running', 'failed')`, e.ID)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if err := cancelTask(tx, t, who, "epic cancelled", now); err != nil {
				return err
			}
		}
		return refreshReadiness(tx, e.ProjectID, who, now)
	})
}

// Epic returns one epic, or ErrNotFound.
func (s *Store) Epic(id int64) (Epic, error) { return epicByID(s.db, id) }

func epicByID(q querier, id int64) (Epic, error) {
	es, err := loadEpics(q, 0, id)
	if err != nil {
		return Epic{}, err
	}
	if len(es) == 0 {
		return Epic{}, ErrNotFound
	}
	return es[0], nil
}

// Epics returns a project's epics by number.
func (s *Store) Epics(projectID int64) ([]Epic, error) { return loadEpics(s.db, projectID, 0) }

// loadEpics loads one epic (epicID > 0) or all of a project's.
func loadEpics(q querier, projectID, epicID int64) ([]Epic, error) {
	rows, err := q.Query(`SELECT id, project_id, number, state, title, goal, criteria, test_note, priority, branch, COALESCE(plan_task_id, 0), rounds_allowed, created_at,
		cycle, accepted_commit, not_reviewed,
		(SELECT COUNT(*) FROM tasks t WHERE t.epic_id = epics.id AND t.kind = 'build' AND t.state IN ('done', 'skipped')),
		(SELECT COUNT(*) FROM tasks t WHERE t.epic_id = epics.id AND t.kind = 'build' AND t.state <> 'cancelled'),
		(SELECT COALESCE(MAX(round), 0) FROM tasks t WHERE t.epic_id = epics.id AND t.kind = 'split' AND t.cycle = epics.cycle)
		FROM epics WHERE (? = 0 OR project_id = ?) AND (? = 0 OR id = ?) ORDER BY number`, projectID, projectID, epicID, epicID)
	if err != nil {
		return nil, err
	}
	var out []Epic
	for rows.Next() {
		var e Epic
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Number, &e.State, &e.Title, &e.Goal, &e.Criteria, &e.TestNote, &e.Priority, &e.Branch, &e.PlanTaskID,
			&e.RoundsAllowed, &e.CreatedAt, &e.Cycle, &e.AcceptedCommit, &e.NotReviewed, &e.Finished, &e.Total, &e.Round); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		e := &out[i]
		if e.Requirements, err = epicRequirements(q, e.ID); err != nil {
			return nil, err
		}
		if e.DependsOn, err = epicDependencies(q, e.ID); err != nil {
			return nil, err
		}
		if e.Stuck, err = epicStuck(q, e.ID); err != nil {
			return nil, err
		}
		if e.AtLimit, err = atRoundLimit(q, *e); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func epicRequirements(q querier, epicID int64) ([]EpicRequirement, error) {
	rows, err := q.Query(`SELECT r.id, r.number, v.id, v.version, v.title,
		NOT EXISTS (SELECT 1 FROM requirement_versions a WHERE a.id = v.id AND a.state = 'approved')
		FROM epic_requirements er JOIN requirements r ON r.id = er.requirement_id JOIN requirement_versions v ON v.id = er.version_id
		WHERE er.epic_id = ? ORDER BY r.number`, epicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpicRequirement
	for rows.Next() {
		var r EpicRequirement
		if err := rows.Scan(&r.RequirementID, &r.Number, &r.VersionID, &r.Version, &r.Title, &r.Changed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func epicDependencies(q querier, epicID int64) ([]EpicRef, error) {
	rows, err := q.Query(`SELECT e.id, e.number, e.title, e.state FROM epic_dependencies d JOIN epics e ON e.id = d.depends_on
		WHERE d.epic_id = ? ORDER BY e.number`, epicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpicRef
	for rows.Next() {
		var r EpicRef
		if err := rows.Scan(&r.ID, &r.Number, &r.Title, &r.State); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// stuckSQL is true for a waiting task with a dependency that is failed,
// cancelled or rejected (TQ-36): a build task's tasks, or a split task's
// epics.
const stuckSQL = `(t.state = 'waiting' AND (
	EXISTS (SELECT 1 FROM task_dependencies d JOIN tasks o ON o.id = d.depends_on WHERE d.task_id = t.id AND o.state IN ('failed', 'cancelled'))
	OR (t.kind = 'split' AND EXISTS (SELECT 1 FROM epic_dependencies d JOIN epics o ON o.id = d.depends_on
		WHERE d.epic_id = t.epic_id AND o.state IN ('rejected', 'cancelled')))))`

func epicStuck(q querier, epicID int64) (bool, error) {
	var stuck bool
	err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM tasks t WHERE t.epic_id = ? AND `+stuckSQL+`)`, epicID).Scan(&stuck)
	return stuck, err
}

// StuckTasks returns the IDs of a project's stuck tasks.
func (s *Store) StuckTasks(projectID int64) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT t.id FROM tasks t WHERE t.project_id = ? AND `+stuckSQL, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// refreshReadiness moves split and build tasks between waiting and ready
// as their dependencies are finished or not (TQ-5, TQ-46).
func refreshReadiness(tx *sql.Tx, projectID int64, who, now string) error {
	rows, err := tx.Query(`SELECT t.id, t.state,
		CASE WHEN t.kind = 'split' THEN NOT EXISTS (SELECT 1 FROM epic_dependencies d JOIN epics o ON o.id = d.depends_on
				WHERE d.epic_id = t.epic_id AND o.state <> 'done')
			ELSE NOT EXISTS (SELECT 1 FROM task_dependencies d JOIN tasks o ON o.id = d.depends_on
				WHERE d.task_id = t.id AND o.state NOT IN ('done', 'skipped')) END
		FROM tasks t WHERE t.project_id = ? AND t.kind IN ('split', 'build') AND t.state IN ('waiting', 'ready')`, projectID)
	if err != nil {
		return err
	}
	type move struct {
		id       int64
		from, to string
	}
	var moves []move
	for rows.Next() {
		var id int64
		var state string
		var free bool
		if err := rows.Scan(&id, &state, &free); err != nil {
			rows.Close()
			return err
		}
		switch {
		case free && state == TaskWaiting:
			moves = append(moves, move{id, TaskWaiting, TaskReady})
		case !free && state == TaskReady:
			moves = append(moves, move{id, TaskReady, TaskWaiting})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range moves {
		note := "dependencies finished"
		if m.to == TaskWaiting {
			note = "a dependency is not finished"
		}
		if err := setTaskState(tx, m.id, m.from, m.to, ServerActor, note, now); err != nil {
			return err
		}
	}
	return nil
}

// EpicEvents returns an epic's history, oldest first.
func (s *Store) EpicEvents(epicID int64) ([]EpicEvent, error) {
	rows, err := s.db.Query(`SELECT from_state, to_state, at, who, note FROM epic_events WHERE epic_id = ? ORDER BY id`, epicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EpicEvent
	for rows.Next() {
		var e EpicEvent
		if err := rows.Scan(&e.From, &e.To, &e.At, &e.Who, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EpicRefs returns every epic in a state, across projects, for "Needs you".
type EpicNeed struct {
	EpicID      int64
	ProjectID   int64
	ProjectName string
	Number      int64
	Title       string
	State       string
	AtLimit     bool
}

// EpicsNeedingYou returns proposed epics, epics in review and epics at
// the round limit (RQ-19).
func (s *Store) EpicsNeedingYou() ([]EpicNeed, error) {
	rows, err := s.db.Query(`SELECT e.id, p.id, p.name FROM epics e JOIN projects p ON p.id = e.project_id
		WHERE e.state IN ('proposed', 'approved', 'review') ORDER BY p.name, e.number`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, pid int64
		name    string
	}
	var ids []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.pid, &r.name); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []EpicNeed
	for _, r := range ids {
		e, err := s.Epic(r.id)
		if err != nil {
			return nil, err
		}
		if e.State == EpicProposed || e.State == EpicReview || e.AtLimit {
			out = append(out, EpicNeed{EpicID: e.ID, ProjectID: r.pid, ProjectName: r.name, Number: e.Number, Title: e.Title, State: e.State, AtLimit: e.AtLimit})
		}
	}
	return out, nil
}

// Decision kinds an epic's page lists (R52).
const (
	DecisionProposal = "proposal approved"
	DecisionFiles    = "protected files approved"
	DecisionAccepted = "result accepted"
)

// EpicDecision is one approval or acceptance in an epic's history: what,
// who, when, and the commit for files and acceptance.
type EpicDecision struct {
	What   string
	Who    string
	At     string
	Commit string
}

// EpicDecisions lists the decisions in an epic's events, oldest first. Only
// the change from proposed to approved is the approval of the proposal; a
// send back also moves an epic to approved. An acceptance whose commit has
// a stored file approval but no file event, from before the human's tick was
// recorded, shows the file approval with the acceptance's who and when.
func (s *Store) EpicDecisions(epicID int64) ([]EpicDecision, error) {
	events, err := s.EpicEvents(epicID)
	if err != nil {
		return nil, err
	}
	stored, err := askApproved(s.db, epicID)
	if err != nil {
		return nil, err
	}
	const filesNote = "approved protected files for commit "
	withEvent := map[string]bool{}
	for _, e := range events {
		if e.From == EpicReview && e.To == EpicReview && strings.HasPrefix(e.Note, filesNote) {
			withEvent[commitOf(e.Note, filesNote)] = true
		}
	}
	var out []EpicDecision
	for _, e := range events {
		switch {
		case e.From == EpicProposed && e.To == EpicApproved:
			out = append(out, EpicDecision{DecisionProposal, e.Who, e.At, ""})
		case e.From == EpicReview && e.To == EpicReview && strings.HasPrefix(e.Note, filesNote):
			out = append(out, EpicDecision{DecisionFiles, e.Who, e.At, commitOf(e.Note, filesNote)})
		case e.From == EpicReview && e.To == EpicAccepted:
			c := commitOf(e.Note, "accepted commit ")
			if stored != "" && c == stored && !withEvent[c] {
				out = append(out, EpicDecision{DecisionFiles, e.Who, e.At, c})
				withEvent[c] = true
			}
			out = append(out, EpicDecision{DecisionAccepted, e.Who, e.At, c})
		}
	}
	return out, nil
}

func commitOf(note, prefix string) string {
	rest := strings.TrimPrefix(note, prefix)
	if i := strings.IndexAny(rest, ": "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}
