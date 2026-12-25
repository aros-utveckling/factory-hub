package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Task states (req-task-queue.md, "Task states").
const (
	TaskWaiting   = "waiting"
	TaskReady     = "ready"
	TaskRunning   = "running"
	TaskDone      = "done"
	TaskSkipped   = "skipped"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

// Task kinds (req-task-queue.md, "Task kinds").
const (
	KindWrite  = "write"
	KindPlan   = "plan"
	KindSplit  = "split"
	KindCheck  = "check"
	KindBuild  = "build"
	KindMerge  = "merge"
	KindTest   = "test"
	KindTriage = "triage"
	KindFix    = "fix"
	KindReview = "review"
)

// claimableKinds are the kinds this hub hands out. A claim naming another
// kind gets nothing of it (TQ-62).
var claimableKinds = []string{KindWrite, KindPlan, KindSplit, KindCheck, KindBuild, KindMerge, KindReview, KindTriage, KindFix, KindRelease}

// Run outcomes.
const (
	OutcomeSuccess   = "success"
	OutcomeFailure   = "failure"
	OutcomeExpired   = "expired"
	OutcomeCancelled = "cancelled"
	OutcomeMoved     = "moved" // the session moved to another worker
	OutcomeGivenBack = "given_back"
)

// Task is one unit of work a worker can claim.
type Task struct {
	ID             int64
	Kind           string
	ProjectID      int64
	SessionID      int64 // write tasks only
	State          string
	Priority       int
	FailedAttempts int
	CreatedAt      string
	EpicID         int64 // split, check, build, merge
	Round          int   // split, check: the round within the cycle
	Cycle          int   // split, check: the epic's cycle it ran in (TQ-64)
	BreakdownID    int64 // check: the version it reviews; build: where it came from
	Title          string
	Brief          string
	Criteria       string
	Tests          string // build: the tests it adds
	ReviewCommit   string // review: the exact commit it is for
}

// Run is one attempt at a task.
type Run struct {
	ID         int64
	TaskID     int64
	WorkerID   int64
	Slot       string
	StartedAt  string
	LeaseEnd   string
	EndedAt    string
	Outcome    string
	Summary    string
	Commit     string
	LateAt     string
	LateReport string
	// GiveBackReason and AvailableAt are set when the worker gave the task
	// back (TQ-61). AvailableAt may be empty.
	GiveBackReason string
	AvailableAt    string
	// SkipReason is set when the run skipped its task (TQ-50); the outcome
	// is then success. TrySteps is how to try the epic, if it said (TQ-63).
	SkipReason string
	TrySteps   string
}

// TaskEvent is one task state change.
type TaskEvent struct {
	From string
	To   string
	At   string
	Who  string
	Note string
}

// slotOf says which of a worker's two lease slots a kind uses (TQ-12).
func slotOf(kind string) string {
	if kind == KindTest {
		return "test"
	}
	return "work"
}

// cancellableKinds may be cancelled directly by the human (TQ-43).
var cancellableKinds = map[string]bool{KindWrite: true, KindPlan: true, KindTest: true, KindTriage: true, KindFix: true, KindRelease: true, KindReview: true}

// ErrNotYourRun means a worker tried to renew or report on a run it does
// not hold (TQ-19).
var ErrNotYourRun = errors.New("not your run")

// RunEndedError refuses a renewal or report for a run whose lease has
// ended (TQ-21). Reason is "expired", "cancelled" or "already_reported".
type RunEndedError struct{ Reason string }

func (e *RunEndedError) Error() string { return "run has ended: " + e.Reason }

// setTaskState moves a task and records the change. It fails if the task
// is not in from.
func setTaskState(tx *sql.Tx, taskID int64, from, to, who, note, now string) error {
	res, err := tx.Exec(`UPDATE tasks SET state = ? WHERE id = ? AND state = ?`, to, taskID, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return conflict(fmt.Sprintf("task %d is not %s", taskID, from))
	}
	return addTaskEvent(tx, taskID, from, to, who, note, now)
}

func addTaskEvent(tx *sql.Tx, taskID int64, from, to, who, note, now string) error {
	_, err := tx.Exec(`INSERT INTO task_events(task_id, from_state, to_state, at, who, note) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, from, to, now, who, note)
	return err
}

// createTask adds a ready write task and records its creation.
func createTask(tx *sql.Tx, kind string, projectID, sessionID int64, who, now string) (int64, error) {
	return insertTask(tx, Task{Kind: kind, ProjectID: projectID, SessionID: sessionID, Priority: 3}, TaskReady, who, now)
}

// insertTask adds a task in a state and records its creation.
func insertTask(tx *sql.Tx, t Task, state, who, now string) (int64, error) {
	null := func(id int64) any {
		if id == 0 {
			return nil
		}
		return id
	}
	if t.Priority == 0 {
		t.Priority = 3
	}
	if t.Cycle == 0 {
		t.Cycle = 1
	}
	res, err := tx.Exec(`INSERT INTO tasks(kind, project_id, session_id, epic_id, round, cycle, breakdown_id, title, brief, criteria, tests, state, priority, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Kind, t.ProjectID, null(t.SessionID), null(t.EpicID), t.Round, t.Cycle, null(t.BreakdownID), t.Title, t.Brief, t.Criteria, t.Tests, state, t.Priority, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, addTaskEvent(tx, id, "", state, who, "created", now)
}

// failAttempt counts a failed attempt and moves the running task to ready,
// or to failed once the attempt limit is reached (TQ-14, TQ-17).
func failAttempt(tx *sql.Tx, taskID int64, limit int, who, note, now string) error {
	var attempts int
	var kind string
	if err := tx.QueryRow(`UPDATE tasks SET failed_attempts = failed_attempts + 1 WHERE id = ? RETURNING failed_attempts, kind`, taskID).Scan(&attempts, &kind); err != nil {
		return err
	}
	to := TaskReady
	// RL-10: a release is never handed out again by itself.
	if attempts >= limit || kind == KindRelease {
		to = TaskFailed
	}
	return setTaskState(tx, taskID, TaskRunning, to, who, note, now)
}

// failReviewEpic sends the epic of a review task that has just failed at its
// attempt limit to the human's review, not reviewed (R8). Other tasks, and a
// review task that goes back to ready, change nothing.
func failReviewEpic(tx *sql.Tx, taskID int64, summary, who, now string) error {
	var kind, state string
	var epicID sql.NullInt64
	if err := tx.QueryRow(`SELECT kind, state, epic_id FROM tasks WHERE id = ?`, taskID).Scan(&kind, &state, &epicID); err != nil {
		return err
	}
	if kind != KindReview || state != TaskFailed || !epicID.Valid {
		return nil
	}
	if r := []rune(summary); len(r) > 500 {
		summary = string(r[:500])
	}
	return skipReview(tx, epicID.Int64, "review failed: "+summary, who, now)
}

// endRun ends a run's lease with an outcome.
func endRun(tx *sql.Tx, runID int64, outcome, now string) error {
	_, err := tx.Exec(`UPDATE runs SET ended_at = ?, outcome = ? WHERE id = ? AND ended_at IS NULL`, now, outcome, runID)
	return err
}

// expireLeases ends every lease past its end as a failed attempt (TQ-14).
func expireLeases(tx *sql.Tx, now time.Time, limits Limits) error {
	rows, err := tx.Query(`SELECT id, task_id FROM runs WHERE ended_at IS NULL AND lease_end <= ?`, ts(now))
	if err != nil {
		return err
	}
	var due [][2]int64
	for rows.Next() {
		var r [2]int64
		if err := rows.Scan(&r[0], &r[1]); err != nil {
			rows.Close()
			return err
		}
		due = append(due, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range due {
		if err := endRun(tx, r[0], OutcomeExpired, ts(now)); err != nil {
			return err
		}
		if err := failAttempt(tx, r[1], limits.AttemptLimit, ServerActor, "lease expired", ts(now)); err != nil {
			return err
		}
		if err := failReviewEpic(tx, r[1], "lease expired", ServerActor, ts(now)); err != nil {
			return err
		}
	}
	return nil
}

// ExpireLeases ends leases that ran out. The sweeper calls it; every
// worker request also checks first.
func (s *Store) ExpireLeases() error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error { return expireLeases(tx, s.Now(), limits) })
}

// ResumeLeases runs once at start-up, before any lease can expire: every
// active lease lasts at least one full lease length from now (TQ-35).
func (s *Store) ResumeLeases() error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE runs SET lease_end = MAX(lease_end, ?) WHERE ended_at IS NULL`, ts(s.Now().Add(limits.LeaseLength)))
		return err
	})
}

// Claim is what a worker gets for a claim (TQ-34).
type Claim struct {
	Task        Task
	Run         Run
	Project     Project
	EarlierRuns []Run
	Write       *WriteContext     // kind write (RQ-23)
	Plan        *PlanContext      // kind plan (RQ-8)
	Breakdown   *BreakdownContext // kinds split and check (TQ-34)
	Build       *BuildContext     // kind build (TQ-34)
	Merge       *MergeContext     // kind merge (TQ-34)
	Test        *TestContext      // kind test (RQ-13)
	Triage      *TriageContext    // kind triage (RQ-32)
	Fix         *FixContext       // kind fix (TQ-34)
	Release     *ReleaseContext   // kind release (RL-8)
	Review      *ReviewContext    // kind review (R3)
}

// ClaimRequest is what a worker says with a claim (TQ-62): the kinds it
// can do now and, if it leaves some out, why and until when.
type ClaimRequest struct {
	Kinds  []string
	Reason string
	Until  string // stored time, may be empty
	// Usage is what the worker last read; nil leaves the stored usage alone.
	Usage *WorkerUsage
	// Capabilities, when not nil, narrow the worker's capabilities: no
	// task needing another is handed out.
	Capabilities *[]string
	// Recipes are the projects the worker has a release recipe for
	// (RL-7). Nil, as from an older worker: none.
	Recipes []int64
	// Version is the worker's own version, kept for the workers page.
	Version string
}

// testOnly says the claim is for the test slot: it names only `test`
// (TQ-12). Any other claim uses the work slot, and `test` in it is
// ignored.
func (r ClaimRequest) testOnly() bool {
	return len(r.Kinds) == 1 && r.Kinds[0] == KindTest
}

// kinds returns the requested kinds this hub hands out. No kinds means
// write only (TQ-62).
func (r ClaimRequest) kinds() []string {
	if len(r.Kinds) == 0 {
		return []string{KindWrite}
	}
	var out []string
	for _, k := range claimableKinds {
		for _, want := range r.Kinds {
			if k == want {
				out = append(out, k)
				break
			}
		}
	}
	return out
}

// WriteContext is the extra content of a write claim (RQ-23).
type WriteContext struct {
	SessionID    int64
	Messages     []Message
	Requirements []Requirement
}

// ErrBadToken means the token no longer belongs to the worker: it was
// replaced or revoked (TQ-7).
var ErrBadToken = errors.New("token replaced or revoked")

// Claim gives the worker a task and starts a run, or returns nil for "no
// task". A worker that already holds a run gets that same run back
// (TQ-12). One lease per task is enforced by a unique index (TQ-11).
// The token is checked in the same transaction that creates the run, so a
// replaced or revoked token can never get a task (TQ-7).
func (s *Store) Claim(workerID int64, token string, req ClaimRequest) (*Claim, error) {
	limits, err := s.Limits()
	if err != nil {
		return nil, err
	}
	var runID int64
	err = s.write(func(tx *sql.Tx) error {
		var current bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM workers WHERE id = ? AND token_hash = ?)`, workerID, hashToken(token)).Scan(&current); err != nil {
			return err
		}
		if !current {
			return ErrBadToken
		}
		now := s.Now()
		if err := expireLeases(tx, now, limits); err != nil {
			return err
		}
		slot := "work"
		if req.testOnly() {
			slot = "test"
		} else if _, err := tx.Exec(`UPDATE workers SET claim_kinds = ?, kinds_reason = ?, kinds_until = ?, version = ? WHERE id = ?`,
			strings.Join(req.Kinds, ","), strings.TrimSpace(req.Reason), req.Until, clipText(strings.TrimSpace(req.Version), 60), workerID); err != nil {
			// A test-only claim comes from the worker's test loop; it says
			// nothing about the kinds the work loop can do now.
			return err
		} else if err := saveUsage(tx, workerID, req.Usage); err != nil {
			return err
		}
		var heldTask int64
		err := tx.QueryRow(`SELECT id, task_id FROM runs WHERE worker_id = ? AND slot = ? AND ended_at IS NULL`, workerID, slot).Scan(&runID, &heldTask)
		if err == nil {
			if _, err := deliverComments(tx, heldTask, runID); err != nil {
				return err
			}
			return markReceived(tx, runID)
		}
		if err != sql.ErrNoRows {
			return err
		}
		var taskID int64
		var kind string
		if slot == "test" {
			taskID, err = nextTestFor(tx, workerID, ts(now))
			kind = KindTest
		} else {
			taskID, kind, err = nextTaskFor(tx, workerID, req.kinds(), req.Capabilities, req.Recipes)
		}
		if err != nil || taskID == 0 {
			return err
		}
		res, err := tx.Exec(`INSERT INTO runs(task_id, worker_id, slot, started_at, lease_end) VALUES (?, ?, ?, ?, ?)`,
			taskID, workerID, slotOf(kind), ts(now), ts(now.Add(limits.LeaseLength)))
		if isUniqueViolation(err) {
			return nil // someone else holds it: "no task"
		}
		if err != nil {
			return err
		}
		if runID, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := setTaskState(tx, taskID, TaskReady, TaskRunning, WorkerActor(workerID), fmt.Sprintf("run %d", runID), ts(now)); err != nil {
			return err
		}
		if err := markReceived(tx, runID); err != nil {
			return err
		}
		if _, err := deliverComments(tx, taskID, runID); err != nil { // TQ-48: a claim gets them all
			return err
		}
		if kind == KindPlan || kind == KindTest {
			if err := recordRunVersions(tx, runID, projectOfTask(tx, taskID)); err != nil {
				return err
			}
			if kind == KindPlan {
				if err := recordPlanVersions(tx, runID, taskID); err != nil {
					return err
				}
			}
		}
		return touchSessionOfTask(tx, taskID, ts(now))
	})
	if err != nil || runID == 0 {
		return nil, err
	}
	return s.claimContent(runID)
}

// nextTaskFor picks the task a worker should get next, or 0.
//
// A worker allocated to an open writing session gets only that session's
// write task (RQ-22). Other workers get the other kinds they asked for in
// the order of TQ-10.
func nextTaskFor(tx *sql.Tx, workerID int64, kinds []string, caps *[]string, recipes []int64) (int64, string, error) {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var taskID int64
	// RL-6, RL-7: a release goes first, also to a worker in a writing
	// session, and only to a worker with a recipe for its project.
	if want[KindRelease] && len(recipes) > 0 {
		b, _ := json.Marshal(recipes)
		err := tx.QueryRow(`SELECT t.id FROM tasks t WHERE t.kind = 'release' AND t.state = 'ready'
			AND t.project_id IN (SELECT project_id FROM worker_projects WHERE worker_id = ?)
			AND t.project_id IN (SELECT value FROM json_each(?))
			ORDER BY t.created_at, t.id LIMIT 1`, workerID, string(b)).Scan(&taskID)
		if err == nil {
			return taskID, KindRelease, nil
		}
		if err != sql.ErrNoRows {
			return 0, "", err
		}
	}
	var allocated bool
	err := tx.QueryRow(`SELECT COALESCE(t.id, 0) FROM writing_sessions s
		JOIN worker_projects wp ON wp.worker_id = s.worker_id AND wp.project_id = s.project_id
		LEFT JOIN tasks t ON t.session_id = s.id AND t.state = 'ready' AND t.kind = 'write'
		WHERE s.worker_id = ? AND s.closed_at IS NULL`, workerID).Scan(&taskID)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return 0, "", err
	default:
		allocated = true
	}
	if allocated {
		if taskID == 0 || !want[KindWrite] {
			return 0, "", nil
		}
		return taskID, KindWrite, nil
	}
	var other []any
	for _, k := range kinds {
		if k != KindWrite && k != KindRelease {
			other = append(other, k)
		}
	}
	if len(other) == 0 {
		return 0, "", nil
	}
	// Split and check tasks after a send back read the epic branch, which
	// a worker before 0.4.0 does not do; such a worker never asks for
	// merge tasks, so only a claim that does gets them.
	newWorker := 0
	if want[KindMerge] {
		newWorker = 1
	}
	var kind string
	// The claim may narrow the worker's capabilities to those its boxes
	// have; the JSON list is read with json_each.
	narrowed, capList := 0, "[]"
	if caps != nil {
		narrowed = 1
		b, _ := json.Marshal(*caps)
		capList = string(b)
	}
	args := append([]any{workerID, workerID, narrowed, capList, newWorker}, other...)
	err = tx.QueryRow(`SELECT t.id, t.kind FROM tasks t LEFT JOIN epics e ON e.id = t.epic_id
		WHERE t.state = 'ready'
		AND t.project_id IN (SELECT project_id FROM worker_projects WHERE worker_id = ?)
		AND NOT EXISTS (SELECT 1 FROM task_capabilities c WHERE c.task_id = t.id
			AND (c.capability NOT IN (SELECT capability FROM worker_capabilities WHERE worker_id = ?)
				OR (? = 1 AND c.capability NOT IN (SELECT value FROM json_each(?)))))
		AND (t.kind NOT IN ('split', 'check') OR e.state = 'approved')
		AND (t.kind NOT IN ('split', 'check') OR t.cycle = 1 OR ? = 1)
		AND (t.kind <> 'build' OR e.state = 'active')
		AND (t.kind <> 'merge' OR e.state = 'accepted')
		AND (t.kind <> 'review' OR e.state = 'active')
		AND (t.kind NOT IN ('merge', 'fix') OR NOT EXISTS (SELECT 1 FROM tasks m
			WHERE m.project_id = t.project_id AND m.kind IN ('merge', 'fix') AND m.state = 'running'))
		AND t.kind IN (?`+strings.Repeat(", ?", len(other)-1)+`)
		ORDER BY CASE t.kind WHEN 'merge' THEN 0 WHEN 'review' THEN 1 WHEN 'triage' THEN 2 WHEN 'plan' THEN 3 WHEN 'check' THEN 4
			WHEN 'split' THEN 5 WHEN 'fix' THEN 6 WHEN 'build' THEN 7 ELSE 9 END,
			COALESCE(e.priority, 0) DESC, t.priority DESC, t.created_at, t.id
		LIMIT 1`, args...).Scan(&taskID, &kind)
	if err == sql.ErrNoRows {
		return 0, "", nil
	}
	return taskID, kind, err
}

func projectOfTask(tx *sql.Tx, taskID int64) int64 {
	var id int64
	tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, taskID).Scan(&id)
	return id
}

// markReceived records that a write run has received every human message
// in its session so far (RQ-21).
func markReceived(tx *sql.Tx, runID int64) error {
	_, err := tx.Exec(`UPDATE messages SET received_by_run = ?
		WHERE received_by_run IS NULL AND author = 'human'
		AND session_id = (SELECT t.session_id FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.id = ? AND t.kind = 'write')`, runID, runID)
	return err
}

func touchSessionOfTask(tx *sql.Tx, taskID int64, now string) error {
	_, err := tx.Exec(`UPDATE writing_sessions SET last_activity_at = ? WHERE id = (SELECT session_id FROM tasks WHERE id = ?)`, now, taskID)
	return err
}

// claimContent assembles the claim reply for a run.
func (s *Store) claimContent(runID int64) (*Claim, error) {
	run, err := s.Run(runID)
	if err != nil {
		return nil, err
	}
	task, err := s.Task(run.TaskID)
	if err != nil {
		return nil, err
	}
	project, err := s.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	runs, err := s.Runs(task.ID)
	if err != nil {
		return nil, err
	}
	c := &Claim{Task: task, Run: run, Project: project}
	for _, r := range runs {
		if r.ID != run.ID {
			c.EarlierRuns = append(c.EarlierRuns, r)
		}
	}
	if task.Kind == KindWrite {
		msgs, err := s.Messages(task.SessionID)
		if err != nil {
			return nil, err
		}
		reqs, err := s.Requirements(task.ProjectID)
		if err != nil {
			return nil, err
		}
		c.Write = &WriteContext{SessionID: task.SessionID, Messages: msgs, Requirements: reqs}
	}
	switch task.Kind {
	case KindPlan:
		if c.Plan, err = s.planContext(task, run.ID); err != nil {
			return nil, err
		}
	case KindSplit, KindCheck:
		if c.Breakdown, err = s.breakdownContext(task); err != nil {
			return nil, err
		}
	case KindBuild:
		if c.Build, err = s.buildContext(task); err != nil {
			return nil, err
		}
	case KindMerge:
		if c.Merge, err = s.mergeContext(task); err != nil {
			return nil, err
		}
	case KindTest:
		if c.Test, err = s.testContext(task, run.ID); err != nil {
			return nil, err
		}
	case KindTriage:
		if c.Triage, err = s.triageContext(task); err != nil {
			return nil, err
		}
	case KindFix:
		if c.Fix, err = s.fixContext(task); err != nil {
			return nil, err
		}
	case KindReview:
		if c.Review, err = s.reviewContext(task); err != nil {
			return nil, err
		}
	case KindRelease:
		if c.Release, err = s.releaseContext(task); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// ownRun loads an open or ended run and checks the worker holds it.
func ownRun(tx *sql.Tx, workerID, runID int64) (Run, Task, error) {
	run, err := runByID(tx, runID)
	if err != nil {
		return run, Task{}, err
	}
	if run.WorkerID != workerID {
		return run, Task{}, ErrNotYourRun
	}
	task, err := taskByID(tx, run.TaskID)
	return run, task, err
}

// endedReason names why a run's lease is over (TQ-21).
func endedReason(outcome string) string {
	switch outcome {
	case OutcomeExpired:
		return "expired"
	case OutcomeCancelled, OutcomeMoved:
		return "cancelled"
	}
	return "already_reported"
}

// Renewal is a renewed lease's end and the comments added since the
// worker last got them (TQ-13, TQ-48).
type Renewal struct {
	End      time.Time
	Comments []Comment
}

// Renew extends a lease by one full lease length from now (TQ-13), and
// hands over comments no run has got yet (TQ-48).
func (s *Store) Renew(workerID, runID int64) (Renewal, error) {
	limits, err := s.Limits()
	if err != nil {
		return Renewal{}, err
	}
	var rn Renewal
	err = s.write(func(tx *sql.Tx) error {
		now := s.Now()
		if err := expireLeases(tx, now, limits); err != nil {
			return err
		}
		run, task, err := ownRun(tx, workerID, runID)
		if err != nil {
			return err
		}
		if run.EndedAt != "" {
			return &RunEndedError{Reason: endedReason(run.Outcome)}
		}
		rn.End = now.Add(limits.LeaseLength)
		if _, err := tx.Exec(`UPDATE runs SET lease_end = ? WHERE id = ?`, ts(rn.End), runID); err != nil {
			return err
		}
		if rn.Comments, err = deliverComments(tx, task.ID, runID); err != nil {
			return err
		}
		return touchSessionOfTask(tx, task.ID, ts(now))
	})
	return rn, err
}

// Report is a worker's report on a run (TQ-15).
type Report struct {
	Outcome string             `json:"outcome"` // success or failure
	Summary string             `json:"summary"`
	Commit  string             `json:"commit,omitempty"`
	Reply   string             `json:"reply,omitempty"`  // write
	Drafts  []RequirementInput `json:"drafts,omitempty"` // write
	Images  []ReportImage      `json:"images,omitempty"` // write, success only
	Choice  *ReportChoice      `json:"choice,omitempty"` // write, success only: offers some of Images
	// plan (RQ-9)
	Epics      []EpicInput       `json:"epics,omitempty"`
	NotCovered []NotCoveredInput `json:"not_covered,omitempty"`
	// split (TQ-42)
	Approach string        `json:"approach,omitempty"`
	Tasks    []DraftInput  `json:"tasks,omitempty"`
	Answers  []AnswerInput `json:"answers,omitempty"`
	// check (TQ-55)
	Findings []FindingInput `json:"findings,omitempty"`
	Verdicts []VerdictInput `json:"verdicts,omitempty"`
	// build. A success with a skip reason skips the task (TQ-50).
	SkipReason     string               `json:"skip_reason,omitempty"`
	CommentAnswers []CommentAnswerInput `json:"comment_answers,omitempty"` // TQ-49
	TaskChange     *TaskChangeInput     `json:"task_change,omitempty"`     // TQ-3
	NewTasks       []NewTaskInput       `json:"new_tasks,omitempty"`       // TQ-31
	TestCommand    *string              `json:"test_command,omitempty"`    // RQ-30
	TrySteps       string               `json:"try_steps,omitempty"`       // TQ-63
	// merge: each conflict solved, and how (WK-47), and whether Claude
	// was needed (RQ-38). Nil: not said, as by a worker before 0.5.0.
	Conflicts  []ConflictInput `json:"conflicts,omitempty"`
	WithClaude *bool           `json:"with_claude,omitempty"`
	// test (RQ-14)
	Results []ResultInput `json:"results,omitempty"`
	// triage (RQ-33)
	Fixes    []FixInput      `json:"fixes,omitempty"`
	AddTo    []AddToFixInput `json:"add_to,omitempty"`
	NotFixed []NotFixedInput `json:"not_fixed,omitempty"`
	// fix (WK-56): tests the fix changed, each with why.
	ChangedTests []ChangedTestInput `json:"changed_tests,omitempty"`
	// fix failure (RL-32): why the fix needs protected files.
	NeedsPlanning string `json:"needs_planning,omitempty"`
	// build (RL-29): every ask file the epic branch changes, with its diff.
	AskFiles []AskFileInput `json:"ask_files,omitempty"`
	// merge (RL-31): the merge went to the epic branch for review, not to
	// the base branch, because ask files are not exactly as approved.
	Review *MergeReview `json:"review,omitempty"`
	// release (RL-25): each step's result, and the failed step's rescue
	// command (RL-27).
	Steps  []ReleaseStep `json:"steps,omitempty"`
	Rescue string        `json:"rescue,omitempty"`
	// release: the release that ran before, for going back (RL-17).
	Previous       string `json:"previous,omitempty"`
	PreviousCommit string `json:"previous_commit,omitempty"`
	// review (R5): what was tried in each area, and the findings.
	Tried          *ReviewTried         `json:"tried,omitempty"`
	ReviewFindings []ReviewFindingInput `json:"review_findings,omitempty"`
	// review (R7): the summary's texts and one explanation per ask file.
	Changes       string          `json:"changes,omitempty"`
	Found         string          `json:"found,omitempty"`
	Fixed         string          `json:"fixed,omitempty"`
	Left          string          `json:"left,omitempty"`
	CheckYourself string          `json:"check_yourself,omitempty"`
	AskFileNotes  []ReviewAskNote `json:"ask_file_notes,omitempty"`
	// review (R6): a round 2 review judges each earlier blocking finding.
	ReviewVerdicts []ReviewVerdict `json:"review_verdicts,omitempty"`
	// review (E16): screenshots, or the reason there are none.
	Screenshots   []ReviewScreenshotInput `json:"screenshots,omitempty"`
	NoScreenshots string                  `json:"no_screenshots,omitempty"`
	// build (R6): a fix task says a finding is wrong, and why.
	FindingAnswers []FixAnswer `json:"finding_answers,omitempty"`
}

// ReportAnswer is the answer to an accepted report. The same bytes are
// returned for a repeat of it (TQ-22).
type ReportAnswer struct {
	Accepted  bool   `json:"accepted"`
	RunID     int64  `json:"run_id"`
	TaskState string `json:"task_state"`
	Drafts    []int  `json:"draft_numbers,omitempty"`
	// NewTasks maps the keys of a build report's new tasks to their IDs.
	NewTasks map[string]int64 `json:"new_task_ids,omitempty"`
}

// Hash is the identity of a report, so a resent one can be recognised.
func (r Report) Hash() string {
	b, _ := json.Marshal(r)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// SubmitReport takes a worker's report. It returns the JSON answer to
// send. A refused report changes nothing and the task stays running.
func (s *Store) SubmitReport(workerID, runID int64, rep Report) ([]byte, error) {
	limits, err := s.Limits()
	if err != nil {
		return nil, err
	}
	hash := rep.Hash()
	var answer []byte
	err = s.write(func(tx *sql.Tx) error {
		now := s.Now()
		if err := expireLeases(tx, now, limits); err != nil {
			return err
		}
		run, task, err := ownRun(tx, workerID, runID)
		if err != nil {
			return err
		}
		if run.EndedAt != "" {
			var stored string
			var storedHash string
			if err := tx.QueryRow(`SELECT report_hash, report_response FROM runs WHERE id = ?`, runID).Scan(&storedHash, &stored); err != nil {
				return err
			}
			if storedHash == hash {
				answer = []byte(stored) // TQ-22: same answer, recorded once
				return nil
			}
			return errLate{reason: endedReason(run.Outcome)}
		}

		problems := checkReport(task.Kind, &rep)
		if len(problems) > 0 {
			return &ValidationError{Problems: problems}
		}
		a := ReportAnswer{Accepted: true, RunID: runID}
		who := WorkerActor(workerID)
		if task.Kind == KindRelease {
			if err := acceptRelease(tx, task, runID, &rep, who, ts(now)); err != nil {
				return err
			}
		} else if rep.Outcome == OutcomeSuccess && task.Kind != KindWrite {
			var problems []string
			switch task.Kind {
			case KindPlan:
				problems, err = acceptPlan(tx, task, runID, &rep, who, ts(now))
			case KindSplit:
				problems, err = acceptSplit(tx, task, &rep, who, ts(now))
			case KindCheck:
				problems, err = acceptCheck(tx, task, &rep, who, ts(now))
			case KindBuild:
				a.NewTasks, problems, err = acceptBuild(tx, task, runID, &rep, who, ts(now))
			case KindMerge:
				err = acceptMerge(tx, task, runID, &rep, who, ts(now))
			case KindTest:
				problems, err = acceptTest(tx, task, runID, &rep, who, ts(now))
			case KindTriage:
				problems, err = acceptTriage(tx, task, runID, &rep, who, ts(now))
			case KindFix:
				problems, err = acceptFix(tx, task, runID, &rep, who, ts(now))
			case KindReview:
				problems, err = acceptReview(tx, task, runID, &rep, who, ts(now))
			default:
				err = fmt.Errorf("no report rule for kind %s", task.Kind)
			}
			if err != nil {
				return err
			}
			if len(problems) > 0 {
				return &ValidationError{Problems: problems}
			}
		} else if rep.Outcome == OutcomeSuccess {
			if task.Kind == KindWrite {
				nums, err := s.saveDrafts(tx, task.ProjectID, rep.Drafts, who, pictureScope{sessionID: task.SessionID}, func(i int) string { return fmt.Sprintf("draft %d", i+1) })
				if err != nil {
					return err
				}
				for _, n := range nums {
					a.Drafts = append(a.Drafts, int(n))
				}
				if err := finishWrite(tx, task, runID, who, rep.Reply, rep.Images, rep.Choice, ts(now)); err != nil {
					return err
				}
			}
			if err := setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("run %d succeeded", runID), ts(now)); err != nil {
				return err
			}
			if task.Kind == KindWrite {
				if err := followUpWrite(tx, task, ts(now)); err != nil {
					return err
				}
			}
		} else if task.Kind == KindFix && rep.NeedsPlanning != "" {
			// RL-32: a fix that needs protected files can't succeed by
			// trying again: it stops at once and waits for the human.
			if err := failAttempt(tx, task.ID, 1, who, fmt.Sprintf("run %d failed: the fix needs protected files, so it needs planning", runID), ts(now)); err != nil {
				return err
			}
		} else {
			if err := failAttempt(tx, task.ID, limits.AttemptLimit, who, fmt.Sprintf("run %d failed", runID), ts(now)); err != nil {
				return err
			}
			if err := failReviewEpic(tx, task.ID, rep.Summary, who, ts(now)); err != nil {
				return err
			}
		}
		if rep.Outcome == OutcomeSuccess && (task.Kind == KindWrite || task.Kind == KindPlan) {
			if err := applyAutoSteps(tx, task.ProjectID, limits.RoundLimit, ts(now)); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(`SELECT state FROM tasks WHERE id = ?`, task.ID).Scan(&a.TaskState); err != nil {
			return err
		}
		answer, err = json.Marshal(a)
		if err != nil {
			return err
		}
		var withClaude any
		if rep.WithClaude != nil {
			withClaude = *rep.WithClaude
		}
		if _, err := tx.Exec(`UPDATE runs SET ended_at = ?, outcome = ?, summary = ?, commit_sha = ?, skip_reason = ?, try_steps = ?,
			with_claude = ?, needs_planning = ?, report_hash = ?, report_status = 200, report_response = ? WHERE id = ?`,
			ts(now), rep.Outcome, rep.Summary, rep.Commit, rep.SkipReason, rep.TrySteps, withClaude, rep.NeedsPlanning, hash, string(answer), runID); err != nil {
			return err
		}
		if task.Kind == KindBuild && rep.Outcome == OutcomeSuccess {
			if err := saveAskFiles(tx, runID, rep.AskFiles); err != nil {
				return err
			}
		}
		if task.Kind == KindMerge && rep.Review != nil {
			if err := saveAskFiles(tx, runID, rep.Review.AskFiles); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE runs SET review = ? WHERE id = ?`, rep.Review.Reason, runID); err != nil {
				return err
			}
		}
		if task.Kind == KindTest && rep.Outcome == OutcomeSuccess {
			// RQ-31: triage looks at the results once the run has ended.
			if err := afterTestRun(tx, task, runID, ts(now)); err != nil {
				return err
			}
		}
		if task.Kind == KindReview && rep.Outcome == OutcomeSuccess {
			// R49: only now are the run outcome and commit stored.
			if err := autoAcceptEpics(tx, task.ProjectID, ts(now)); err != nil {
				return err
			}
		}
		switch task.Kind {
		case KindTest, KindRelease, KindMerge, KindFix:
			// R51: only now are the run outcome and commit stored. Merge and
			// fix reports are included because a test run can end on a merge
			// commit before the merge report arrives.
			if err := autoRelease(tx, task.ProjectID, ts(now)); err != nil {
				return err
			}
		}
		return touchSessionOfTask(tx, task.ID, ts(now))
	})
	var pending *CommentsError
	if errors.As(err, &pending) {
		// TQ-49: the refused report changes nothing, but the comments it
		// returns now count as delivered to this run.
		if derr := s.write(func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE task_comments SET delivered_run = ? WHERE delivered_run IS NULL AND task_id = (SELECT task_id FROM runs WHERE id = ?)`, runID, runID)
			return err
		}); derr != nil {
			return nil, derr
		}
		for i := range pending.Comments {
			if pending.Comments[i].DeliveredRun == 0 {
				pending.Comments[i].DeliveredRun = runID
			}
		}
		return nil, pending
	}
	var late errLate
	if errors.As(err, &late) {
		// TQ-21: keep the first late report from the run's own worker.
		if late.reason != "already_reported" {
			if kerr := s.keepLateReport(runID, rep); kerr != nil {
				return nil, kerr
			}
		}
		return nil, &RunEndedError{Reason: late.reason}
	}
	return answer, err
}

// GiveBack is a worker handing back the task it holds (TQ-61).
type GiveBack struct {
	Reason      string `json:"reason"`
	AvailableAt string `json:"available_at,omitempty"` // RFC 3339, optional
}

// Hash is the identity of a give back, distinct from any report's.
func (g GiveBack) Hash() string {
	b, _ := json.Marshal(g)
	sum := sha256.Sum256(append([]byte("give-back:"), b...))
	return hex.EncodeToString(sum[:])
}

// GiveBackRun ends the worker's lease and moves the task to ready without
// counting a failed attempt (TQ-61). A repeat of an accepted give back
// gets the same answer (TQ-22).
func (s *Store) GiveBackRun(workerID, runID int64, g GiveBack) ([]byte, error) {
	limits, err := s.Limits()
	if err != nil {
		return nil, err
	}
	g.Reason = strings.TrimSpace(g.Reason)
	var problems []string
	if g.Reason == "" {
		problems = append(problems, "reason is required")
	}
	var available string
	if g.AvailableAt != "" {
		t, err := time.Parse(time.RFC3339, g.AvailableAt)
		if err != nil {
			problems = append(problems, "available_at must be an RFC 3339 time")
		}
		available = ts(t)
	}
	hash := g.Hash()
	var answer []byte
	err = s.write(func(tx *sql.Tx) error {
		now := s.Now()
		if err := expireLeases(tx, now, limits); err != nil {
			return err
		}
		run, task, err := ownRun(tx, workerID, runID)
		if err != nil {
			return err
		}
		if run.EndedAt != "" {
			var storedHash, stored string
			if err := tx.QueryRow(`SELECT report_hash, report_response FROM runs WHERE id = ?`, runID).Scan(&storedHash, &stored); err != nil {
				return err
			}
			if storedHash == hash {
				answer = []byte(stored)
				return nil
			}
			return &RunEndedError{Reason: endedReason(run.Outcome)}
		}
		if len(problems) > 0 {
			return &ValidationError{Problems: problems}
		}
		note := fmt.Sprintf("run %d given back: %s", runID, g.Reason)
		if err := setTaskState(tx, task.ID, TaskRunning, TaskReady, WorkerActor(workerID), note, ts(now)); err != nil {
			return err
		}
		answer, err = json.Marshal(ReportAnswer{Accepted: true, RunID: runID, TaskState: TaskReady})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE runs SET ended_at = ?, outcome = 'given_back', give_back_reason = ?, available_at = ?,
			report_hash = ?, report_status = 200, report_response = ? WHERE id = ?`,
			ts(now), g.Reason, available, hash, string(answer), runID); err != nil {
			return err
		}
		return touchSessionOfTask(tx, task.ID, ts(now))
	})
	return answer, err
}

// errLate rolls back the report transaction before the late report is kept.
type errLate struct{ reason string }

func (e errLate) Error() string { return "late: " + e.reason }

func (s *Store) keepLateReport(runID int64, rep Report) error {
	b, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE runs SET late_at = ?, late_report = ? WHERE id = ? AND late_at = ''`, ts(s.Now()), string(b), runID)
		if err != nil {
			return err
		}
		// RL-10: a release's late report still fills its release.
		var kind string
		var taskID int64
		if err := tx.QueryRow(`SELECT t.kind, t.id FROM runs r JOIN tasks t ON t.id = r.task_id WHERE r.id = ?`, runID).Scan(&kind, &taskID); err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 && kind == KindRelease && len(checkReleaseFields(&rep)) == 0 {
			return saveReleaseResult(tx, taskID, &rep, ts(s.Now()))
		}
		return nil
	})
}

// checkReport lists what is wrong with a report (TQ-15, RQ-24). Drafts are
// checked when they are saved.
func checkReport(kind string, rep *Report) []string {
	var p []string
	rep.Summary = strings.TrimSpace(rep.Summary)
	rep.Reply = strings.TrimSpace(rep.Reply)
	if rep.Outcome != OutcomeSuccess && rep.Outcome != OutcomeFailure {
		p = append(p, `outcome must be "success" or "failure"`)
	}
	if rep.Summary == "" {
		p = append(p, "summary is required")
	}
	if rep.Outcome == OutcomeSuccess && kind == KindWrite && rep.Reply == "" {
		p = append(p, "reply is required for a successful write report")
	}
	if len(rep.Images) > 0 {
		if kind != KindWrite || rep.Outcome != OutcomeSuccess {
			p = append(p, "only a successful write report can carry images")
		} else {
			if len(rep.Images) > MaxReportImages {
				p = append(p, fmt.Sprintf("a reply can have %d images at most, and %d were sent", MaxReportImages, len(rep.Images)))
			}
			for i := range rep.Images {
				rep.Images[i].Name = CleanImageName(rep.Images[i].Name)
				if why := CheckCaption(rep.Images[i].Caption); why != "" {
					p = append(p, fmt.Sprintf("image %d: %s", i+1, why))
				}
			}
		}
	}
	p = append(p, checkChoice(kind, rep)...)
	if rep.Outcome == OutcomeFailure && len(rep.Drafts) > 0 {
		p = append(p, "a failure report cannot carry drafts")
	}
	if (kind == KindBuild || kind == KindFix) && (rep.Outcome == OutcomeSuccess || rep.Outcome == OutcomeFailure) {
		p = append(p, checkBuildFields(rep)...)
	}
	if kind == KindFix && (len(rep.NewTasks) > 0 || rep.TrySteps != "") {
		p = append(p, "a fix report cannot add tasks or say how to try an epic")
	}
	if kind == KindFix && rep.Outcome == OutcomeSuccess {
		p = append(p, checkChangedTests(rep)...)
	}
	if kind == KindTest && rep.Outcome == OutcomeSuccess {
		p = append(p, checkResultFields(rep)...)
	}
	if kind == KindTriage && rep.Outcome == OutcomeSuccess {
		p = append(p, checkTriageFields(rep)...)
	}
	if kind == KindMerge && (rep.Outcome == OutcomeSuccess || rep.Outcome == OutcomeFailure) {
		p = append(p, checkMergeFields(rep)...)
	}
	if kind == KindReview {
		p = append(p, checkReviewFields(rep)...)
	}
	if kind == KindRelease {
		p = append(p, checkReleaseFields(rep)...)
	} else if len(rep.Steps) > 0 || rep.Rescue != "" || rep.Previous != "" {
		p = append(p, fmt.Sprintf("this %s report carries fields of a release report", kind))
	}
	if kind == KindBuild && rep.Outcome == OutcomeSuccess {
		p = append(p, checkAskFiles(rep)...)
	} else if len(rep.AskFiles) > 0 {
		p = append(p, "only a successful build report lists ask files")
	}
	if rep.NeedsPlanning != "" && (kind != KindFix || rep.Outcome != OutcomeFailure) {
		p = append(p, "only a fix failure report says it needs planning")
	}
	rep.NeedsPlanning = clipText(strings.TrimSpace(rep.NeedsPlanning), 4000)
	if kind != KindMerge && (len(rep.Conflicts) > 0 || rep.WithClaude != nil) {
		p = append(p, fmt.Sprintf("this %s report carries fields of a merge report", kind))
	}
	// Each kind's own fields belong in its own reports only.
	has := map[string]bool{
		KindWrite:  rep.Reply != "" || len(rep.Drafts) > 0,
		KindPlan:   len(rep.Epics) > 0 || len(rep.NotCovered) > 0,
		KindSplit:  rep.Approach != "" || len(rep.Tasks) > 0 || len(rep.Answers) > 0,
		KindCheck:  len(rep.Findings) > 0 || len(rep.Verdicts) > 0,
		KindTest:   len(rep.Results) > 0,
		KindTriage: len(rep.Fixes) > 0 || len(rep.AddTo) > 0 || len(rep.NotFixed) > 0,
		KindFix:    len(rep.ChangedTests) > 0,
		KindReview: rep.Tried != nil || len(rep.ReviewFindings) > 0 || rep.Changes != "" || rep.Found != "" || rep.Fixed != "" || rep.Left != "" || rep.CheckYourself != "" || len(rep.AskFileNotes) > 0 || len(rep.ReviewVerdicts) > 0 || len(rep.Screenshots) > 0 || rep.NoScreenshots != "",
	}
	if kind != KindBuild && kind != KindFix && (rep.SkipReason != "" || len(rep.CommentAnswers) > 0 || rep.TaskChange != nil || len(rep.NewTasks) > 0 || rep.TestCommand != nil || rep.TrySteps != "") {
		p = append(p, fmt.Sprintf("this %s report carries fields of a build report", kind))
	}
	if kind != KindBuild && len(rep.FindingAnswers) > 0 {
		p = append(p, fmt.Sprintf("this %s report carries finding_answers of a build report", kind))
	}
	for k, set := range has {
		if set && (k != kind || rep.Outcome == OutcomeFailure) {
			p = append(p, fmt.Sprintf("this %s %s report carries fields of a successful %s report", kind, rep.Outcome, k))
		}
	}
	return p
}

// Cancel moves a task to cancelled at once, ending any run without
// contacting the worker (TQ-20, TQ-43).
func (s *Store) Cancel(taskID int64, who string) error {
	limits, err := s.Limits()
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		task, err := taskByID(tx, taskID)
		if err != nil {
			return err
		}
		if !cancellableKinds[task.Kind] {
			return conflict(fmt.Sprintf("a %s task can only be cancelled through its epic", task.Kind))
		}
		if task.Kind == KindRelease && task.State != TaskReady {
			// A running release may be deploying; the worker can't be told.
			return conflict("a release can be cancelled only before a worker takes it")
		}
		now := ts(s.Now())
		if err := cancelTask(tx, task, who, "cancelled", now); err != nil {
			return err
		}
		if task.Kind == KindRelease {
			// R51: the cancelled release may have been in the way. Its own
			// commit is not released automatically again.
			return autoRelease(tx, task.ProjectID, now)
		}
		if task.Kind == KindReview {
			// The review will not happen: the human gets the epic as it is.
			return skipReview(tx, task.EpicID, "review cancelled", who, now)
		}
		if task.Kind == KindPlan {
			return applyAutoSteps(tx, task.ProjectID, limits.RoundLimit, now)
		}
		// A running write task has ended: messages it never received go
		// into the next one at once (RQ-21). A ready one received nothing,
		// so cancelling it starts nothing.
		if task.Kind == KindWrite && task.State == TaskRunning {
			return followUpWrite(tx, task, now)
		}
		return nil
	})
}

// SkipReview cancels the epic's open review task and sends the epic to the
// human's review, marked not reviewed (R8).
func (s *Store) SkipReview(epicID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		e, err := epicByID(tx, epicID)
		if err != nil {
			return err
		}
		if e.State != EpicActive && e.State != EpicPaused {
			return conflict(fmt.Sprintf("epic E%d is %s; only an active or paused epic has a review to skip", e.Number, e.State))
		}
		var id int64
		err = tx.QueryRow(`SELECT id FROM tasks WHERE epic_id = ? AND kind = ? AND state IN (?, ?, ?) ORDER BY id DESC LIMIT 1`,
			epicID, KindReview, TaskWaiting, TaskReady, TaskRunning).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return conflict(fmt.Sprintf("epic E%d has no review that is waiting or running", e.Number))
		}
		if err != nil {
			return err
		}
		task, err := taskByID(tx, id)
		if err != nil {
			return err
		}
		now := ts(s.Now())
		if err := cancelTask(tx, task, who, "review skipped", now); err != nil {
			return err
		}
		return skipReview(tx, epicID, "skipped by the human", who, now)
	})
}

func cancelTask(tx *sql.Tx, task Task, who, note, now string) error {
	switch task.State {
	case TaskWaiting, TaskReady, TaskRunning, TaskFailed:
	default:
		return conflict(fmt.Sprintf("task %d is %s and cannot be cancelled", task.ID, task.State))
	}
	if _, err := tx.Exec(`UPDATE runs SET ended_at = ?, outcome = 'cancelled' WHERE task_id = ? AND ended_at IS NULL`, now, task.ID); err != nil {
		return err
	}
	return setTaskState(tx, task.ID, task.State, TaskCancelled, who, note, now)
}

// Retry moves a failed task back to ready with no failed attempts (TQ-1).
func (s *Store) Retry(taskID int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		task, err := taskByID(tx, taskID)
		if err != nil {
			return err
		}
		if task.State != TaskFailed {
			return conflict(fmt.Sprintf("task %d is %s; only a failed task can be retried", taskID, task.State))
		}
		if task.Kind == KindRelease {
			return conflict("a release is not retried: its tag may exist already. Start a new release from the Release page")
		}
		if task.Kind == KindReview && task.EpicID != 0 {
			e, err := epicByID(tx, task.EpicID)
			if err != nil {
				return err
			}
			if e.State != EpicActive && e.State != EpicPaused {
				return conflict(fmt.Sprintf("epic E%d already went to the human without the review", e.Number))
			}
		}
		if _, err := tx.Exec(`UPDATE tasks SET failed_attempts = 0 WHERE id = ?`, taskID); err != nil {
			return err
		}
		return setTaskState(tx, taskID, TaskFailed, TaskReady, who, "retried", ts(s.Now()))
	})
}

const taskCols = `id, kind, project_id, COALESCE(session_id, 0), state, priority, failed_attempts, created_at,
	COALESCE(epic_id, 0), round, cycle, COALESCE(breakdown_id, 0), title, brief, criteria, tests, review_commit`

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.Kind, &t.ProjectID, &t.SessionID, &t.State, &t.Priority, &t.FailedAttempts, &t.CreatedAt,
		&t.EpicID, &t.Round, &t.Cycle, &t.BreakdownID, &t.Title, &t.Brief, &t.Criteria, &t.Tests, &t.ReviewCommit)
	return t, err
}

// Task returns one task, or ErrNotFound.
func (s *Store) Task(id int64) (Task, error) { return taskByID(s.db, id) }

func taskByID(q querier, id int64) (Task, error) {
	t, err := scanTask(q.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return t, ErrNotFound
	}
	return t, err
}

// Tasks returns a project's tasks, newest first.
func (s *Store) Tasks(projectID int64) ([]Task, error) {
	return s.queryTasks(`SELECT `+taskCols+` FROM tasks WHERE project_id = ? ORDER BY id DESC`, projectID)
}

// FailedTasks returns every failed task, for "Needs you".
func (s *Store) FailedTasks() ([]Task, error) {
	return s.queryTasks(`SELECT ` + taskCols + ` FROM tasks WHERE state = 'failed' ORDER BY id`)
}

func (s *Store) queryTasks(query string, args ...any) ([]Task, error) {
	return queryTasks(s.db, query, args...)
}

func queryTasks(q querier, query string, args ...any) ([]Task, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

const runCols = `id, task_id, worker_id, slot, started_at, lease_end, COALESCE(ended_at, ''), outcome, summary, commit_sha, late_at, late_report, give_back_reason, available_at, skip_reason, try_steps`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.TaskID, &r.WorkerID, &r.Slot, &r.StartedAt, &r.LeaseEnd, &r.EndedAt, &r.Outcome, &r.Summary, &r.Commit, &r.LateAt, &r.LateReport, &r.GiveBackReason, &r.AvailableAt, &r.SkipReason, &r.TrySteps)
	return r, err
}

// Run returns one run, or ErrNotFound.
func (s *Store) Run(id int64) (Run, error) { return runByID(s.db, id) }

func runByID(q querier, id int64) (Run, error) {
	r, err := scanRun(q.QueryRow(`SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return r, ErrNotFound
	}
	return r, err
}

// Runs returns a task's runs, oldest first.
func (s *Store) Runs(taskID int64) ([]Run, error) {
	rows, err := s.db.Query(`SELECT `+runCols+` FROM runs WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TaskEvents returns a task's state history, oldest first.
func (s *Store) TaskEvents(taskID int64) ([]TaskEvent, error) {
	rows, err := s.db.Query(`SELECT from_state, to_state, at, who, note FROM task_events WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskEvent
	for rows.Next() {
		var e TaskEvent
		if err := rows.Scan(&e.From, &e.To, &e.At, &e.Who, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
