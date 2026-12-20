package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// FixLimit is the number of fix tasks in a row a failing test gets
// before it needs the human (RQ-34).
const FixLimit = 3

// FixInput is a new fix task in a triage report (RQ-33, TQ-59).
type FixInput struct {
	Title        string   `json:"title,omitempty"`
	Brief        string   `json:"brief"`
	Criteria     string   `json:"criteria"`
	Priority     int      `json:"priority"`
	Tests        []int64  `json:"tests"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// AddToFixInput adds tests to an unfinished fix task (RQ-33).
type AddToFixInput struct {
	Task  int64   `json:"task"`
	Tests []int64 `json:"tests"`
}

// NotFixedInput is a reason why a test gets no fix (RQ-33).
type NotFixedInput struct {
	Test   int64  `json:"test"`
	Reason string `json:"reason"`
}

// ChangedTestInput is a test a fix changed, with why it disagreed with
// its requirement (WK-56).
type ChangedTestInput struct {
	Test   int64  `json:"test"`
	Reason string `json:"reason"`
}

// openFixStates are the states in which a fix task covers its tests for
// RQ-31: a failed one too, as the human can retry it.
const openFixStates = `('waiting', 'ready', 'running', 'failed')`

// testHeld says why a test must not cause triage now (RQ-31, RQ-34), or
// "". A reason why not, or three fixes in a row after which a run with
// results still failed it, hold it until it passes or the human allows
// more fixes.
func testHeld(q querier, testID int64) (string, error) {
	since, err := fixCountStart(q, testID)
	if err != nil {
		return "", err
	}
	var reason string
	err = q.QueryRow(`SELECT reason FROM triage_reasons WHERE test_id = ? AND at > ? ORDER BY id DESC LIMIT 1`, testID, since).Scan(&reason)
	if err == nil {
		return "a triage gave a reason why not: " + reason, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	n, stopped, err := fixCount(q, testID)
	if err != nil || !stopped {
		return "", err
	}
	return fmt.Sprintf("it still failed after %d fix tasks in a row", n), nil
}

// fixCountStart is when the count of RQ-34 starts again: the test's last
// pass or the human's last "allow more", whichever is newer.
func fixCountStart(q querier, testID int64) (string, error) {
	var since string
	err := q.QueryRow(`SELECT MAX(COALESCE((SELECT MAX(at) FROM test_results WHERE test_id = ? AND result = 'pass'), ''),
		COALESCE((SELECT MAX(at) FROM fix_allowances WHERE test_id = ?), ''))`, testID, testID).Scan(&since)
	return since, err
}

// fixEnds returns when each done or skipped fix task covering a test
// ended, after since, oldest first. Cancelled and failed ones do not
// count (RQ-34).
func fixEnds(q querier, testID int64, since string) ([]string, error) {
	rows, err := q.Query(`SELECT MAX(e.at) FROM task_tests tt JOIN tasks t ON t.id = tt.task_id
		JOIN task_events e ON e.task_id = t.id AND e.to_state = t.state
		WHERE tt.test_id = ? AND t.kind = 'fix' AND t.state IN ('done', 'skipped')
		GROUP BY t.id HAVING MAX(e.at) > ? ORDER BY 1`, testID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		out = append(out, at)
	}
	return out, rows.Err()
}

// fixCount is RQ-34's count for a test: the done or skipped fix tasks
// covering it since it last passed or the human allowed more. stopped is
// true once a run that counts (runCounts), claimed after the third of
// them ended, still failed or blocked the test. A run claimed before that
// fix ended does not count.
func fixCount(q querier, testID int64) (int, bool, error) {
	since, err := fixCountStart(q, testID)
	if err != nil {
		return 0, false, err
	}
	ends, err := fixEnds(q, testID, since)
	if err != nil || len(ends) < FixLimit {
		return len(ends), false, err
	}
	rows, err := q.Query(`SELECT x.run_id FROM test_results x JOIN runs r ON r.id = x.run_id
		WHERE x.test_id = ? AND x.result IN ('fail', 'blocked') AND r.started_at > ? ORDER BY r.ended_at, r.id`,
		testID, ends[FixLimit-1])
	if err != nil {
		return 0, false, err
	}
	var runs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, false, err
		}
		runs = append(runs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	for _, id := range runs {
		counts, err := runCounts(q, id)
		if err != nil || counts {
			return len(ends), counts, err
		}
	}
	return len(ends), false, nil
}

// runCounts says whether a finished test run may start triage and counts
// for RQ-34 (RQ-31): it has results, or the project's run before it had
// none, or there was none. A run with no results after one with results
// is likely an outage, such as a package registry that is down; a second
// one in a row, or the first run ever, means the test command itself
// does not work.
func runCounts(q querier, runID int64) (bool, error) {
	var counts bool
	err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM test_results WHERE run_id = ?1 AND result IN ('pass', 'fail'))
		OR NOT EXISTS (SELECT 1 FROM test_results x WHERE x.result IN ('pass', 'fail') AND x.run_id = (
			SELECT p.id FROM runs p JOIN tasks pt ON pt.id = p.task_id, runs r JOIN tasks rt ON rt.id = r.task_id
			WHERE r.id = ?1 AND pt.project_id = rt.project_id AND pt.kind = 'test' AND p.outcome = 'success'
				AND (p.ended_at < r.ended_at OR (p.ended_at = r.ended_at AND p.id < r.id))
			ORDER BY p.ended_at DESC, p.id DESC LIMIT 1))`, runID).Scan(&counts)
	return counts, err
}

// afterTestRun creates one triage task if the run's results call for it
// (RQ-29, RQ-31).
func afterTestRun(tx *sql.Tx, task Task, runID int64, now string) error {
	var started string
	if err := tx.QueryRow(`SELECT started_at FROM runs WHERE id = ?`, runID).Scan(&started); err != nil {
		return err
	}
	type res struct {
		testID, number, version int64
		result                  string
	}
	rows, err := tx.Query(`SELECT r.test_id, t.number, r.version_id, r.result FROM test_results r JOIN tests t ON t.id = r.test_id
		WHERE r.run_id = ? ORDER BY t.number`, runID)
	if err != nil {
		return err
	}
	var results []res
	for rows.Next() {
		var r res
		if err := rows.Scan(&r.testID, &r.number, &r.version, &r.result); err != nil {
			rows.Close()
			return err
		}
		results = append(results, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if counts, err := runCounts(tx, runID); err != nil || !counts {
		return err
	}
	reqs, err := loadRequirements(tx, task.ProjectID, 0)
	if err != nil {
		return err
	}
	failing := map[int64]bool{} // approved version ID of a failing requirement
	for _, r := range reqs {
		if r.Progress == ProgressFailing {
			failing[r.Approved.ID] = true
		}
	}
	var tests []int64
	for _, r := range results {
		if r.result == ResultPass || !failing[r.version] {
			continue
		}
		var covered bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM task_tests tt JOIN tasks t ON t.id = tt.task_id
			WHERE tt.test_id = ? AND t.kind = 'fix' AND (t.state IN `+openFixStates+`
				OR (t.state IN ('done', 'skipped') AND EXISTS (SELECT 1 FROM task_events e
					WHERE e.task_id = t.id AND e.to_state = t.state AND e.at > ?))))`, r.testID, started).Scan(&covered); err != nil {
			return err
		}
		if covered {
			continue
		}
		held, err := testHeld(tx, r.testID)
		if err != nil {
			return err
		}
		if held == "" {
			tests = append(tests, r.testID)
		}
	}
	if len(tests) == 0 {
		return nil
	}
	var open bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM tasks WHERE project_id = ? AND kind = 'triage' AND state NOT IN ('done', 'cancelled'))`, task.ProjectID).Scan(&open); err != nil {
		return err
	}
	if open {
		return nil // that triage's report must come first; the next run looks again
	}
	id, err := insertTask(tx, Task{Kind: KindTriage, ProjectID: task.ProjectID, Priority: 3}, TaskReady, ServerActor, now)
	if err != nil {
		return err
	}
	for _, t := range tests {
		if _, err := tx.Exec(`INSERT INTO task_tests(task_id, test_id, at) VALUES (?, ?, ?)`, id, t, now); err != nil {
			return err
		}
	}
	return nil
}

// FailedTest is a test with its requirement and newest result from a test
// run, as triage and fix claims hold them (RQ-32, TQ-34).
type FailedTest struct {
	TestID            int64
	Number            int64
	Title             string
	RequirementNumber int64
	RequirementTitle  string
	Result            string
	Log               string
	Commit            string
	At                string
	LastPassCommit    string // "" if it never passed
	LastPassAt        string
}

// FixSummary is a fix task in a triage claim.
type FixSummary struct {
	TaskID int64
	State  string
	Title  string
	Brief  string
	Tests  []int64
}

// MergedCommit is a commit merged into the base branch, by a merge or a
// fix task.
type MergedCommit struct {
	TaskID  int64
	Kind    string
	Commit  string
	Summary string
	At      string
}

// TriageContext is the extra content of a triage claim (RQ-32).
type TriageContext struct {
	Tests     []FailedTest
	Merged    []MergedCommit
	Queue     []FixSummary
	Cancelled []FixSummary // cancelled fixes of these tests since they last passed
	// Capabilities are the hub's capabilities, the only ones a fix may
	// need.
	Capabilities []string
}

// failedTests loads the tests of a task (task_tests) with their newest
// run result.
func failedTests(q querier, taskID int64) ([]FailedTest, error) {
	rows, err := q.Query(`SELECT t.id, t.number, r.number, tt.test_id FROM task_tests tt JOIN tests t ON t.id = tt.test_id
		JOIN requirements r ON r.id = t.requirement_id WHERE tt.task_id = ? ORDER BY t.number`, taskID)
	if err != nil {
		return nil, err
	}
	var out []FailedTest
	for rows.Next() {
		var f FailedTest
		var dummy int64
		if err := rows.Scan(&f.TestID, &f.Number, &f.RequirementNumber, &dummy); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		f := &out[i]
		err := q.QueryRow(`SELECT v.title, tv.title FROM requirement_versions v JOIN tests t ON t.requirement_id = v.requirement_id
			JOIN test_versions tv ON tv.version_id = v.id AND tv.test_id = t.id
			WHERE t.id = ? ORDER BY CASE v.state WHEN 'approved' THEN 0 ELSE 1 END, v.version DESC LIMIT 1`, f.TestID).Scan(&f.RequirementTitle, &f.Title)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		err = q.QueryRow(`SELECT result, log, commit_sha, at FROM test_results WHERE test_id = ? AND run_id IS NOT NULL
			ORDER BY at DESC, id DESC LIMIT 1`, f.TestID).Scan(&f.Result, &f.Log, &f.Commit, &f.At)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		err = q.QueryRow(`SELECT commit_sha, at FROM test_results WHERE test_id = ? AND result = 'pass'
			ORDER BY at DESC, id DESC LIMIT 1`, f.TestID).Scan(&f.LastPassCommit, &f.LastPassAt)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
	}
	return out, nil
}

func fixSummaries(q querier, where string, args ...any) ([]FixSummary, error) {
	tasks, err := queryTasks(q, `SELECT `+taskCols+` FROM tasks WHERE kind = 'fix' AND `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	var out []FixSummary
	for _, t := range tasks {
		fs := FixSummary{TaskID: t.ID, State: t.State, Title: t.Title, Brief: t.Brief}
		if fs.Tests, err = taskTestNumbers(q, t.ID); err != nil {
			return nil, err
		}
		out = append(out, fs)
	}
	return out, nil
}

func taskTestNumbers(q querier, taskID int64) ([]int64, error) {
	rows, err := q.Query(`SELECT t.number FROM task_tests tt JOIN tests t ON t.id = tt.test_id WHERE tt.task_id = ? ORDER BY t.number`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) triageContext(task Task) (*TriageContext, error) {
	tc := &TriageContext{}
	var err error
	if tc.Capabilities, err = s.Capabilities(); err != nil {
		return nil, err
	}
	if tc.Tests, err = failedTests(s.db, task.ID); err != nil {
		return nil, err
	}
	// Merged since the oldest last pass among the tests; all if one never
	// passed.
	since := ""
	for i, f := range tc.Tests {
		if i == 0 || f.LastPassAt < since {
			since = f.LastPassAt
		}
	}
	rows, err := s.db.Query(`SELECT t.id, t.kind, r.commit_sha, r.summary, r.ended_at FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project_id = ? AND t.kind IN ('merge', 'fix') AND r.outcome = 'success' AND r.commit_sha <> '' AND r.review = '' AND r.ended_at > ?
		ORDER BY r.ended_at, r.id`, task.ProjectID, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m MergedCommit
		if err := rows.Scan(&m.TaskID, &m.Kind, &m.Commit, &m.Summary, &m.At); err != nil {
			rows.Close()
			return nil, err
		}
		tc.Merged = append(tc.Merged, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if tc.Queue, err = fixSummaries(s.db, `project_id = ? AND state IN `+openFixStates, task.ProjectID); err != nil {
		return nil, err
	}
	for _, f := range tc.Tests {
		cs, err := fixSummaries(s.db, `state = 'cancelled' AND id IN (SELECT task_id FROM task_tests WHERE test_id = ?)
			AND EXISTS (SELECT 1 FROM task_events e WHERE e.task_id = tasks.id AND e.to_state = 'cancelled' AND e.at > ?)`, f.TestID, f.LastPassAt)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			dup := false
			for _, have := range tc.Cancelled {
				dup = dup || have.TaskID == c.TaskID
			}
			if !dup {
				tc.Cancelled = append(tc.Cancelled, c)
			}
		}
	}
	return tc, nil
}

// checkTriageFields trims a triage report's own fields and lists what is
// wrong with them before anything is looked up.
func checkTriageFields(rep *Report) []string {
	var p []string
	for i := range rep.Fixes {
		f := &rep.Fixes[i]
		f.Title, f.Brief, f.Criteria = strings.TrimSpace(f.Title), strings.TrimSpace(f.Brief), strings.TrimSpace(f.Criteria)
		label := fmt.Sprintf("fix %d", i+1)
		if f.Brief == "" {
			p = append(p, label+": a brief is required")
		}
		if f.Criteria == "" {
			p = append(p, label+": acceptance criteria are required")
		}
		if f.Priority < 1 || f.Priority > 5 {
			p = append(p, label+": priority must be 1 to 5")
		}
		if len(f.Tests) == 0 {
			p = append(p, label+": name at least one failed test")
		}
		if len([]rune(f.Title)) > 60 {
			p = append(p, label+": the title is over 60 characters")
		}
	}
	for i := range rep.NotFixed {
		rep.NotFixed[i].Reason = strings.TrimSpace(rep.NotFixed[i].Reason)
		if rep.NotFixed[i].Reason == "" {
			p = append(p, fmt.Sprintf("T%d: the reason why not is empty", rep.NotFixed[i].Test))
		}
	}
	return p
}

// acceptTriage applies a triage report (RQ-33, RQ-34, TQ-59): every test
// of the task is covered once, by a new fix task, an unfinished one, or
// a reason why not.
func acceptTriage(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) ([]string, error) {
	nums, err := taskTestNumbers(tx, task.ID)
	if err != nil {
		return nil, err
	}
	ids := map[int64]int64{} // number to test ID, of the project
	rows, err := tx.Query(`SELECT number, id FROM tests WHERE project_id = ?`, task.ProjectID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n, id int64
		if err := rows.Scan(&n, &id); err != nil {
			rows.Close()
			return nil, err
		}
		ids[n] = id
	}
	rows.Close()
	mine := map[int64]bool{}
	for _, n := range nums {
		mine[n] = true
	}
	var problems []string
	covered := map[int64]int{}
	cover := func(n int64, where string) {
		if !mine[n] {
			problems = append(problems, fmt.Sprintf("%s: T%d is not one of this triage's tests", where, n))
		}
		covered[n]++
	}
	caps, err := capabilityList(tx)
	if err != nil {
		return nil, err
	}
	capSet := map[string]bool{}
	for _, c := range caps {
		capSet[c] = true
	}
	for i, f := range rep.Fixes {
		for _, n := range f.Tests {
			cover(n, fmt.Sprintf("fix %d", i+1))
		}
		for _, c := range f.Capabilities {
			if !capSet[c] {
				problems = append(problems, fmt.Sprintf("fix %d: capability %q is not in the list", i+1, c))
			}
		}
	}
	for _, a := range rep.AddTo {
		var state string
		err := tx.QueryRow(`SELECT state FROM tasks WHERE id = ? AND kind = 'fix' AND project_id = ?`, a.Task, task.ProjectID).Scan(&state)
		switch {
		case err == sql.ErrNoRows:
			problems = append(problems, fmt.Sprintf("task %d is not a fix task of this project", a.Task))
		case err != nil:
			return nil, err
		case !strings.Contains(openFixStates, "'"+state+"'"):
			problems = append(problems, fmt.Sprintf("fix task %d is %s; add tests only to an unfinished one", a.Task, state))
		}
		if len(a.Tests) == 0 {
			problems = append(problems, fmt.Sprintf("add_to task %d: name at least one test", a.Task))
		}
		for _, n := range a.Tests {
			cover(n, fmt.Sprintf("add_to task %d", a.Task))
		}
	}
	for _, nf := range rep.NotFixed {
		cover(nf.Test, "not_fixed")
	}
	for _, n := range nums {
		switch covered[n] {
		case 0:
			problems = append(problems, fmt.Sprintf("T%d is not covered: give it a fix task, an unfinished one, or a reason why not", n))
		case 1:
		default:
			problems = append(problems, fmt.Sprintf("T%d is covered more than once", n))
		}
	}
	// RQ-34: a stopped test gets no fix, also when it came in another way.
	for _, f := range rep.Fixes {
		for _, n := range f.Tests {
			if held, err := testHeld(tx, ids[n]); err != nil {
				return nil, err
			} else if held != "" && mine[n] {
				problems = append(problems, fmt.Sprintf("T%d gets no more fix tasks until it passes or the human allows more: %s", n, held))
			}
		}
	}
	if len(problems) > 0 {
		return problems, nil
	}
	for _, f := range rep.Fixes {
		title := f.Title
		if title == "" {
			title = TitleFrom(f.Brief)
		}
		id, err := insertTask(tx, Task{Kind: KindFix, ProjectID: task.ProjectID, Priority: f.Priority, Title: title, Brief: f.Brief, Criteria: f.Criteria}, TaskReady, who, now)
		if err != nil {
			return nil, err
		}
		for _, n := range f.Tests {
			if _, err := tx.Exec(`INSERT INTO task_tests(task_id, test_id, at) VALUES (?, ?, ?)`, id, ids[n], now); err != nil {
				return nil, err
			}
		}
		for _, c := range f.Capabilities {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO task_capabilities(task_id, capability) VALUES (?, ?)`, id, c); err != nil {
				return nil, err
			}
		}
	}
	for _, a := range rep.AddTo {
		for _, n := range a.Tests {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO task_tests(task_id, test_id, at) VALUES (?, ?, ?)`, a.Task, ids[n], now); err != nil {
				return nil, err
			}
		}
	}
	for _, nf := range rep.NotFixed {
		if _, err := tx.Exec(`INSERT INTO triage_reasons(run_id, test_id, reason, at) VALUES (?, ?, ?, ?)`, runID, ids[nf.Test], nf.Reason, now); err != nil {
			return nil, err
		}
	}
	return nil, setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("run %d triaged %d tests", runID, len(nums)), now)
}

// FixContext is the extra content of a fix claim (TQ-34, TQ-60).
type FixContext struct {
	Tests        []FailedTest
	Requirements []Requirement // the approved versions of the tests' requirements
	Comments     []Comment
	Capabilities []string
	TestCommand  string
	Instruction  string
}

func (s *Store) fixContext(task Task) (*FixContext, error) {
	fc := &FixContext{Instruction: TestScope}
	var err error
	if fc.Tests, err = failedTests(s.db, task.ID); err != nil {
		return nil, err
	}
	reqs, err := s.Requirements(task.ProjectID)
	if err != nil {
		return nil, err
	}
	want := map[int64]bool{}
	for _, f := range fc.Tests {
		want[f.RequirementNumber] = true
	}
	for _, r := range reqs {
		if want[r.Number] && r.Approved != nil {
			fc.Requirements = append(fc.Requirements, r)
		}
	}
	if fc.Comments, err = s.Comments(task.ID); err != nil {
		return nil, err
	}
	detail, err := s.TaskDetail(task.ID)
	if err != nil {
		return nil, err
	}
	fc.Capabilities = detail.Capabilities
	p, err := s.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	fc.TestCommand = p.TestCommand
	return fc, nil
}

// checkChangedTests trims a fix report's changed tests and lists what is
// wrong with them (WK-56).
func checkChangedTests(rep *Report) []string {
	var p []string
	for i := range rep.ChangedTests {
		c := &rep.ChangedTests[i]
		c.Reason = strings.TrimSpace(c.Reason)
		if c.Reason == "" {
			p = append(p, fmt.Sprintf("changed test T%d: say how it disagrees with its requirement", c.Test))
		}
	}
	return p
}

// acceptFix applies a fix task's done or skip report (TQ-15, TQ-49,
// TQ-50, RQ-30, WK-56).
func acceptFix(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) ([]string, error) {
	comments, answers, problems, err := checkCommentAnswers(tx, task, rep)
	if err != nil || len(problems) > 0 {
		return problems, err
	}
	for _, c := range rep.ChangedTests {
		var ok bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM tests WHERE project_id = ? AND number = ?)`, task.ProjectID, c.Test).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			problems = append(problems, fmt.Sprintf("changed test T%d is not a test of this project", c.Test))
		}
	}
	if len(problems) > 0 {
		return problems, nil
	}
	if err := applyWorkReport(tx, task, runID, rep, comments, answers, who, now); err != nil {
		return nil, err
	}
	for _, c := range rep.ChangedTests {
		if _, err := tx.Exec(`INSERT INTO fix_test_changes(run_id, test_number, reason) VALUES (?, ?, ?)`, runID, c.Test, c.Reason); err != nil {
			return nil, err
		}
	}
	to, note := TaskDone, fmt.Sprintf("run %d fixed it as %s", runID, rep.Commit)
	if rep.SkipReason != "" {
		to, note = TaskSkipped, fmt.Sprintf("run %d skipped it: %s", runID, rep.SkipReason)
	}
	return nil, setTaskState(tx, task.ID, TaskRunning, to, who, note, now)
}

// AllowFixes is the human allowing more fix tasks for a test (RQ-31,
// RQ-34). It clears both the stop after three fixes and a reason why not.
func (s *Store) AllowFixes(projectID, testNumber int64, who string) error {
	return s.write(func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRow(`SELECT id FROM tests WHERE project_id = ? AND number = ?`, projectID, testNumber).Scan(&id)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		held, err := testHeld(tx, id)
		if err != nil {
			return err
		}
		if held == "" {
			return conflict(fmt.Sprintf("T%d is not held: it can get fix tasks already", testNumber))
		}
		_, err = tx.Exec(`INSERT INTO fix_allowances(test_id, at, who) VALUES (?, ?, ?)`, id, ts(s.Now()), who)
		return err
	})
}

// HeldTest is a failed test that gets no fix tasks until the human allows
// more or it passes (RQ-19, RQ-33, RQ-34).
type HeldTest struct {
	ProjectID   int64
	ProjectName string
	Number      int64
	Requirement int64
	Why         string
	Fixes       int // RQ-34's count
}

// HeldTests lists a project's held tests that still fail, by number.
func (s *Store) HeldTests(projectID int64) ([]HeldTest, error) {
	p, err := s.Project(projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT t.id, t.number, r.number FROM tests t JOIN requirements r ON r.id = t.requirement_id
		WHERE t.project_id = ? AND EXISTS (SELECT 1 FROM test_results x WHERE x.test_id = t.id AND x.run_id IS NOT NULL)
		ORDER BY t.number`, projectID)
	if err != nil {
		return nil, err
	}
	type cand struct{ id, number, req int64 }
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.number, &c.req); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []HeldTest
	for _, c := range cands {
		var last string
		if err := s.db.QueryRow(`SELECT result FROM test_results WHERE test_id = ? AND run_id IS NOT NULL ORDER BY at DESC, id DESC LIMIT 1`, c.id).Scan(&last); err != nil {
			return nil, err
		}
		if last == ResultPass {
			continue
		}
		why, err := testHeld(s.db, c.id)
		if err != nil {
			return nil, err
		}
		if why == "" {
			continue
		}
		n, _, err := fixCount(s.db, c.id)
		if err != nil {
			return nil, err
		}
		out = append(out, HeldTest{ProjectID: p.ID, ProjectName: p.Name, Number: c.number, Requirement: c.req, Why: why, Fixes: n})
	}
	return out, nil
}

// HeldTestsNeedingYou lists held tests across all projects (RQ-19).
func (s *Store) HeldTestsNeedingYou() ([]HeldTest, error) {
	projects, err := s.Projects()
	if err != nil {
		return nil, err
	}
	var out []HeldTest
	for _, p := range projects {
		h, err := s.HeldTests(p.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, h...)
	}
	return out, nil
}

// FixCount returns RQ-34's count for a test and whether it is stopped.
func (s *Store) FixCount(projectID, testNumber int64) (int, bool, error) {
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM tests WHERE project_id = ? AND number = ?`, projectID, testNumber).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return 0, false, ErrNotFound
		}
		return 0, false, err
	}
	return fixCount(s.db, id)
}

// BugfixQueue returns a project's unfinished fix tasks with their tests,
// highest priority first (RQ-37).
func (s *Store) BugfixQueue(projectID int64) ([]FixSummary, error) {
	q, err := fixSummaries(s.db, `project_id = ? AND state IN `+openFixStates, projectID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(q, func(i, j int) bool { return q[i].State == TaskRunning && q[j].State != TaskRunning })
	return q, nil
}

// TaskTests returns the test numbers a triage or fix task covers.
func (s *Store) TaskTests(taskID int64) ([]int64, error) { return taskTestNumbers(s.db, taskID) }

// FixTestChange is a test a fix run changed, and why (WK-56).
type FixTestChange struct {
	RunID  int64
	Test   int64
	Reason string
}

// FixTestChanges returns the tests a task's runs changed.
func (s *Store) FixTestChanges(taskID int64) ([]FixTestChange, error) {
	rows, err := s.db.Query(`SELECT c.run_id, c.test_number, c.reason FROM fix_test_changes c JOIN runs r ON r.id = c.run_id
		WHERE r.task_id = ? ORDER BY c.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FixTestChange
	for rows.Next() {
		var c FixTestChange
		if err := rows.Scan(&c.RunID, &c.Test, &c.Reason); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
