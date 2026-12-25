package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TestContext is the extra content of a test claim (RQ-13): the test
// command and the numbers of all automatic tests in the approved versions
// given to the run.
type TestContext struct {
	Command string
	Tests   []int64
}

// ResultInput is one test's result in a test report (RQ-14).
type ResultInput struct {
	Test   int64  `json:"test"`
	Result string `json:"result"`
	Log    string `json:"log,omitempty"`
}

// MaxResultLog is the longest log the hub keeps for one result. The
// worker cuts logs to fit.
const MaxResultLog = 64 << 10

const settingTestTime = "test_time"

// DefaultTestTime is when the daily test runs start until the human sets
// another time (RQ-12).
const DefaultTestTime = "03:00"

// TestTime returns the time of day of the daily test runs, for all
// projects, in the human's time zone (RQ-12, TQ-65).
func (s *Store) TestTime() (string, error) {
	v, ok, err := s.GetSetting(settingTestTime)
	if err != nil || !ok {
		return DefaultTestTime, err
	}
	if _, _, ok := parseClock(v); !ok {
		return DefaultTestTime, nil
	}
	return v, nil
}

// SetTestTime sets the time of day of the daily test runs, as HH:MM.
func (s *Store) SetTestTime(v string) error {
	v = strings.TrimSpace(v)
	h, m, ok := parseClock(v)
	if !ok {
		return &ValidationError{Problems: []string{fmt.Sprintf("test time %q is not a time like 03:00", v)}}
	}
	return s.SetSetting(settingTestTime, fmt.Sprintf("%02d:%02d", h, m))
}

func parseClock(v string) (int, int, bool) {
	hs, ms, ok := strings.Cut(v, ":")
	if !ok {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(hs)
	m, err2 := strconv.Atoi(ms)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 || len(ms) != 2 {
		return 0, 0, false
	}
	return h, m, true
}

// TestWorker returns a project's test worker's ID, or 0 (RQ-13).
func (s *Store) TestWorker(projectID int64) (int64, error) {
	var id sql.NullInt64
	err := s.db.QueryRow(`SELECT test_worker_id FROM projects WHERE id = ?`, projectID).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, ErrNotFound
	}
	return id.Int64, err
}

// SetTestWorker chooses a project's test worker (RQ-13). It must be one of
// the project's workers. 0 means none.
func (s *Store) SetTestWorker(projectID, workerID int64) error {
	return s.write(func(tx *sql.Tx) error {
		var w any
		if workerID != 0 {
			var linked bool
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM worker_projects WHERE worker_id = ? AND project_id = ?)`, workerID, projectID).Scan(&linked); err != nil {
				return err
			}
			if !linked {
				return &ValidationError{Problems: []string{"the test worker must be one of the project's workers"}}
			}
			w = workerID
		}
		res, err := tx.Exec(`UPDATE projects SET test_worker_id = ? WHERE id = ?`, w, projectID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// whyNoTestTask says why a project can't get a test task now, or "" if it
// can (RQ-12).
func whyNoTestTask(tx *sql.Tx, projectID int64) (string, error) {
	var command string
	var worker sql.NullInt64
	var open bool
	err := tx.QueryRow(`SELECT test_command, test_worker_id,
		EXISTS (SELECT 1 FROM tasks WHERE project_id = projects.id AND kind = 'test' AND state NOT IN ('done', 'cancelled'))
		FROM projects WHERE id = ?`, projectID).Scan(&command, &worker, &open)
	switch {
	case err == sql.ErrNoRows:
		return "", ErrNotFound
	case err != nil:
		return "", err
	case command == "":
		return "the project has no test command", nil
	case !worker.Valid:
		return "the project has no test worker", nil
	case open:
		return "the project already has a test run that is not done or cancelled", nil
	}
	return "", nil
}

// createTestTask adds a ready test task, or says why it can't (RQ-12).
func createTestTask(tx *sql.Tx, projectID int64, who, now string) (int64, string, error) {
	why, err := whyNoTestTask(tx, projectID)
	if err != nil || why != "" {
		return 0, why, err
	}
	id, err := insertTask(tx, Task{Kind: KindTest, ProjectID: projectID, Priority: 3}, TaskReady, who, now)
	return id, "", err
}

// StartTestRun is the human starting a project's test run (RQ-12).
func (s *Store) StartTestRun(projectID int64, who string) (int64, error) {
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		var why string
		var err error
		id, why, err = createTestTask(tx, projectID, who, ts(s.Now()))
		if err != nil {
			return err
		}
		if why != "" {
			return conflict(why)
		}
		return nil
	})
	return id, err
}

// CreateDailyTests decides today's daily run for every project once the
// set time has passed in the human's time zone (RQ-12). Each project and
// local date is decided once: a task is created, or the day is skipped
// with the reason. So a hub that was down at the set time catches up when
// it starts (but a project's very first check only marks the day), a repeated hour in autumn gives one run, and a time that does
// not exist in spring runs at the first check after it.
func (s *Store) CreateDailyTests() (int, error) {
	loc, err := s.TimeZone()
	if err != nil {
		return 0, err
	}
	at, err := s.TestTime()
	if err != nil {
		return 0, err
	}
	// The local wall clock decides: in spring a time that is skipped is
	// due right at the jump; in autumn a repeated time is due the first
	// time, and the day is decided then.
	h, m, _ := parseClock(at)
	now := s.Now().In(loc)
	if now.Hour()*60+now.Minute() < h*60+m {
		return 0, nil
	}
	day := now.Format("2006-01-02")
	created := 0
	err = s.write(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM projects WHERE id NOT IN (SELECT project_id FROM test_days WHERE day = ?) ORDER BY id`, day)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		stamp := ts(s.Now())
		for _, pid := range ids {
			// A project's first check, after an upgrade or when it is new,
			// only marks the day: its runs start at the next set time.
			var seen bool
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM test_days WHERE project_id = ?)`, pid).Scan(&seen); err != nil {
				return err
			}
			var id int64
			why := "the first daily run starts at the next set time"
			if seen {
				if id, why, err = createTestTask(tx, pid, ServerActor, stamp); err != nil {
					return err
				}
			}
			var task any
			if id != 0 {
				task = id
				created++
			}
			if _, err := tx.Exec(`INSERT INTO test_days(project_id, day, task_id, note, at) VALUES (?, ?, ?, ?, ?)`, pid, day, task, why, stamp); err != nil {
				return err
			}
		}
		return nil
	})
	return created, err
}

// nextTestFor picks the oldest ready test task of a project whose test
// worker this is, or 0 (RQ-13).
func nextTestFor(tx *sql.Tx, workerID int64, now string) (int64, error) {
	var id int64
	// A test task given back with a time to try again waits until then
	// (TQ-61); other projects' test tasks go first meanwhile.
	err := tx.QueryRow(`SELECT t.id FROM tasks t JOIN projects p ON p.id = t.project_id
		WHERE t.kind = 'test' AND t.state = 'ready' AND p.test_worker_id = ?
		AND p.id IN (SELECT project_id FROM worker_projects WHERE worker_id = ?)
		AND COALESCE((SELECT r.available_at FROM runs r WHERE r.task_id = t.id ORDER BY r.id DESC LIMIT 1), '') <= ?
		ORDER BY t.created_at, t.id LIMIT 1`, workerID, workerID, now).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// runTest is an automatic test a test run was given.
type runTest struct {
	ID      int64
	Number  int64
	Version int64
}

// runTests lists the automatic tests of the approved versions a test run
// was given at its claim, by number.
func runTests(q querier, runID int64) ([]runTest, error) {
	rows, err := q.Query(`SELECT t.id, t.number, rv.version_id FROM run_versions rv
		JOIN test_versions tv ON tv.version_id = rv.version_id JOIN tests t ON t.id = tv.test_id
		WHERE rv.run_id = ? AND tv.automatic = 1 ORDER BY t.number`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runTest
	for rows.Next() {
		var t runTest
		if err := rows.Scan(&t.ID, &t.Number, &t.Version); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) testContext(task Task, runID int64) (*TestContext, error) {
	p, err := s.Project(task.ProjectID)
	if err != nil {
		return nil, err
	}
	tests, err := runTests(s.db, runID)
	if err != nil {
		return nil, err
	}
	tc := &TestContext{Command: p.TestCommand, Tests: []int64{}}
	for _, t := range tests {
		tc.Tests = append(tc.Tests, t.Number)
	}
	return tc, nil
}

// checkResultFields lists what is wrong with a test report's own fields.
func checkResultFields(rep *Report) []string {
	var p []string
	rep.Commit = strings.TrimSpace(rep.Commit)
	if rep.Commit == "" {
		p = append(p, "a successful test report needs the base branch commit it tested")
	}
	for i := range rep.Results {
		r := &rep.Results[i]
		r.Log = strings.TrimSpace(r.Log)
		switch {
		case r.Result != ResultPass && r.Result != ResultFail && r.Result != ResultBlocked:
			p = append(p, fmt.Sprintf("T%d: result must be pass, fail or blocked", r.Test))
		case r.Result != ResultPass && r.Log == "":
			p = append(p, fmt.Sprintf("T%d: a %s result needs a log", r.Test, r.Result))
		case len(r.Log) > MaxResultLog:
			p = append(p, fmt.Sprintf("T%d: the log is over %d bytes", r.Test, MaxResultLog))
		}
	}
	return p
}

// acceptTest keeps a test run's results (RQ-14, RQ-16). There must be one
// for each test the run was given, and no other.
func acceptTest(tx *sql.Tx, task Task, runID int64, rep *Report, who, now string) ([]string, error) {
	tests, err := runTests(tx, runID)
	if err != nil {
		return nil, err
	}
	given := map[int64]runTest{}
	for _, t := range tests {
		given[t.Number] = t
	}
	var problems []string
	seen := map[int64]bool{}
	for _, r := range rep.Results {
		switch {
		case seen[r.Test]:
			problems = append(problems, fmt.Sprintf("T%d has more than one result", r.Test))
		case given[r.Test].ID == 0:
			problems = append(problems, fmt.Sprintf("T%d is not one of the run's tests", r.Test))
		}
		seen[r.Test] = true
	}
	for _, t := range tests {
		if !seen[t.Number] {
			problems = append(problems, fmt.Sprintf("T%d has no result; a test that is missing or did not run is blocked", t.Number))
		}
	}
	if len(problems) > 0 {
		return problems, nil
	}
	for _, r := range rep.Results {
		t := given[r.Test]
		if _, err := tx.Exec(`INSERT INTO test_results(test_id, version_id, commit_sha, result, note, at, who, run_id, log)
			VALUES (?, ?, ?, ?, '', ?, ?, ?, ?)`, t.ID, t.Version, rep.Commit, r.Result, now, who, runID, r.Log); err != nil {
			return nil, err
		}
	}
	return nil, setTaskState(tx, task.ID, TaskRunning, TaskDone, who, fmt.Sprintf("run %d tested %s", runID, rep.Commit), now)
}

// TestRun is one finished test run, for the test page (RQ-37).
type TestRun struct {
	TaskID    int64
	RunID     int64
	At        string // when the report came
	Commit    string
	StartedAt string // when the run was claimed
	Pass      int
	Fail      int
	Blocked   int
	NoResults bool // no test got pass or fail
}

// TestRuns returns a project's finished test runs, newest first.
func (s *Store) TestRuns(projectID int64) ([]TestRun, error) {
	return testRuns(s.db, projectID)
}

func testRuns(q querier, projectID int64) ([]TestRun, error) {
	rows, err := q.Query(`SELECT t.id, r.id, r.ended_at, r.commit_sha, r.started_at,
		(SELECT COUNT(*) FROM test_results x WHERE x.run_id = r.id AND x.result = 'pass'),
		(SELECT COUNT(*) FROM test_results x WHERE x.run_id = r.id AND x.result = 'fail'),
		(SELECT COUNT(*) FROM test_results x WHERE x.run_id = r.id AND x.result = 'blocked')
		FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project_id = ? AND t.kind = 'test' AND r.outcome = 'success'
		ORDER BY r.ended_at DESC, r.id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TestRun
	for rows.Next() {
		var r TestRun
		if err := rows.Scan(&r.TaskID, &r.RunID, &r.At, &r.Commit, &r.StartedAt, &r.Pass, &r.Fail, &r.Blocked); err != nil {
			return nil, err
		}
		r.NoResults = r.Pass+r.Fail == 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunResult is one test's result in a test run.
type RunResult struct {
	Number int64
	Result string
	Log    string
}

// RunResults returns a test run's results by test number.
func (s *Store) RunResults(runID int64) ([]RunResult, error) {
	rows, err := s.db.Query(`SELECT t.number, r.result, r.log FROM test_results r JOIN tests t ON t.id = r.test_id
		WHERE r.run_id = ? ORDER BY t.number`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunResult
	for rows.Next() {
		var r RunResult
		if err := rows.Scan(&r.Number, &r.Result, &r.Log); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TestRunNeed is a project in "Needs you" because of its test runs
// (RQ-19): its latest run had no results, or a test run did not finish
// within 24 hours.
type TestRunNeed struct {
	ProjectID   int64
	ProjectName string
	TaskID      int64
	Why         string
}

// TestRunsNeedingYou lists them across all projects.
func (s *Store) TestRunsNeedingYou() ([]TestRunNeed, error) {
	projects, err := s.Projects()
	if err != nil {
		return nil, err
	}
	dayAgo := ts(s.Now().Add(-24 * time.Hour))
	var out []TestRunNeed
	for _, p := range projects {
		runs, err := s.TestRuns(p.ID)
		if err != nil {
			return nil, err
		}
		if len(runs) > 0 && runs[0].NoResults {
			out = append(out, TestRunNeed{ProjectID: p.ID, ProjectName: p.Name, TaskID: runs[0].TaskID,
				Why: "its latest test run had no results: no test passed or failed"})
		}
		var id int64
		err = s.db.QueryRow(`SELECT id FROM tasks WHERE project_id = ? AND kind = 'test' AND state NOT IN ('done', 'cancelled')
			AND created_at <= ? ORDER BY id LIMIT 1`, p.ID, dayAgo).Scan(&id)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if id != 0 {
			out = append(out, TestRunNeed{ProjectID: p.ID, ProjectName: p.Name, TaskID: id,
				Why: "its test run did not finish within 24 hours"})
		}
	}
	return out, nil
}
