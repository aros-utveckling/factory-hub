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
	if version != 2 {
		t.Errorf("schema version %d, want 2", version)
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
