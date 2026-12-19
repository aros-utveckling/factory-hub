package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// fullKinds is what a 0.5.0 worker with a box asks for in its work loop.
var fullKinds = []string{"write", "plan", "split", "check", "build", "merge", "triage", "fix"}

// testKinds is what a worker's test loop asks for.
var testKinds = []string{"test"}

// testedSetup is a project with test command "npm test", W as its test
// worker, and one epic merged cleanly, so R1 (T1) is built.
func newTestedSetup(t *testing.T) planSetup {
	t.Helper()
	s := newPlanSetup(t, 0)
	if err := s.st.SetTestCommand(s.pid, "npm test", "user:1"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetTestWorker(s.pid, s.wid); err != nil {
		t.Fatal(err)
	}
	s.mergedEpic("Snake", false)
	return s
}

// mergedEpic builds, accepts and merges a new epic. withClaude says
// whether the merge needed Claude.
func (s planSetup) mergedEpic(goal string, withClaude bool) store.Epic {
	s.t.Helper()
	s.clk.Advance(time.Second)
	e, last := s.builtEpic(goal)
	s.accept(e, last)
	rep := merged("m" + itoa(e.ID))
	rep.WithClaude = &withClaude
	s.accepted(s.claimNew("merge"), rep)
	return s.epic(e.ID)
}

// claimTest claims with the test loop's kinds and wants a test task.
func (s planSetup) claimTest(wk *fakeworker.Worker) *fakeworker.Claim {
	s.t.Helper()
	c, r, err := wk.ClaimKinds(0, testKinds, "", "")
	if err != nil || c == nil || c.Kind != "test" {
		s.t.Fatalf("test claim: %+v %v %v", c, r, err)
	}
	return c
}

func (s planSetup) openTests() []store.Task {
	s.t.Helper()
	ts, err := s.st.Tasks(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Task
	for _, t := range ts {
		if t.Kind == store.KindTest && t.State != store.TaskDone && t.State != store.TaskCancelled {
			out = append(out, t)
		}
	}
	return out
}

// results reports one result per test.
func results(pairs ...any) []fakeworker.Result {
	var out []fakeworker.Result
	for i := 0; i+1 < len(pairs); i += 2 {
		r := fakeworker.Result{Test: int64(pairs[i].(int)), Result: pairs[i+1].(string)}
		if r.Result != "pass" {
			r.Log = "T" + itoa(r.Test) + " " + r.Result + "ed: expected 1, got 2"
		}
		out = append(out, r)
	}
	return out
}

func tested(rs ...fakeworker.Result) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "ran the tests", Commit: "base1", Results: rs}
}

// B10: at the set time (03:00 in the human's time zone) only a project
// with a test command and a test worker gets a test task; the server runs
// nothing itself, and a human start while one is open is refused.
func TestB10_DailyRunOnlyWithCommandAndWorker(t *testing.T) {
	s := newTestedSetup(t)
	other := s.project("q") // no test command
	s.st.SetWorkerAccess(s.wid, nil, []int64{s.pid, other})
	if err := s.st.SetTestWorker(other, s.wid); err != nil {
		t.Fatal(err)
	}
	s.srv.Sweep() // 10:00 in Stockholm: the first check only marks the day
	if n := len(s.openTests()); n != 0 {
		t.Fatalf("%d test tasks at the first check", n)
	}
	// 2026-12-02 03:00 in Stockholm is 02:00 UTC.
	s.setClock(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC))
	s.srv.Sweep()
	if n := len(s.openTests()); n != 1 {
		t.Fatalf("%d open test tasks after 03:00, want 1", n)
	}
	if ts, _ := s.st.Tasks(other); len(ts) != 0 {
		t.Fatalf("the project without a test command got %d tasks", len(ts))
	}
	if w := s.post("/projects/"+itoa(s.pid)+"/test-runs", nil); w.Code != http.StatusConflict {
		t.Fatalf("a second start = %d, want 409", w.Code)
	}
	if w := s.post("/projects/"+itoa(other)+"/test-runs", nil); w.Code != http.StatusConflict {
		t.Fatalf("a start without a command = %d, want 409", w.Code)
	}
	// The server only hands out the task: its state is ready, not run.
	if st := s.openTests()[0].State; st != store.TaskReady {
		t.Fatalf("test task is %s", st)
	}
}

// RQ-12 and question 7 of the plan: a hub that was down at 03:00 creates
// the run when it is back, once; a run that ends the same day starts no
// second one, and a run still open at 03:00 the next day blocks a new one.
func TestRQ12_DailyRunCatchesUpOncePerDay(t *testing.T) {
	s := newTestedSetup(t)
	// The hub has seen the project before.
	s.srv.Sweep()
	s.setClock(time.Date(2026, 12, 2, 7, 30, 0, 0, time.UTC)) // down from 02:00 to 07:30 UTC
	s.srv.Sweep()
	s.srv.Sweep()
	if n := len(s.openTests()); n != 1 {
		t.Fatalf("%d open test tasks after the hub came back", n)
	}
	c := s.claimTest(s.wk)
	s.accepted(c, tested(results(1, "pass")...))
	s.clk.Advance(time.Hour)
	s.srv.Sweep()
	if n := len(s.openTests()); n != 0 {
		t.Fatalf("a second run on the same day: %d", n)
	}
	// The next day the laptop is off: the run stays ready, and the day
	// after gets no second one.
	s.setClock(time.Date(2026, 12, 3, 2, 1, 0, 0, time.UTC))
	s.srv.Sweep()
	s.setClock(time.Date(2026, 12, 4, 2, 1, 0, 0, time.UTC))
	s.srv.Sweep()
	if n := len(s.openTests()); n != 1 {
		t.Fatalf("%d open test tasks after two days with the laptop off, want 1", n)
	}
}

// B12: only the test worker gets the project's test task, with the
// command and all automatic test numbers.
func TestB12_OnlyTheTestWorkerGetsTheRun(t *testing.T) {
	s := newTestedSetup(t)
	s.approve("Uncovered") // R2, T2: automatic, not built yet, still in the run
	_, vk := s.worker("V", s.pid)
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := vk.ClaimKinds(0, testKinds, "", ""); c != nil {
		t.Fatalf("V got %s task %d", c.Kind, c.TaskID)
	}
	if c, _, _ := s.wk.ClaimKinds(0, fullKinds, "", ""); c != nil {
		t.Fatalf("a work claim got %s task %d", c.Kind, c.TaskID)
	}
	c := s.claimTest(s.wk)
	if c.Test == nil || c.Test.Command != "npm test" || len(c.Test.Tests) != 2 || c.Test.Tests[0] != 1 || c.Test.Tests[1] != 2 {
		t.Fatalf("test part: %+v", c.Test)
	}
}

// B13: a test report needs a result for every test, and a log for each
// fail or blocked; then the task is done and the requirement failing.
func TestB13_TestReportNeedsEveryResultWithLogs(t *testing.T) {
	s := newTestedSetup(t)
	s.mergedEpic("Food", false) // R2, T2
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	c := s.claimTest(s.wk)
	s.refused(c, tested(results(1, "pass")...))
	noLog := tested(fakeworker.Result{Test: 1, Result: "pass"}, fakeworker.Result{Test: 2, Result: "fail"})
	s.refused(c, noLog)
	s.accepted(c, tested(results(1, "pass", 2, "fail")...))
	if st := s.task(c.TaskID).State; st != store.TaskDone {
		t.Fatalf("test task is %s", st)
	}
	reqs, _ := s.st.Requirements(s.pid)
	if reqs[0].Progress != store.ProgressVerified || reqs[1].Progress != store.ProgressFailing {
		t.Fatalf("progress: %s, %s", reqs[0].Progress, reqs[1].Progress)
	}
	if rs, _ := s.st.RunResults(c.RunID); len(rs) != 2 || !strings.Contains(rs[1].Log, "expected 1") {
		t.Fatalf("results kept: %+v", rs)
	}
}

// A12: a worker holds one test task and one other task at a time; a claim
// from either loop returns the run it already holds.
func TestA12_OneTestAndOneOtherTask(t *testing.T) {
	s := newTestedSetup(t)
	s.activeEpic("Menu")
	b := s.claimBuild()
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.wk.ClaimKinds(0, buildKinds, "", ""); c == nil || c.RunID != b.RunID {
		t.Fatalf("work claim again: %+v", c)
	}
	t1 := s.claimTest(s.wk)
	t2 := s.claimTest(s.wk)
	if t1.RunID != t2.RunID || t1.RunID == b.RunID {
		t.Fatalf("test runs %d and %d, build run %d", t1.RunID, t2.RunID, b.RunID)
	}
	st, _ := s.st.WorkerStatus(s.wid)
	if st.CurrentTaskID != b.TaskID || st.CurrentTestTaskID != t1.TaskID {
		t.Fatalf("worker status: %+v", st)
	}
}

// B34: a merge that needed Claude creates a test task at once; a clean
// one does not; one that needed Claude while a test task is ready does not
// make a second.
func TestB34_MergeWithClaudeStartsATestRun(t *testing.T) {
	s := newTestedSetup(t) // its merge was clean
	if n := len(s.openTests()); n != 0 {
		t.Fatalf("a clean merge made %d test tasks", n)
	}
	s.mergedEpic("Food", true)
	if n := len(s.openTests()); n != 1 {
		t.Fatalf("a merge with Claude made %d test tasks, want 1", n)
	}
	s.mergedEpic("Menu", true)
	if n := len(s.openTests()); n != 1 {
		t.Fatalf("%d open test tasks after a second merge with Claude, want 1", n)
	}
}

// TQ-43: the human can cancel a test task; the worker's next renewal is
// refused.
func TestTQ43_CancelATestRun(t *testing.T) {
	s := newTestedSetup(t)
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	c := s.claimTest(s.wk)
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/cancel", nil)
	if r, _ := s.wk.Renew(c.RunID); r.Status != http.StatusConflict || r.Err().Error != "cancelled" {
		t.Fatalf("renewal after cancel: %v", r)
	}
}

// setClock moves the fake clock forward to t.
func (s planSetup) setClock(t time.Time) {
	s.t.Helper()
	d := t.Sub(s.clk.Now())
	if d < 0 {
		s.t.Fatalf("the clock can't go back to %s", t)
	}
	s.clk.Advance(d)
}

// TQ-61 for test tasks: a test task given back with a time is not handed
// out again before then, and the other project's test task is meanwhile.
// One given back without a time is handed out again at once.
func TestTQ61_GivenBackTestWaitsForItsTime(t *testing.T) {
	s := newTestedSetup(t)
	other, err := s.st.CreateProject(store.Project{Name: "other", RepoURL: "/tmp/other", BaseBranch: "main", TestApproach: "unit tests"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetWorkerAccess(s.wid, nil, []int64{s.pid, other}); err != nil {
		t.Fatal(err)
	}
	s.st.SetTestCommand(other, "npm test", "user:1")
	s.st.SetTestWorker(other, s.wid)
	first, err := s.st.StartTestRun(s.pid, "user:1")
	if err != nil {
		t.Fatal(err)
	}
	s.clk.Advance(time.Second)
	second, err := s.st.StartTestRun(other, "user:1")
	if err != nil {
		t.Fatal(err)
	}
	c := s.claimTest(s.wk)
	if c.TaskID != first {
		t.Fatalf("got task %d, want the older %d", c.TaskID, first)
	}
	at := s.clk.Now().Add(time.Hour).Format(time.RFC3339)
	if r, err := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{Reason: "the box failed its check", AvailableAt: at}); err != nil || r.Status != http.StatusOK {
		t.Fatalf("give back: %v %v", r, err)
	}
	c = s.claimTest(s.wk)
	if c.TaskID != second {
		t.Fatalf("got task %d, want the other project's %d", c.TaskID, second)
	}
	s.accepted(c, tested())
	if c, _, _ := s.wk.ClaimKinds(0, testKinds, "", ""); c != nil {
		t.Fatalf("task %d was handed out before its time", c.TaskID)
	}
	s.clk.Advance(time.Hour)
	c = s.claimTest(s.wk)
	if c.TaskID != first {
		t.Fatalf("after its time: got task %d, want %d", c.TaskID, first)
	}
	if r, err := s.wk.GiveBack(c.RunID, fakeworker.GiveBack{Reason: "the worker stops"}); err != nil || r.Status != http.StatusOK {
		t.Fatalf("give back: %v %v", r, err)
	}
	if c := s.claimTest(s.wk); c.TaskID != first {
		t.Fatalf("a give back without a time: got task %d", c.TaskID)
	}
}
