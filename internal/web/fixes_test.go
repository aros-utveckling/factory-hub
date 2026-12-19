package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// builtReqs makes a tested setup with n built requirements, T1 to Tn.
func builtReqs(t *testing.T, n int) planSetup {
	t.Helper()
	s := newTestedSetup(t)
	for i := 2; i <= n; i++ {
		s.mergedEpic("Goal "+itoa(int64(i)), false)
	}
	return s
}

// runTests starts a test run, claims it and reports the results.
func (s planSetup) runTests(rs ...fakeworker.Result) *fakeworker.Claim {
	s.t.Helper()
	s.clk.Advance(time.Second)
	if len(s.openTests()) == 0 { // a merge with Claude may have started one
		if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
			s.t.Fatal(err)
		}
	}
	c := s.claimTest(s.wk)
	s.accepted(c, tested(rs...))
	return c
}

// blockedAll reports every test of a claim as blocked: a run with no
// results.
func blockedAll(c *fakeworker.Claim) []fakeworker.Result {
	var out []fakeworker.Result
	for _, n := range c.Test.Tests {
		out = append(out, fakeworker.Result{Test: n, Result: "blocked", Log: "npm ERR! registry.npmjs.org: 503"})
	}
	return out
}

func (s planSetup) openOf(kind string) []store.Task {
	s.t.Helper()
	ts, err := s.st.Tasks(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Task
	for _, t := range ts {
		if t.Kind == kind && t.State != store.TaskDone && t.State != store.TaskCancelled && t.State != store.TaskSkipped {
			out = append(out, t)
		}
	}
	return out
}

// claimKind claims with the full kinds and wants a task of the kind.
func (s planSetup) claimKind(kind string) *fakeworker.Claim {
	s.t.Helper()
	c, r, err := s.wk.ClaimKinds(0, fullKinds, "", "")
	if err != nil || c == nil || c.Kind != kind {
		s.t.Fatalf("claim: want %s, got %+v %v %v", kind, c, r, err)
	}
	return c
}

func triaged(fixes []fakeworker.Fix, notFixed ...fakeworker.NotFixed) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "triaged", Fixes: fixes, NotFixed: notFixed}
}

func fixFor(tests ...int64) fakeworker.Fix {
	return fakeworker.Fix{Brief: "Fix T" + itoa(tests[0]), Criteria: "The test passes", Priority: 3, Tests: tests}
}

func fixedAt(commit string) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "fixed", Commit: commit}
}

// fixOnce triages the open triage task with one fix for the tests, and
// claims and finishes that fix with the report.
func (s planSetup) fixOnce(rep fakeworker.Report, tests ...int64) int64 {
	s.t.Helper()
	s.clk.Advance(time.Second)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(tests...)}))
	c := s.claimKind("fix")
	s.clk.Advance(time.Second)
	s.accepted(c, rep)
	return c.TaskID
}

// B26: a project with 100 approved requirements and no code: a test run
// with every test blocked creates no triage and nothing in "Needs you".
func TestB26_NoTriageForUncoveredRequirements(t *testing.T) {
	s := newPlanSetup(t, 100)
	s.st.SetTestCommand(s.pid, "npm test", "user:1")
	s.st.SetTestWorker(s.pid, s.wid)
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	c := s.claimTest(s.wk)
	if len(c.Test.Tests) != 100 {
		t.Fatalf("%d tests in the run", len(c.Test.Tests))
	}
	s.accepted(c, tested(blockedAll(c)...))
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("%d triage tasks", n)
	}
	reqs, _ := s.st.Requirements(s.pid)
	for _, r := range reqs {
		if r.Progress != store.ProgressUncovered {
			t.Fatalf("R%d is %s", r.Number, r.Progress)
		}
	}
	home := s.get("/").Body.String()
	if strings.Contains(home, "R1 ") || strings.Contains(home, "T1 ") {
		t.Fatalf("an uncovered requirement is in Needs you")
	}
	s.startPlan(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	pc := s.claim("plan")
	var plan struct {
		ToPlan []json.RawMessage `json:"requirements_to_plan"`
	}
	json.Unmarshal(pc.Plan, &plan)
	if len(plan.ToPlan) != 10 {
		t.Fatalf("the plan task holds %d requirements", len(plan.ToPlan))
	}
}

// B29: a done run creates one triage task for the new failures only,
// and its claim holds all that RQ-32 lists.
func TestB29_TriageHoldsOnlyNewFailures(t *testing.T) {
	s := builtReqs(t, 4)
	s.runTests(results(1, "pass", 2, "pass", 3, "pass", 4, "fail")...)
	s.fixOnce(fakeworker.Report{Outcome: "failure", Summary: "not yet"}, 4) // the fix for T4 stays unfinished
	s.mergedEpic("More", false)                                             // T5, merged after T1 to T3 passed
	s.runTests(results(1, "fail", 2, "blocked", 3, "fail", 4, "fail", 5, "pass")...)
	tr := s.openOf(store.KindTriage)
	if len(tr) != 1 {
		t.Fatalf("%d triage tasks", len(tr))
	}
	c := s.claimKind("triage")
	var part struct {
		Tests []struct {
			Number         int64  `json:"number"`
			Requirement    int64  `json:"requirement"`
			Result         string `json:"result"`
			Log            string `json:"log"`
			LastPassCommit string `json:"last_pass_commit"`
		} `json:"tests"`
		Merged []struct {
			Commit string `json:"commit"`
		} `json:"merged_since"`
		Queue []struct {
			Tests []int64 `json:"tests"`
		} `json:"bugfix_queue"`
	}
	if err := json.Unmarshal(c.Triage, &part); err != nil {
		t.Fatal(err)
	}
	if len(part.Tests) != 3 || part.Tests[0].Number != 1 || part.Tests[2].Number != 3 {
		t.Fatalf("triage tests: %+v", part.Tests)
	}
	for _, x := range part.Tests {
		if x.Requirement != x.Number || x.Log == "" || x.Result == "pass" || x.LastPassCommit != "base1" {
			t.Fatalf("triage test: %+v", x)
		}
	}
	if len(part.Merged) != 1 || part.Merged[0].Commit != "m5" {
		t.Fatalf("merged since: %+v", part.Merged)
	}
	if len(part.Queue) != 1 || len(part.Queue[0].Tests) != 1 || part.Queue[0].Tests[0] != 4 {
		t.Fatalf("bugfix queue: %+v", part.Queue)
	}
}

// B30: a triage report must cover every test; one fix may cover two, and
// a reason why not puts the third in "Needs you". No plan task appears.
func TestB30_TriageCoversEveryTest(t *testing.T) {
	s := builtReqs(t, 3)
	s.runTests(results(1, "fail", 2, "fail", 3, "fail")...)
	c := s.claimKind("triage")
	s.refused(c, triaged([]fakeworker.Fix{fixFor(1), fixFor(2)}))
	s.accepted(c, triaged([]fakeworker.Fix{fixFor(1, 2)}, fakeworker.NotFixed{Test: 3, Reason: "the test needs a real phone"}))
	q, _ := s.st.BugfixQueue(s.pid)
	if len(q) != 1 || len(q[0].Tests) != 2 {
		t.Fatalf("bugfix queue: %+v", q)
	}
	home := s.get("/").Body.String()
	if !strings.Contains(home, "T3") || !strings.Contains(home, "a real phone") {
		t.Fatalf("T3 is not in Needs you")
	}
	if n := len(s.openOf(store.KindPlan)); n != 0 {
		t.Fatalf("%d plan tasks", n)
	}
}

// A55: a triage report's fix needs a failed test and a brief, and a title
// of at most 60 characters.
func TestA55_FixNeedsATestAndABrief(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	c := s.claimKind("triage")
	s.refused(c, triaged([]fakeworker.Fix{{Brief: "Fix it", Criteria: "passes", Priority: 3}}, fakeworker.NotFixed{Test: 1, Reason: "x"}))
	s.refused(c, triaged([]fakeworker.Fix{{Criteria: "passes", Priority: 3, Tests: []int64{1}}}))
	long := fixFor(1)
	long.Title = strings.Repeat("é", 61) // the hub and the worker's form both allow 60
	s.refused(c, triaged([]fakeworker.Fix{long}))
	long.Title = strings.Repeat("é", 60)
	s.accepted(c, triaged([]fakeworker.Fix{long}))
}

// B31 and B39 (T4): three done fixes in a row, then a failing run with
// results, stop a test; a run with no results in between does not count.
// After the human allows more, it can get a fix again.
func TestB31_ThreeFixesInARowThenTheHuman(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	for i := 1; i <= 3; i++ {
		s.fixOnce(fixedAt("f"+itoa(int64(i))), 1)
		if i < 3 {
			s.runTests(results(1, "fail")...)
		}
	}
	c := s.runTests(results(1, "blocked")...) // a run with no results: does not count
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("a run with no results made %d triage tasks", n)
	}
	if n, stopped, _ := s.st.FixCount(s.pid, 1); n != 3 || stopped {
		t.Fatalf("after the run with no results: count %d, stopped %v", n, stopped)
	}
	_ = c
	s.runTests(results(1, "fail")...)
	if n, stopped, _ := s.st.FixCount(s.pid, 1); n != 3 || !stopped {
		t.Fatalf("count %d, stopped %v", n, stopped)
	}
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("a stopped test made %d triage tasks", n)
	}
	if home := s.get("/").Body.String(); !strings.Contains(home, "3 fix tasks") {
		t.Fatal("the stopped test is not in Needs you")
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/tests/1/allow-fixes", nil)
	s.runTests(results(1, "fail")...)
	s.fixOnce(fixedAt("f4"), 1)
}

// B32: failing tests hold up no epic and no build task.
func TestB32_FailingTestsHoldUpNothing(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	e := s.approvedEpic("New feature")
	s.accepted(s.claimKind("split"), splitReport())
	s.accepted(s.claimKind("check"), passReport())
	if e = s.epic(e.ID); e.State != store.EpicActive {
		t.Fatalf("epic is %s", e.State)
	}
	if c := s.claimKind("fix"); c == nil {
		t.Fatal("no fix")
	}
	_, vk := s.worker("V", s.pid)
	if c, _, _ := vk.ClaimKinds(0, buildKinds, "", ""); c == nil || c.Kind != "build" {
		t.Fatalf("V got %+v", c)
	}
}

// B35, B36: a run with no results after one with results starts no
// triage and puts the project in "Needs you"; a second one in a row
// starts one; the first run of a new project with no results starts one.
func TestB35_RunWithNoResults(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "pass")...)
	s.runTests(results(1, "blocked")...)
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("an outage made %d triage tasks", n)
	}
	if home := s.get("/").Body.String(); !strings.Contains(home, "no results") {
		t.Fatal("the run with no results is not in Needs you")
	}
	s.runTests(results(1, "blocked")...)
	if n := len(s.openOf(store.KindTriage)); n != 1 {
		t.Fatalf("a second run with no results made %d triage tasks", n)
	}

	fresh := builtReqs(t, 1)
	fresh.runTests(results(1, "blocked")...)
	if n := len(fresh.openOf(store.KindTriage)); n != 1 {
		t.Fatalf("a first run with no results made %d triage tasks", n)
	}
}

// B35 (counting): a test command that never gives results gets at most
// three fix tasks; each run with no results after one with none counts,
// so the test stops and is in "Needs you".
func TestB35_NoResultsEverStopsAfterThreeFixes(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "blocked")...) // the first run ever: triage
	for i := 1; i <= 3; i++ {
		s.fixOnce(fixedAt("f"+itoa(int64(i))), 1)
		s.runTests(results(1, "blocked")...)
	}
	if n, stopped, _ := s.st.FixCount(s.pid, 1); n != 3 || !stopped {
		t.Fatalf("count %d, stopped %v; want 3, true", n, stopped)
	}
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("a stopped test made %d triage tasks", n)
	}
	s.runTests(results(1, "blocked")...)
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("the next night made %d triage tasks", n)
	}
	ts, _ := s.st.Tasks(s.pid)
	fixes := 0
	for _, task := range ts {
		if task.Kind == store.KindFix {
			fixes++
		}
	}
	if fixes != 3 {
		t.Fatalf("%d fix tasks; want 3", fixes)
	}
	if home := s.get("/").Body.String(); !strings.Contains(home, "after 3 fix tasks") {
		t.Fatal("the stopped test is not in Needs you")
	}
}

// B37 (with change A): a stopped test and one with a reason why not cause
// no triage two nights in a row; after the human allows more, they do.
func TestB37_HeldTestsCauseNoTriage(t *testing.T) {
	s := builtReqs(t, 2)
	s.runTests(results(1, "fail", 2, "pass")...)
	s.accepted(s.claimKind("triage"), triaged(nil, fakeworker.NotFixed{Test: 1, Reason: "flaky hardware"}))
	for night := 1; night <= 2; night++ {
		s.runTests(results(1, "fail", 2, "pass")...)
		if n := len(s.openOf(store.KindTriage)); n != 0 {
			t.Fatalf("night %d made %d triage tasks", night, n)
		}
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/tests/1/allow-fixes", nil)
	s.runTests(results(1, "fail", 2, "pass")...)
	if n := len(s.openOf(store.KindTriage)); n != 1 {
		t.Fatalf("after the allow: %d triage tasks", n)
	}
}

// B38 (change C): a run claimed before a covering fix was done causes no
// triage for that test and does not count.
func TestB38_OldRunAfterAFix(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	fc := s.claimKind("fix")
	if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
		t.Fatal(err)
	}
	tc := s.claimTest(s.wk)
	s.clk.Advance(time.Second)
	s.accepted(fc, fixedAt("f1"))
	s.accepted(tc, tested(results(1, "fail")...))
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("an old run made %d triage tasks", n)
	}
	if n, stopped, _ := s.st.FixCount(s.pid, 1); n != 1 || stopped {
		t.Fatalf("count %d, stopped %v; want 1, false", n, stopped)
	}
}

// B39: a skipped fix counts, a cancelled or failed one does not; a
// failed fix still covers its test; the next triage claim shows the
// cancelled fix.
func TestB39_WhichFixesCount(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.fixOnce(fakeworker.Report{Outcome: "success", Summary: "skip", SkipReason: "fixed by the merge of E2"}, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	cancelled := s.openOf(store.KindFix)[0]
	s.mustPost("/tasks/"+itoa(cancelled.ID)+"/cancel", nil)
	s.runTests(results(1, "fail")...)
	c := s.claimKind("triage")
	if !strings.Contains(string(c.Triage), `"cancelled_fixes":[{"task_id":`+itoa(cancelled.ID)) {
		t.Fatalf("the triage claim does not show the cancelled fix: %s", c.Triage)
	}
	s.accepted(c, triaged([]fakeworker.Fix{fixFor(1)}))
	s.setState(s.openOf(store.KindFix)[0].ID, store.TaskFailed)
	s.runTests(results(1, "fail")...)
	if n := len(s.openOf(store.KindTriage)); n != 0 {
		t.Fatalf("a failed fix does not cover its test: %d triage tasks", n)
	}
	if n, stopped, _ := s.st.FixCount(s.pid, 1); n != 1 || stopped {
		t.Fatalf("count %d (want 1: the skipped fix), stopped %v", n, stopped)
	}
}

// A18 (fix part), A56, A62: a fix holds the TQ-60 instruction, waits
// while a merge runs, and its success on the base branch makes it done
// without a human decision.
func TestA62_FixWaitsForMerge(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	e, last := s.builtEpic("Food")
	s.accept(e, last)
	m := s.claimKind("merge")
	if !strings.Contains(string(m.Merge), store.TestScope) {
		t.Fatal("the merge claim lacks the TQ-60 instruction")
	}
	_, vk := s.worker("V", s.pid)
	if c, _, _ := vk.ClaimKinds(0, []string{"fix"}, "", ""); c != nil {
		t.Fatalf("V got %s task %d while a merge runs", c.Kind, c.TaskID)
	}
	s.accepted(m, merged("m9"))
	c, _, _ := vk.ClaimKinds(0, []string{"fix"}, "", "")
	if c == nil || c.Kind != "fix" || !strings.Contains(string(c.Fix), store.TestScope) {
		t.Fatalf("V after the merge: %+v", c)
	}
	if _, r, _ := s.wk.ClaimKinds(0, []string{"merge"}, "", ""); r.Status != http.StatusNoContent {
		t.Fatalf("a merge claim while a fix runs: %v", r)
	}
	if r, _ := vk.Report(c.RunID, fixedAt("f1")); r.Status != http.StatusOK {
		t.Fatalf("fix report: %v", r)
	}
	if st := s.task(c.TaskID).State; st != store.TaskDone {
		t.Fatalf("fix is %s", st)
	}
}

// TQ-47 to TQ-49 for fix tasks, WK-56's changed tests, and RQ-30: a fix
// gets its comments, must answer them, may set the test command and must
// say why it changed a test.
func TestFixCommentsTestCommandAndChangedTests(t *testing.T) {
	s := builtReqs(t, 1)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	fix := s.openOf(store.KindFix)[0]
	s.mustPost("/tasks/"+itoa(fix.ID)+"/comments", url.Values{"body": {"Use the old parser"}})
	c := s.claimKind("fix")
	var part struct {
		Comments []struct {
			ID int64 `json:"id"`
		} `json:"comments"`
		Tests []struct {
			Number int64  `json:"number"`
			Log    string `json:"log"`
		} `json:"tests"`
		Requirements []json.RawMessage `json:"requirements"`
		TestCommand  string            `json:"test_command"`
	}
	json.Unmarshal(c.Fix, &part)
	if len(part.Comments) != 1 || len(part.Tests) != 1 || part.Tests[0].Log == "" || len(part.Requirements) != 1 || part.TestCommand != "npm test" {
		t.Fatalf("fix claim: %s", c.Fix)
	}
	cmd := "npm test -- --reporter=junit"
	rep := fixedAt("f1")
	rep.TestCommand = &cmd
	rep.ChangedTests = []fakeworker.NotFixed{{Test: 1, Reason: ""}}
	s.refused(c, rep)
	rep.ChangedTests[0].Reason = "it expected 2 points; R1 says 1"
	if r, _ := s.wk.Report(c.RunID, rep); r.Status != http.StatusConflict && r.Status != http.StatusBadRequest {
		t.Fatalf("a report without the comment's answer: %v", r)
	}
	rep.CommentAnswers = []fakeworker.CommentAnswer{{Comment: part.Comments[0].ID, Answer: "Done."}}
	s.accepted(c, rep)
	if p, _ := s.st.Project(s.pid); p.TestCommand != cmd {
		t.Fatalf("test command %q", p.TestCommand)
	}
	if ch, _ := s.st.FixTestChanges(fix.ID); len(ch) != 1 {
		t.Fatalf("changed tests kept: %+v", ch)
	}
	if page := s.get("/tasks/" + itoa(fix.ID)).Body.String(); !strings.Contains(page, "R1 says 1") {
		t.Fatal("the task page does not show the changed test")
	}
}

// TQ-43: the human can cancel triage and fix tasks directly.
func TestTQ43_CancelTriageAndFix(t *testing.T) {
	s := builtReqs(t, 2)
	s.runTests(results(1, "fail", 2, "pass")...)
	tr := s.openOf(store.KindTriage)[0]
	s.mustPost("/tasks/"+itoa(tr.ID)+"/cancel", nil)
	s.runTests(results(1, "fail", 2, "pass")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	fx := s.openOf(store.KindFix)[0]
	s.mustPost("/tasks/"+itoa(fx.ID)+"/cancel", nil)
	if st := s.task(fx.ID).State; st != store.TaskCancelled {
		t.Fatalf("fix is %s", st)
	}
}

// RQ-32: a triage claim names the capabilities a fix may need, so Claude
// does not make one up.
func TestRQ32_TriageClaimHasTheCapabilityList(t *testing.T) {
	s := builtReqs(t, 1)
	if err := s.st.AddCapability("godot"); err != nil {
		t.Fatal(err)
	}
	s.runTests(results(1, "fail")...)
	c := s.claimKind(store.KindTriage)
	var tc struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(c.Triage, &tc); err != nil || len(tc.Capabilities) != 1 || tc.Capabilities[0] != "godot" {
		t.Fatalf("capabilities in the claim: %v %v", tc.Capabilities, err)
	}
}
