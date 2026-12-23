package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// TestScope is the instruction every build, fix and merge claim carries
// (TQ-60).
const TestScope = "Run only the tests that concern your change, not the project's whole test suite."

// BuildContext is the extra content of a build claim (TQ-34).
type BuildContext struct {
	Epic         Epic
	Approach     string // the epic's latest breakdown approach
	Requirements []Requirement
	Comments     []Comment
	Dependencies []DependencyOutcome
	Capabilities []string
	TestCommand  string
	Instruction  string // TQ-60
	// SendBacks are the epic's send backs with their images, oldest first.
	SendBacks []SendBack
	// ReviewFindings are the blocking findings a fix task holds (R6).
	ReviewFindings []ReviewFinding
}

// DependencyOutcome is what a build task's dependency ended with.
type DependencyOutcome struct {
	TaskID      int64
	Title       string
	State       string
	Summaries   []string
	SkipReasons []string
}

// buildContext assembles a build claim's content.
func (s *Store) buildContext(task Task) (*BuildContext, error) {
	e, err := s.Epic(task.EpicID)
	if err != nil {
		return nil, err
	}
	bc := &BuildContext{Epic: e, Instruction: TestScope}
	if bc.Requirements, err = epicRequirementVersions(s.db, e); err != nil {
		return nil, err
	}
	err = s.db.QueryRow(`SELECT approach FROM breakdowns WHERE epic_id = ? ORDER BY version DESC LIMIT 1`, e.ID).Scan(&bc.Approach)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if bc.Comments, err = s.Comments(task.ID); err != nil {
		return nil, err
	}
	detail, err := s.TaskDetail(task.ID)
	if err != nil {
		return nil, err
	}
	bc.Capabilities = detail.Capabilities
	if bc.SendBacks, err = s.EpicSendBacks(e.ID); err != nil {
		return nil, err
	}
	for _, d := range detail.DependsOn {
		o := DependencyOutcome{TaskID: d.ID, Title: d.Title, State: d.State}
		runs, err := s.Runs(d.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			if r.Summary != "" {
				o.Summaries = append(o.Summaries, r.Summary)
			}
			if r.SkipReason != "" {
				o.SkipReasons = append(o.SkipReasons, r.SkipReason)
			}
		}
		bc.Dependencies = append(bc.Dependencies, o)
	}
	p, err := s.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	bc.TestCommand = p.TestCommand
	if bc.ReviewFindings, err = fixFindings(s.db, task.ID); err != nil {
		return nil, err
	}
	return bc, nil
}

// deliverComments marks every comment on the run's task that no run has
// got yet as delivered to this run, and returns those comments (TQ-48).
func deliverComments(tx *sql.Tx, taskID, runID int64) ([]Comment, error) {
	fresh, err := loadComments(tx, `c.task_id = ? AND c.delivered_run IS NULL`, taskID)
	if err != nil || len(fresh) == 0 {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE task_comments SET delivered_run = ? WHERE task_id = ? AND delivered_run IS NULL`, runID, taskID); err != nil {
		return nil, err
	}
	for i := range fresh {
		fresh[i].DeliveredRun = runID
	}
	return fresh, nil
}

// CommentAnswerInput answers one comment in a done or skip report (TQ-49).
type CommentAnswerInput struct {
	Comment int64  `json:"comment"`
	Answer  string `json:"answer"`
}

// TaskChangeInput changes the reporting task's brief and acceptance
// criteria, with a reason (TQ-3).
type TaskChangeInput struct {
	Brief    string `json:"brief"`
	Criteria string `json:"criteria"`
	Reason   string `json:"reason"`
}

// NewTaskInput is a build task a build report adds to its epic (TQ-31).
// DependsOn names other new tasks by key; DependsOnTasks names existing
// tasks of the same epic by ID.
type NewTaskInput struct {
	DraftInput
	DependsOnTasks []int64 `json:"depends_on_tasks,omitempty"`
}

// CommentsError refuses a done or skip report while comments are not
// answered or not yet delivered (TQ-49). Comments are the ones to answer.
type CommentsError struct {
	Problems []string
	Comments []Comment
}

func (e *CommentsError) Error() string {
	return "comments to answer: " + strings.Join(e.Problems, "; ")
}

// checkBuildFields lists what is wrong with a build report's own fields
// before anything is looked up.
func checkBuildFields(rep *Report) []string {
	var p []string
	rep.Commit = strings.TrimSpace(rep.Commit)
	rep.SkipReason = strings.TrimSpace(rep.SkipReason)
	rep.TrySteps = strings.TrimSpace(rep.TrySteps)
	if rep.Outcome == OutcomeFailure {
		if rep.SkipReason != "" || len(rep.FindingAnswers) > 0 || len(rep.CommentAnswers) > 0 || rep.TaskChange != nil || len(rep.NewTasks) > 0 || rep.TestCommand != nil || rep.TrySteps != "" {
			p = append(p, "a failure report carries only a summary and maybe a commit")
		}
		return p
	}
	if rep.SkipReason == "" && rep.Commit == "" {
		p = append(p, "a successful report needs the commit that holds the work (on the epic branch for build, the base branch for fix), or a skip_reason")
	}
	if c := rep.TaskChange; c != nil {
		c.Brief, c.Criteria, c.Reason = strings.TrimSpace(c.Brief), strings.TrimSpace(c.Criteria), strings.TrimSpace(c.Reason)
		if c.Reason == "" {
			p = append(p, "task_change: a reason is required")
		}
		if c.Brief == "" || c.Criteria == "" {
			p = append(p, "task_change: give the whole new brief and acceptance criteria")
		}
	}
	for i := range rep.CommentAnswers {
		rep.CommentAnswers[i].Answer = strings.TrimSpace(rep.CommentAnswers[i].Answer)
		if rep.CommentAnswers[i].Answer == "" {
			p = append(p, fmt.Sprintf("comment %d: the answer is empty", rep.CommentAnswers[i].Comment))
		}
	}
	return p
}

// checkCommentAnswers checks that a done or skip report answers every
// comment, each delivered (TQ-49). It returns the task's comments and the
// answers, the problems that refuse the report, or a *CommentsError.
func checkCommentAnswers(tx *sql.Tx, task Task, rep *Report) ([]Comment, map[int64]string, []string, error) {
	comments, err := loadComments(tx, `c.task_id = ?`, task.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	answers := map[int64]string{}
	for _, a := range rep.CommentAnswers {
		answers[a.Comment] = a.Answer
	}
	var problems []string
	var pending []Comment
	known := map[int64]bool{}
	for _, c := range comments {
		known[c.ID] = true
		_, given := answers[c.ID]
		switch {
		case c.Answer != nil:
			if given {
				problems = append(problems, fmt.Sprintf("comment %d was answered by run %d already", c.ID, c.Answer.RunID))
			}
		case c.DeliveredRun == 0:
			pending = append(pending, c)
		case !given:
			pending = append(pending, c)
		}
	}
	for id := range answers {
		if !known[id] {
			problems = append(problems, fmt.Sprintf("comment %d is not a comment on this task", id))
		}
	}
	if len(problems) > 0 {
		return nil, nil, problems, nil
	}
	if len(pending) > 0 {
		var p []string
		for _, c := range pending {
			if c.DeliveredRun == 0 {
				p = append(p, fmt.Sprintf("comment %d is new: read it and answer it", c.ID))
			} else {
				p = append(p, fmt.Sprintf("comment %d is not answered", c.ID))
			}
		}
		return nil, nil, nil, &CommentsError{Problems: p, Comments: pending}
	}
	return comments, answers, nil, nil
}

// applyWorkReport keeps what build and fix reports share: comment
// answers, a change of the task's text, and a new test command (TQ-3,
// TQ-49, RQ-30).
func applyWorkReport(tx *sql.Tx, task Task, runID int64, rep *Report, comments []Comment, answers map[int64]string, who, now string) error {
	for _, c := range comments {
		if a, ok := answers[c.ID]; ok {
			if _, err := tx.Exec(`INSERT INTO comment_answers(comment_id, run_id, answer, at) VALUES (?, ?, ?, ?)`, c.ID, runID, a, now); err != nil {
				return err
			}
		}
	}
	if c := rep.TaskChange; c != nil {
		if _, err := tx.Exec(`INSERT INTO task_changes(task_id, run_id, old_brief, old_criteria, new_brief, new_criteria, reason, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, task.ID, runID, task.Brief, task.Criteria, c.Brief, c.Criteria, c.Reason, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE tasks SET brief = ?, criteria = ? WHERE id = ?`, c.Brief, c.Criteria, task.ID); err != nil {
			return err
		}
	}
	if rep.TestCommand != nil {
		return setTestCommand(tx, task.ProjectID, *rep.TestCommand, who, now)
	}
	return nil
}

// acceptBuild applies a build task's done or skip report (TQ-3, TQ-15,
// TQ-16, TQ-31, TQ-49, TQ-50, RQ-30, TQ-63). It returns the problems that
// refuse it, or a *CommentsError.
func acceptBuild(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) (map[string]int64, []string, error) {
	if problems, err := checkFindingAnswers(tx, task, rep.FindingAnswers); err != nil || len(problems) > 0 {
		return nil, problems, err
	}
	comments, answers, problems, err := checkCommentAnswers(tx, task, rep)
	if err != nil || len(problems) > 0 {
		return nil, problems, err
	}
	newIDs, problems, err := addNewTasks(tx, task, rep.NewTasks, who, now)
	if err != nil || len(problems) > 0 {
		return nil, problems, err
	}
	if err := applyWorkReport(tx, task, runID, rep, comments, answers, who, now); err != nil {
		return nil, nil, err
	}
	for _, a := range rep.FindingAnswers {
		if _, err := tx.Exec(`INSERT INTO fix_answers(task_id, run_id, finding, answer) VALUES (?, ?, ?, ?)`, task.ID, runID, a.Finding, clipText(strings.TrimSpace(a.Answer), 20000)); err != nil {
			return nil, nil, err
		}
	}
	to, note := TaskDone, fmt.Sprintf("run %d succeeded", runID)
	if rep.SkipReason != "" {
		to, note = TaskSkipped, fmt.Sprintf("run %d skipped it: %s", runID, rep.SkipReason)
	}
	if err := setTaskState(tx, task.ID, TaskRunning, to, who, note, now); err != nil {
		return nil, nil, err
	}
	if err := refreshReadiness(tx, task.ProjectID, ServerActor, now); err != nil {
		return nil, nil, err
	}
	return newIDs, nil, reviewIfFinished(tx, task.EpicID, rep.Commit, now)
}

// addNewTasks adds the build tasks a report brings (TQ-31). Each must meet
// TQ-2, TQ-4, TQ-32 and TQ-38. Tasks that depend on the reporting task
// also depend on every new one.
func addNewTasks(tx *sql.Tx, task Task, in []NewTaskInput, who, now string) (map[string]int64, []string, error) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	caps, err := capabilityList(tx)
	if err != nil {
		return nil, nil, err
	}
	capSet := map[string]bool{}
	for _, c := range caps {
		capSet[c] = true
	}
	drafts := make([]DraftInput, len(in))
	for i := range in {
		drafts[i] = in[i].DraftInput
	}
	problems := checkDrafts(drafts, capSet)
	for i := range in {
		in[i].DraftInput = drafts[i]
	}
	// The whole epic's graph, with the new tasks and the TQ-31 edges.
	epicTasks, err := queryTasks(tx, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'build'`, task.EpicID)
	if err != nil {
		return nil, nil, err
	}
	inEpic := map[int64]bool{}
	for _, t := range epicTasks {
		inEpic[t.ID] = true
	}
	graph := map[string][]string{}
	name := func(id int64) string { return fmt.Sprintf("#%d", id) }
	rows, err := tx.Query(`SELECT d.task_id, d.depends_on FROM task_dependencies d JOIN tasks t ON t.id = d.task_id WHERE t.epic_id = ?`, task.EpicID)
	if err != nil {
		return nil, nil, err
	}
	var dependents []int64
	for rows.Next() {
		var a, b int64
		if err := rows.Scan(&a, &b); err != nil {
			rows.Close()
			return nil, nil, err
		}
		graph[name(a)] = append(graph[name(a)], name(b))
		if b == task.ID {
			dependents = append(dependents, a)
		}
	}
	rows.Close()
	for _, n := range in {
		for _, id := range n.DependsOnTasks {
			if !inEpic[id] {
				problems = append(problems, fmt.Sprintf("task %s: depends on task %d, which is not a build task in this epic", n.Key, id))
			}
			graph["new:"+n.Key] = append(graph["new:"+n.Key], name(id))
		}
		for _, k := range n.DependsOn {
			graph["new:"+n.Key] = append(graph["new:"+n.Key], "new:"+k)
		}
		for _, d := range dependents {
			graph[name(d)] = append(graph[name(d)], "new:"+n.Key)
		}
	}
	if len(problems) == 0 && hasCircle(graph) {
		problems = append(problems, "the new tasks' dependencies form a circle with the epic's tasks")
	}
	if len(problems) > 0 {
		return nil, problems, nil
	}
	ids := map[string]int64{}
	for _, n := range in {
		t := Task{Kind: KindBuild, ProjectID: task.ProjectID, EpicID: task.EpicID, Cycle: task.Cycle, BreakdownID: task.BreakdownID, Priority: n.Priority,
			Title: n.Title, Brief: n.Brief, Criteria: n.Criteria, Tests: n.Tests}
		id, err := insertTask(tx, t, TaskWaiting, who, now)
		if err != nil {
			return nil, nil, err
		}
		ids[n.Key] = id
		for _, c := range n.Capabilities {
			if _, err := tx.Exec(`INSERT INTO task_capabilities(task_id, capability) VALUES (?, ?)`, id, c); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, n := range in {
		deps := append([]int64{}, n.DependsOnTasks...)
		for _, k := range n.DependsOn {
			deps = append(deps, ids[k])
		}
		for _, d := range deps {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO task_dependencies(task_id, depends_on) VALUES (?, ?)`, ids[n.Key], d); err != nil {
				return nil, nil, err
			}
		}
		for _, d := range dependents {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO task_dependencies(task_id, depends_on) VALUES (?, ?)`, d, ids[n.Key]); err != nil {
				return nil, nil, err
			}
		}
	}
	return ids, nil, nil
}

// reviewIfFinished, once every build task in an epic is done, skipped or
// cancelled and no split or check task is open, creates the epic's one
// review task for its newest commit (TQ-29, R3). With no commit the epic
// goes to the human, not reviewed.
// newCommit is the commit of the report being accepted, not yet stored in
// its run; it is the newest, so it wins over earlier runs' commits.
func reviewIfFinished(tx *sql.Tx, epicID int64, newCommit, now string) error {
	e, err := epicByID(tx, epicID)
	if err != nil {
		return err
	}
	if e.State != EpicActive && e.State != EpicPaused {
		return nil
	}
	var open, builds int
	if err := tx.QueryRow(`SELECT
		COUNT(*) FILTER (WHERE kind = 'build' AND state NOT IN ('done', 'skipped', 'cancelled'))
		+ COUNT(*) FILTER (WHERE kind IN ('split', 'check') AND state NOT IN ('done', 'cancelled')),
		COUNT(*) FILTER (WHERE kind = 'build')
		FROM tasks WHERE epic_id = ?`, epicID).Scan(&open, &builds); err != nil {
		return err
	}
	if open > 0 || builds == 0 {
		return nil
	}
	_, commit, err := reviewRun(tx, epicID)
	if err != nil {
		return err
	}
	if newCommit != "" {
		commit = newCommit
	}
	if commit == "" {
		return skipReview(tx, epicID, "no commit", ServerActor, now)
	}
	var openReviews int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE epic_id = ? AND kind = 'review' AND state NOT IN ('done', 'cancelled')`, epicID).Scan(&openReviews); err != nil {
		return err
	}
	if openReviews > 0 {
		return nil
	}
	var done int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks t WHERE t.epic_id = ? AND t.cycle = ? AND t.kind = 'review' AND t.state = 'done'
		AND EXISTS (SELECT 1 FROM runs r JOIN review_tried x ON x.run_id = r.id WHERE r.task_id = t.id)`, epicID, e.Cycle).Scan(&done); err != nil {
		return err
	}
	id, err := insertTask(tx, Task{Kind: KindReview, ProjectID: e.ProjectID, EpicID: e.ID, Cycle: e.Cycle, Round: done + 1, Priority: 3,
		Title: fmt.Sprintf("Review E%d", e.Number)}, TaskReady, ServerActor, now)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE tasks SET review_commit = ? WHERE id = ?`, commit, id)
	return err
}

// skipReview sends an active or paused epic to the human's review without
// a review run, and says why (R3).
func skipReview(tx *sql.Tx, epicID int64, reason, who, now string) error {
	e, err := epicByID(tx, epicID)
	if err != nil {
		return err
	}
	if e.State != EpicActive && e.State != EpicPaused {
		return nil
	}
	if err := setEpicState(tx, e, EpicReview, who, "not reviewed: "+reason, now, EpicActive, EpicPaused); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE epics SET not_reviewed = ? WHERE id = ?`, reason, e.ID)
	return err
}

// TaskChange is a worker's change to a task's text (TQ-3).
type TaskChange struct {
	RunID       int64
	OldBrief    string
	OldCriteria string
	NewBrief    string
	NewCriteria string
	Reason      string
	At          string
}

// TaskChanges returns a task's text changes, oldest first.
func (s *Store) TaskChanges(taskID int64) ([]TaskChange, error) {
	rows, err := s.db.Query(`SELECT run_id, old_brief, old_criteria, new_brief, new_criteria, reason, at FROM task_changes WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskChange
	for rows.Next() {
		var c TaskChange
		if err := rows.Scan(&c.RunID, &c.OldBrief, &c.OldCriteria, &c.NewBrief, &c.NewCriteria, &c.Reason, &c.At); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EpicWork is an epic's build work so far, for its page (TQ-37, TQ-63).
type EpicWork struct {
	LastCommit string // the newest commit a build run reported
	TrySteps   string // the newest text on how to try the epic
	TryRun     int64
	TryAt      string
	Tasks      []TaskWork
}

// TaskWork is one build task's outcome: its last report, and its comments
// with answers.
type TaskWork struct {
	Task       Task
	Summary    string
	SkipReason string
	Commit     string
	Comments   []Comment
}

// EpicWork returns an epic's build tasks with their outcomes.
func (s *Store) EpicWork(epicID int64) (EpicWork, error) {
	var w EpicWork
	_, last, err := reviewRun(s.db, epicID)
	if err != nil {
		return w, err
	}
	w.LastCommit = last
	err = s.db.QueryRow(`SELECT r.try_steps, r.id, r.ended_at FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.epic_id = ? AND t.kind = 'build' AND r.outcome = 'success' AND r.try_steps <> ''
		ORDER BY r.ended_at DESC, r.id DESC LIMIT 1`, epicID).Scan(&w.TrySteps, &w.TryRun, &w.TryAt)
	if err != nil && err != sql.ErrNoRows {
		return w, err
	}
	tasks, err := queryTasks(s.db, `SELECT `+taskCols+` FROM tasks WHERE epic_id = ? AND kind = 'build' ORDER BY id`, epicID)
	if err != nil {
		return w, err
	}
	for _, t := range tasks {
		tw := TaskWork{Task: t}
		err := s.db.QueryRow(`SELECT summary, skip_reason, commit_sha FROM runs WHERE task_id = ? AND ended_at IS NOT NULL AND outcome IN ('success', 'failure')
			ORDER BY id DESC LIMIT 1`, t.ID).Scan(&tw.Summary, &tw.SkipReason, &tw.Commit)
		if err != nil && err != sql.ErrNoRows {
			return w, err
		}
		if tw.Comments, err = s.Comments(t.ID); err != nil {
			return w, err
		}
		w.Tasks = append(w.Tasks, tw)
	}
	return w, nil
}
