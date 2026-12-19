package store

import (
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

// dailySetup is a store with one project that can get test runs.
func dailySetup(t *testing.T, start time.Time) (*Store, *clock.Fake, int64) {
	t.Helper()
	clk := clock.NewFake(start)
	s, err := Open(t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	pid, err := s.CreateProject(Project{Name: "p", RepoURL: "git@x:p", BaseBranch: "main", TestApproach: "unit"})
	if err != nil {
		t.Fatal(err)
	}
	wid, _, err := s.CreateWorker("W")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerAccess(wid, nil, []int64{pid}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTestCommand(pid, "make test", "user:1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTestWorker(pid, wid); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTestTime("02:30"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CreateDailyTests(); err != nil || n != 0 {
		t.Fatalf("first check: %d %v", n, err)
	}
	return s, clk, pid
}

func openTestTasks(t *testing.T, s *Store, pid int64) int {
	t.Helper()
	var n int
	s.DB().QueryRow(`SELECT COUNT(*) FROM tasks WHERE project_id = ? AND kind = 'test'`, pid).Scan(&n)
	return n
}

// RQ-12 on the days the clocks change in Stockholm: at 02:30, a time that
// does not exist in spring runs at the jump to 03:00; a time that comes
// twice in autumn runs once.
func TestRQ12_DailyRunOnClockChanges(t *testing.T) {
	s, clk, pid := dailySetup(t, time.Date(2027, 3, 27, 12, 0, 0, 0, time.UTC))
	clk.Advance(time.Date(2027, 3, 28, 0, 59, 0, 0, time.UTC).Sub(clk.Now())) // 01:59 CET
	s.CreateDailyTests()
	if n := openTestTasks(t, s, pid); n != 0 {
		t.Fatalf("spring, before the jump: %d tasks", n)
	}
	clk.Advance(time.Minute) // 03:00 CEST
	s.CreateDailyTests()
	if n := openTestTasks(t, s, pid); n != 1 {
		t.Fatalf("spring, at the jump: %d tasks, want 1", n)
	}

	s, clk, pid = dailySetup(t, time.Date(2027, 10, 30, 12, 0, 0, 0, time.UTC))
	clk.Advance(time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC).Sub(clk.Now())) // 02:30 CEST
	s.CreateDailyTests()
	if _, err := s.DB().Exec(`UPDATE tasks SET state = 'done' WHERE kind = 'test'`); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour) // 02:30 CET, the second time
	s.CreateDailyTests()
	if n := openTestTasks(t, s, pid); n != 1 {
		t.Fatalf("autumn: %d tasks, want 1", n)
	}
	clk.Advance(24 * time.Hour)
	s.CreateDailyTests()
	if n := openTestTasks(t, s, pid); n != 2 {
		t.Fatalf("the day after: %d tasks, want 2", n)
	}
}
