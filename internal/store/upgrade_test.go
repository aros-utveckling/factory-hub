package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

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
	if version != 3 {
		t.Errorf("schema version %d, want 3", version)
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
	if version != 3 {
		t.Errorf("schema version %d, want 3", version)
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
