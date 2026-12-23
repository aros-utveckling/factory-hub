package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// schemaVersion is the newest migration's number.
const schemaVersion = 13

// testdata/hub-0.1.0.sql is a dump of a database made by the released
// 0.1.0 store code: project "game", R1 approved, R2 a draft, worker
// "laptop" with an open session, one human message and an active lease
// (run 1, ending 10:25:16Z).
const token010 = "fh_6vEKmjjrDCJXEZuzDH5TnsL5jWZMgCodgk3227D0gHU"

// load010 writes the 0.1.0 database into a new data folder.
func load010(t *testing.T) string {
	t.Helper()
	dump, err := os.ReadFile("testdata/hub-0.1.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(dump)); err != nil {
		t.Fatalf("load dump: %v", err)
	}
	return dir
}

var tables010 = []string{"users", "settings", "projects", "requirements", "requirement_versions", "tests", "test_versions",
	"requirement_events", "workers", "capabilities", "worker_capabilities", "worker_projects", "writing_sessions",
	"tasks", "runs", "task_events", "messages"}

func countRows(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, tb := range tables010 {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tb, err)
		}
		out[tb] = n
	}
	return out
}

// A24: a database made by the released version keeps every row after the
// upgrade, and its active lease, session and requirements still work.
func TestA24UpgradeFrom010(t *testing.T) {
	dir := load010(t)
	raw, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	before := countRows(t, raw)
	raw.Close()

	clk := clock.NewFake(time.Date(2026, 12, 18, 10, 12, 0, 0, time.UTC))
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatalf("open (upgrade): %v", err)
	}
	defer s.Close()
	if err := s.ResumeLeases(); err != nil {
		t.Fatal(err)
	}
	after := countRows(t, s.DB())
	for tb, n := range before {
		if after[tb] != n {
			t.Errorf("%s: %d rows before, %d after", tb, n, after[tb])
		}
	}
	var version int
	s.DB().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version)
	if version != schemaVersion {
		t.Errorf("schema version %d, want %d", version, schemaVersion)
	}
	ws, err := s.Workers()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.UsageWeek != nil || w.Usage5h != nil || w.UsageReadAt != "" {
			t.Errorf("worker %s has usage after upgrade: %+v", w.Name, w)
		}
	}

	reqs, err := s.Requirements(1)
	if err != nil || len(reqs) != 2 {
		t.Fatalf("requirements: %v %d", err, len(reqs))
	}
	if reqs[0].Approved == nil || reqs[0].Progress != ProgressUncovered || reqs[1].Draft == nil {
		t.Errorf("requirements changed: %+v", reqs)
	}
	p, err := s.Project(1)
	if err != nil || p.Name != "game" || p.BreakdownChecklist != "" {
		t.Errorf("project: %+v %v", p, err)
	}

	// The active lease is still held: renew, claim again, report.
	if _, err := s.Renew(1, 1); err != nil {
		t.Fatalf("renew the 0.1.0 lease: %v", err)
	}
	c, err := s.Claim(1, token010, ClaimRequest{})
	if err != nil || c == nil || c.Run.ID != 1 || c.Write == nil || len(c.Write.Messages) != 1 {
		t.Fatalf("claim after upgrade: %+v %v", c, err)
	}
	if _, err := s.SubmitReport(1, 1, Report{Outcome: OutcomeSuccess, Summary: "ok", Reply: "Done."}); err != nil {
		t.Fatalf("report after upgrade: %v", err)
	}
	if w, err := s.Worker(1); err != nil || w.PaceAhead != nil || w.CapWeek != nil || w.Cap5h != nil || w.Limits() != (WorkerLimits{25, 90, 90}) {
		t.Errorf("worker limits after upgrade: %+v %v", w, err)
	}
	if ss, err := s.Session(1); err != nil || ss.ClosedAt != "" {
		t.Errorf("session: %+v %v", ss, err)
	}
}

// testdata/hub-0.2.0.sql is a dump of a database made by the released
// 0.2.0 store code: project "snake" with R1 approved, epic E1 active with
// build tasks 4 (ready) and 5 (waiting on 4), worker "laptop" in an open
// session, and an active lease on write task 6 (run 4, ending 12:15Z).
const token020 = "fh_X0qpOe9TXKzffPw-bgBWb_7mDSUH2qCTtuFoeCV3dWM"

var tables020 = append(append([]string{}, tables010...), "epics", "epic_requirements", "epic_dependencies", "epic_events",
	"task_dependencies", "task_capabilities", "plan_requirements", "run_versions", "plan_reasons", "breakdowns",
	"breakdown_drafts", "draft_dependencies", "draft_capabilities", "findings", "finding_answers", "finding_verdicts")

func loadDump(t *testing.T, name string) string {
	t.Helper()
	dump, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(dump)); err != nil {
		t.Fatalf("load dump: %v", err)
	}
	return dir
}

// A24: a 0.2.0 database with an active epic, ready build tasks and an
// active lease keeps every row after the upgrade to 0.3.0, the lease still
// works, and the build tasks keep their state.
func TestA24UpgradeFrom020(t *testing.T) {
	dir := loadDump(t, "hub-0.2.0.sql")
	raw, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, tb := range tables020 {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tb, err)
		}
		before[tb] = n
	}
	raw.Close()

	clk := clock.NewFake(time.Date(2026, 12, 18, 12, 5, 0, 0, time.UTC))
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatalf("open (upgrade): %v", err)
	}
	defer s.Close()
	if err := s.ResumeLeases(); err != nil {
		t.Fatal(err)
	}
	for tb, n := range before {
		var after int
		s.DB().QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&after)
		if after != n {
			t.Errorf("%s: %d rows before, %d after", tb, n, after)
		}
	}
	var version int
	s.DB().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version)
	if version != schemaVersion {
		t.Errorf("schema version %d, want %d", version, schemaVersion)
	}
	e, err := s.Epic(1)
	if err != nil || e.State != EpicActive || e.Total != 2 {
		t.Fatalf("epic: %+v %v", e, err)
	}
	for id, want := range map[int64]string{4: TaskReady, 5: TaskWaiting} {
		if task, err := s.Task(id); err != nil || task.State != want || task.Kind != KindBuild {
			t.Errorf("task %d: %+v %v, want %s", id, task, err, want)
		}
	}
	p, err := s.Project(1)
	if err != nil || p.TestCommand != "" {
		t.Errorf("project: %+v %v", p, err)
	}

	// The active lease is still held: renew, claim again, report.
	if _, err := s.Renew(1, 4); err != nil {
		t.Fatalf("renew the 0.2.0 lease: %v", err)
	}
	c, err := s.Claim(1, token020, ClaimRequest{Kinds: []string{KindWrite, KindPlan, KindSplit, KindCheck}})
	if err != nil || c == nil || c.Run.ID != 4 || c.Write == nil {
		t.Fatalf("claim after upgrade: %+v %v", c, err)
	}
	if _, err := s.SubmitReport(1, 4, Report{Outcome: OutcomeSuccess, Summary: "ok", Reply: "Done."}); err != nil {
		t.Fatalf("report after upgrade: %v", err)
	}
	if err := s.CloseSession(1, "user:1"); err != nil {
		t.Fatal(err)
	}
	// A 0.2.0 worker never asks for build, so it never gets one.
	if c, err := s.Claim(1, token020, ClaimRequest{Kinds: []string{KindWrite, KindPlan, KindSplit, KindCheck}}); err != nil || c != nil {
		t.Fatalf("a 0.2.0 claim got %+v %v, want no task", c, err)
	}
	// A 0.3.0 worker gets the ready build task, made by 0.2.0.
	c, err = s.Claim(1, token020, ClaimRequest{Kinds: []string{KindWrite, KindPlan, KindSplit, KindCheck, KindBuild}})
	if err != nil || c == nil || c.Task.ID != 4 || c.Build == nil || c.Build.Approach != "One page, plain scripts." {
		t.Fatalf("build claim after upgrade: %+v %v", c, err)
	}
}

// testdata/hub-0.3.0.sql is a dump of a database made by the released
// 0.3.0 store code: project "snake" with R1 (an automatic and a human
// test) and R2 approved; epic E1 in review after two breakdown rounds,
// with build tasks 7 (done, a comment with its answer) and 8 (done, with
// how to try it); epic E2 approved, its split task 3 waiting on E1; worker
// "laptop" in an open session with an active lease on write task 9 (run
// 8, ending 12:33Z).
const token030 = "fh_YcVdpLvIc9XyYVUk3rVYQb2cMGnxmFJbNVuc9M8BYj8"

var tables030 = append(append([]string{}, tables020...), "test_command_events", "task_comments", "comment_answers", "task_changes")

// A24: a 0.3.0 database with an epic in review, finished tasks and
// comments keeps every row after the upgrade. Old epics get a title from
// their goal, cut at a word, and keep their branch names. The active
// lease still works.
func TestA24UpgradeFrom030(t *testing.T) {
	dir := loadDump(t, "hub-0.3.0.sql")
	raw, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, tb := range tables030 {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tb, err)
		}
		before[tb] = n
	}
	raw.Close()

	clk := clock.NewFake(time.Date(2026, 12, 18, 12, 31, 0, 0, time.UTC))
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatalf("open (upgrade): %v", err)
	}
	defer s.Close()
	if err := s.ResumeLeases(); err != nil {
		t.Fatal(err)
	}
	for tb, n := range before {
		var after int
		s.DB().QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&after)
		if after != n {
			t.Errorf("%s: %d rows before, %d after", tb, n, after)
		}
	}
	var version int
	s.DB().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version)
	if version != schemaVersion {
		t.Errorf("schema version %d, want %d", version, schemaVersion)
	}
	for id, want := range map[int64][2]string{
		1: {"A snake that moves on the board.", "epic/1-a-snake-that-moves-on-the-boar"},
		2: {"Eating food grows the snake and adds a point to the score", "epic/2-eating-food-grows-the-snake-an"},
	} {
		var title, branch string
		var cycle int
		if err := s.DB().QueryRow(`SELECT title, branch, cycle FROM epics WHERE id = ?`, id).Scan(&title, &branch, &cycle); err != nil {
			t.Fatal(err)
		}
		if title != want[0] || branch != want[1] || cycle != 1 {
			t.Errorf("epic %d: title %q, branch %q, cycle %d; want %q, %q, 1", id, title, branch, cycle, want[0], want[1])
		}
	}
	var cycles int
	s.DB().QueryRow(`SELECT COUNT(*) FROM tasks WHERE cycle <> 1`).Scan(&cycles)
	if cycles != 0 {
		t.Errorf("%d tasks are not in cycle 1", cycles)
	}
	e, err := s.Epic(1)
	if err != nil || e.State != EpicReview || e.Total != 2 || e.Finished != 2 {
		t.Fatalf("epic 1: %+v %v", e, err)
	}
	if cs, err := s.Comments(7); err != nil || len(cs) != 1 || cs[0].Answer == nil {
		t.Errorf("comments on task 7: %+v %v", cs, err)
	}
	if task, err := s.Task(3); err != nil || task.State != TaskWaiting {
		t.Errorf("E2's split task: %+v %v", task, err)
	}

	// The active lease is still held: renew, claim again, report.
	if _, err := s.Renew(1, 8); err != nil {
		t.Fatalf("renew the 0.3.0 lease: %v", err)
	}
	old := ClaimRequest{Kinds: []string{KindWrite, KindPlan, KindSplit, KindCheck, KindBuild}}
	c, err := s.Claim(1, token030, old)
	if err != nil || c == nil || c.Run.ID != 8 || c.Write == nil {
		t.Fatalf("claim after upgrade: %+v %v", c, err)
	}
	if _, err := s.SubmitReport(1, 8, Report{Outcome: OutcomeSuccess, Summary: "ok", Reply: "Done."}); err != nil {
		t.Fatalf("report after upgrade: %v", err)
	}

	// The epic in review can be accepted; the running worker, which never
	// lists merge, does not get the merge task, a 0.4.0 worker does.
	_, last, err := reviewRun(s.db, 1)
	if err != nil || last == "" {
		t.Fatalf("last commit of E1: %q %v", last, err)
	}
	if err := s.AcceptEpic(1, last, "user:1"); err != nil {
		t.Fatalf("accept E1: %v", err)
	}
	if err := s.CloseSession(1, "user:1"); err != nil { // a worker in a session gets only write tasks
		t.Fatal(err)
	}
	if c, err := s.Claim(1, token030, old); err != nil || c != nil {
		t.Fatalf("a 0.3.0 claim got %+v %v", c, err)
	}
	c, err = s.Claim(1, token030, ClaimRequest{Kinds: append(old.Kinds, KindMerge)})
	if err != nil || c == nil || c.Task.Kind != KindMerge || c.Merge.Commit != last {
		t.Fatalf("a 0.4.0 claim: %+v %v", c, err)
	}
}

// TitleFrom gives the same title as migration 0004 does for old epics.
func TestA24TitleFromMatchesMigration(t *testing.T) {
	goals := []string{"Short goal.", "A snake that moves on the board.\nArrow keys steer it.",
		"Eating food grows the snake and adds a point to the score shown above the board",
		strings.Repeat("x", 70), "  Spaces around  ", "Ends with a comma right at the cut, then goes on for a while longer",
		"Åäö " + strings.Repeat("ü", 58) + " end", strings.Repeat("ab ", 30)}
	sqlText, err := schemaFS.ReadFile("schema/0004_merge.sql")
	if err != nil {
		t.Fatal(err)
	}
	stmt := string(sqlText)
	i := strings.Index(stmt, "UPDATE epics SET title")
	stmt = stmt[i : i+strings.Index(stmt[i:], "FROM line);")+len("FROM line)")]
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE epics (id INTEGER PRIMARY KEY, goal TEXT, title TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	for _, g := range goals {
		db.Exec(`INSERT INTO epics(goal) VALUES (?)`, g)
	}
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
	for i, g := range goals {
		var got string
		db.QueryRow(`SELECT title FROM epics WHERE id = ?`, i+1).Scan(&got)
		if want := TitleFrom(g); got != want || utf8.RuneCountInString(got) > MaxTitle {
			t.Errorf("goal %q: migration %q, TitleFrom %q", g, got, want)
		}
	}
}

// testdata/hub-0.4.0.sql is a dump of a database made by the released
// 0.4.0 store code: project "p" with test command "npm test"; R1 (T1,
// automatic) built by epic E1, which is merged and done; R2 (T2, human)
// in a running plan task; R3 (T3, automatic) built by E2, which is in
// review. Worker "W" holds an active lease on that plan task (run 14,
// ending 09:15Z on 2026-12-01).
const token040 = "fh_ewTLexopXpYJDedFU5yGfMbVCnmsIcdcV3kWvD3vNP8"

var tables040 = append(append([]string{}, tables030...), "merge_conflicts", "test_results")

// A24: a 0.4.0 database keeps every row after the upgrade to 0.5.0. Its
// lease still works, a 0.4.0 worker goes on, and test runs work at once.
func TestA24UpgradeFrom040(t *testing.T) {
	dir := loadDump(t, "hub-0.4.0.sql")
	raw, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, tb := range tables040 {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tb, err)
		}
		before[tb] = n
	}
	raw.Close()

	clk := clock.NewFake(time.Date(2026, 12, 1, 9, 10, 0, 0, time.UTC))
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatalf("open (upgrade): %v", err)
	}
	defer s.Close()
	if err := s.ResumeLeases(); err != nil {
		t.Fatal(err)
	}
	for tb, n := range before {
		var after int
		s.DB().QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&after)
		if after != n {
			t.Errorf("%s: %d rows before, %d after", tb, n, after)
		}
	}
	var version int
	s.DB().QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version)
	if version != schemaVersion {
		t.Errorf("schema version %d, want %d", version, schemaVersion)
	}
	if w, err := s.TestWorker(1); err != nil || w != 0 {
		t.Errorf("test worker after upgrade: %d %v", w, err)
	}
	if at, err := s.TestTime(); err != nil || at != "03:00" {
		t.Errorf("test time: %q %v", at, err)
	}

	// The 0.4.0 worker's lease still works, and its claims get no new kind.
	old := ClaimRequest{Kinds: []string{KindWrite, KindPlan, KindSplit, KindCheck, KindBuild, KindMerge}}
	if _, err := s.Renew(1, 14); err != nil {
		t.Fatalf("renew the 0.4.0 lease: %v", err)
	}
	c, err := s.Claim(1, token040, old)
	if err != nil || c == nil || c.Run.ID != 14 || c.Plan == nil {
		t.Fatalf("claim after upgrade: %+v %v", c, err)
	}

	// A test run can start once a test worker is chosen.
	if _, err := s.StartTestRun(1, "user:1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a test run without a test worker: %v", err)
	}
	if err := s.SetTestWorker(1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTestRun(1, "user:1"); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Claim(1, token040, old); err != nil || c == nil || c.Run.ID != 14 {
		t.Fatalf("a 0.4.0 claim after a test run started: %+v %v", c, err)
	}
	tc, err := s.Claim(1, token040, ClaimRequest{Kinds: []string{KindTest}})
	if err != nil || tc == nil || tc.Task.Kind != KindTest || tc.Test.Command != "npm test" || len(tc.Test.Tests) != 2 {
		t.Fatalf("test claim: %+v %v", tc, err)
	}
	if _, err := s.SubmitReport(1, tc.Run.ID, Report{Outcome: OutcomeSuccess, Summary: "ran", Commit: "ffff0002",
		Results: []ResultInput{{Test: 1, Result: ResultPass}, {Test: 3, Result: ResultFail, Log: "no food"}}}); err != nil {
		t.Fatalf("test report: %v", err)
	}
	reqs, err := s.Requirements(1)
	if err != nil || reqs[0].Progress != ProgressVerified || reqs[2].Progress != ProgressInWork {
		t.Fatalf("after the run: %v %v", reqs, err)
	}
}
