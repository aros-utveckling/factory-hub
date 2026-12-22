package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// B16: two projects that together have one of each item of RQ-19; all are
// in "Needs you", and the project opens on its requirements.
func TestB16_NeedsYouHoldsEveryItem(t *testing.T) {
	s := builtReqs(t, 1)
	s.mustPost("/settings", url.Values{"lease_minutes": {"15"}, "attempt_limit": {"3"}, "idle_minutes": {"30"}, "round_limit": {"1"}})
	s.propose(epicFor("Proposed goal", s.approve("Proposed")))
	s.builtEpic("Review goal")
	s.approvedEpic("Limit goal")
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), blockReport("Too big"))
	if _, err := s.st.SaveDraft(s.pid, store.RequirementInput{Title: "Draft title", Text: "x", Priority: 3}, "user:1"); err != nil {
		t.Fatal(err)
	}
	human := s.approveTests("Looks", "human")
	s.mergeEpicFor(human, func() {})
	// T1 to T4 are automatic, T5 is the human test.
	s.runTests(results(1, "fail", 2, "pass", 3, "pass", 4, "pass")...)
	s.accepted(s.claimKind("triage"), triaged(nil, fakeworker.NotFixed{Test: 1, Reason: "needs a real phone"}))
	failed := s.addBuildTask(s.epics()[1], "Failing task")
	s.setState(failed.ID, store.TaskFailed)

	q := s.project("Quiet")
	s.st.SetWorkerAccess(s.wid, nil, []int64{s.pid, q})
	s.st.SetTestCommand(q, "make test", "user:1")
	s.st.SetTestWorker(q, s.wid)
	if _, err := s.st.StartTestRun(q, "user:1"); err != nil {
		t.Fatal(err)
	}
	s.accepted(s.claimTest(s.wk), tested()) // no tests: no results
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	s.clk.Advance(25 * time.Hour)

	s.choose("all", "home") // Needs you follows the choice; this test reads every project
	home := s.get("/").Body.String()
	for _, want := range []string{"Proposed goal", "Review goal", "reached the round limit", "Draft title", "T5 human check",
		"needs a real phone", "Quiet", "its latest test run had no results", "did not finish within 24 hours", "Failing task"} {
		if want == "Failing task" {
			want = "#" + itoa(failed.ID) + " build"
		}
		if !strings.Contains(home, want) {
			t.Errorf("Needs you lacks %q", want)
		}
	}
	if page := s.get("/requirements").Body.String(); !strings.Contains(page, "<h2>Requirements</h2>") {
		t.Error("the Requirements page lacks its heading")
	}
}

// B33: the test page shows the latest run with time, commit and counts,
// earlier runs, and the bugfix queue (RQ-37).
func TestB33_TestPage(t *testing.T) {
	s := builtReqs(t, 3)
	s.runTests(results(1, "pass", 2, "pass", 3, "pass")...)
	c := s.runTests(results(1, "fail", 2, "blocked", 3, "pass")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{{Title: "Repair the score", Brief: "b", Criteria: "c", Priority: 3, Tests: []int64{1, 2}}}))
	page := s.get("/tests").Body.String()
	for _, want := range []string{"1 pass · 1 fail · 1 blocked", "base1", "Earlier runs", ">3<", "Repair the score", "T1 T2", "task #" + itoa(c.TaskID)} {
		if !strings.Contains(page, want) {
			t.Errorf("test page lacks %q", want)
		}
	}
}

// RQ-12: the human sets one test time for all projects in the UI.
func TestRQ12_TestTimeSetting(t *testing.T) {
	s := newPlanSetup(t, 0)
	if !strings.Contains(s.get("/settings").Body.String(), `value="03:00"`) {
		t.Fatal("the default test time is not shown")
	}
	f := url.Values{"lease_minutes": {"15"}, "attempt_limit": {"3"}, "idle_minutes": {"30"}, "test_time": {"25:00"}}
	if w := s.post("/settings", f); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad time = %d", w.Code)
	}
	f.Set("test_time", "04:15")
	s.mustPost("/settings", f)
	if at, _ := s.st.TestTime(); at != "04:15" {
		t.Fatalf("test time %q", at)
	}
}

// RQ-13: only one of the project's workers can be its test worker.
func TestRQ13_TestWorkerIsOneOfTheProjects(t *testing.T) {
	s := newPlanSetup(t, 0)
	other, _ := s.worker("Other")
	if w := s.post("/projects/"+itoa(s.pid)+"/test-worker", url.Values{"worker": {itoa(other)}}); w.Code == http.StatusSeeOther {
		t.Fatal("a worker of no project became the test worker")
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/test-worker", url.Values{"worker": {itoa(s.wid)}})
	if id, _ := s.st.TestWorker(s.pid); id != s.wid {
		t.Fatalf("test worker %d", id)
	}
}

// TQ-47 for fix tasks: comments on open fix tasks only.
func TestA45_CommentsOnFixTasks(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	fx := s.openOf(store.KindFix)[0]
	for _, st := range []string{store.TaskWaiting, store.TaskReady, store.TaskRunning, store.TaskFailed, store.TaskDone} {
		s.setState(fx.ID, st)
		w := s.post("/tasks/"+itoa(fx.ID)+"/comments", url.Values{"body": {"note"}})
		if (st == store.TaskDone) != (w.Code == http.StatusConflict) {
			t.Errorf("%s: comment = %d", st, w.Code)
		}
	}
	if page := s.get("/tasks/" + itoa(fx.ID)).Body.String(); !strings.Contains(page, "Failed tests it fixes") {
		t.Error("the fix page does not show its tests")
	}
}
