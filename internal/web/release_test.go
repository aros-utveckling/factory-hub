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

var releaseKinds = append([]string{"release"}, fullKinds...)

func sha(c byte) string { return strings.Repeat(string(c), 40) }

// testedAt reports a test run on a full commit ID.
func (s planSetup) testedAt(commit string, rs ...fakeworker.Result) {
	s.t.Helper()
	s.clk.Advance(time.Second)
	if len(s.openTests()) == 0 {
		if _, err := s.st.StartTestRun(s.pid, "user:1"); err != nil {
			s.t.Fatal(err)
		}
	}
	rep := tested(rs...)
	rep.Commit = commit
	s.accepted(s.claimTest(s.wk), rep)
}

// releaseDone claims the ready release with a recipe and reports it.
func (s planSetup) releaseDone(rep fakeworker.Report) *fakeworker.Claim {
	s.t.Helper()
	c, r, err := s.wk.ClaimRecipes(releaseKinds, []int64{s.pid})
	if err != nil || c == nil || c.Kind != "release" {
		s.t.Fatalf("release claim: %+v %v %v", c, r, err)
	}
	s.accepted(c, rep)
	return c
}

// R1: the Release page lists what was merged since the last release,
// suggests the next version, and warns about an old test run without
// stopping the release.
func TestR1_ReleasePage(t *testing.T) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), results(1, "pass")...)
	page := s.get("/projects/" + itoa(s.pid) + "/release").Body.String()
	if !strings.Contains(page, sha('a')) || !strings.Contains(page, "Tag and deploy") || !strings.Contains(page, `value=""`) {
		t.Fatalf("first page:\n%s", page)
	}
	// The first release from the hub: the human types the version.
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.2"}})
	if w := s.post("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.3"}}); w.Code != http.StatusConflict {
		t.Errorf("a second open release = %d", w.Code)
	}
	c := s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "released", Previous: "0.5.1", PreviousCommit: sha('9'),
		Steps: []fakeworker.Step{{Name: "tag 0.5.2", Outcome: "pass"}, {Name: "deploy", Outcome: "pass", Log: "deployed 0.5.2"}}})
	rel := decode(t, c.Release)
	if rel["version"] != "0.5.2" || rel["commit"] != sha('a') || rel["going_back"] != false || len(rel) != 3 {
		t.Errorf("release claim: %v", rel)
	}

	// An epic merged since, and the newest test run is on an older commit
	// with a failure.
	s.clk.Advance(time.Second)
	s.mergedEpic("Menu", false)
	s.testedAt(sha('b'), results(1, "fail", 2, "pass")...)
	s.clk.Advance(time.Second)
	e2, last := s.builtEpic("Score")
	s.accept(e2, last)
	s.accepted(s.claimNew("merge"), merged(sha('c')))
	got, err := s.st.Release(s.pid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Suggested != "0.6.0" || got.Head != sha('c') || len(got.Merged) < 2 || len(got.Warnings) != 2 {
		t.Fatalf("page: suggested %q, head %q, %d merged, warnings %q", got.Suggested, got.Head, len(got.Merged), got.Warnings)
	}
	page = s.get("/projects/" + itoa(s.pid) + "/release").Body.String()
	if !strings.Contains(page, "older commit") || !strings.Contains(page, `value="0.6.0"`) || !strings.Contains(page, "Go back to 0.5.1") {
		t.Errorf("page:\n%s", page)
	}
	// The warnings do not stop the human, and are kept.
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('c')}, "version": {"0.6.0"}})
	got, _ = s.st.Release(s.pid)
	if got.Open == nil || !strings.Contains(got.Open.Warnings, "older commit") {
		t.Errorf("open release %+v", got.Open)
	}
}

// R2, RL-6, RL-7: a release goes before a merge, only to a worker with a
// recipe for the project, also when it is in a writing session.
func TestR2_ReleaseClaimOrder(t *testing.T) {
	s := newTestedSetup(t)
	e, last := s.builtEpic("Menu")
	s.accept(e, last)
	if _, err := s.st.StartRelease(s.pid, "0.6.0", sha('a'), nil, "user:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.OpenSession(s.pid, s.wid); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.wk.ClaimRecipes(releaseKinds, nil); c != nil {
		t.Fatalf("a worker without a recipe got %s", c.Kind)
	}
	if c, _, _ := s.wk.ClaimRecipes(releaseKinds, []int64{s.pid + 1}); c != nil {
		t.Fatalf("a worker with another project's recipe got %s", c.Kind)
	}
	c, _, err := s.wk.ClaimRecipes(releaseKinds, []int64{s.pid})
	if err != nil || c == nil || c.Kind != "release" {
		t.Fatalf("claim: %+v %v", c, err)
	}
	if wk, _ := s.st.Worker(s.wid); wk.Version != "0.6.0" {
		t.Errorf("worker version %q", wk.Version)
	}
	// A release run that loses its lease fails; it is never handed out
	// again by itself, and can't be retried.
	s.clk.Advance(time.Hour)
	if err := s.st.ExpireLeases(); err != nil {
		t.Fatal(err)
	}
	if tk, _ := s.st.Task(c.TaskID); tk.State != store.TaskFailed {
		t.Errorf("after the lease: %s", tk.State)
	}
	if err := s.st.Retry(c.TaskID, "user:1"); err == nil {
		t.Error("a release was retried")
	}
}

// R9, RL-29 to RL-31: ask files are shown first on review, accept needs
// the tick for exactly the commit, and the merge claim carries it.
func TestR9_AskFilesNeedTheTick(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done("c0ffee"+itoa(int64(i))))
	}
	last := "c0ffee9"
	rep := done(last)
	rep.AskFiles = []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "-old rule\n+new rule"}}
	s.accepted(s.claimBuild(), rep)
	s.finishReview(e)
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	at := strings.Index(page, "reqs/req-x.md")
	if at < 0 || at > strings.Index(page, "Accept this commit") || !strings.Contains(page, "new rule") || !strings.Contains(page, `name="ask_ok" value="`+last+`"`) {
		t.Fatalf("review page:\n%s", page)
	}
	if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}}); w.Code != http.StatusConflict {
		t.Errorf("accept without the tick = %d", w.Code)
	}
	if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}, "ask_ok": {"c0ffee1"}}); w.Code != http.StatusConflict {
		t.Errorf("accept with a tick for another commit = %d", w.Code)
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}, "ask_ok": {last}})
	m := decode(t, s.claimNew("merge").Merge)
	if m["ask_approved_commit"] != last {
		t.Errorf("merge claim: %v", m)
	}
}

// R10, RL-32: a fix that needs protected files says so; its page offers
// planning, which starts a plan task with that text.
func TestR10_PlanningFromAFix(t *testing.T) {
	s := newTestedSetup(t)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	c := s.claimKind("fix")
	need := "reqs/req-x.md must allow two snakes"
	if r, _ := s.wk.Report(c.RunID, fakeworker.Report{Outcome: "success", Summary: "fixed", Commit: "f1", NeedsPlanning: need}); r.Status != http.StatusBadRequest {
		t.Errorf("a success with needs_planning = %d", r.Status)
	}
	s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "needs a protected file", NeedsPlanning: need})
	page := s.get("/tasks/" + itoa(c.TaskID)).Body.String()
	if !strings.Contains(page, need) || !strings.Contains(page, "Start planning from this") {
		t.Fatalf("fix page:\n%s", page)
	}
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/plan-from-fix", nil)
	plans := s.openOf(store.KindPlan)
	if len(plans) != 1 || !strings.Contains(plans[0].Brief, need) {
		t.Fatalf("plan tasks %+v", plans)
	}
	pc := decode(t, s.claimKind("plan").Plan)
	if !strings.Contains(pc["note"].(string), need) {
		t.Errorf("plan claim note %v", pc["note"])
	}
}

// RL-17: after going back the page still knows the newest commit, says
// what runs, and suggests the version after the newest new release.
func TestR6_PageAfterGoingBack(t *testing.T) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), results(1, "pass")...)
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.6.0"}})
	s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "released", Previous: "0.5.1", PreviousCommit: sha('9')})
	page, _ := s.st.Release(s.pid)
	s.mustPost("/projects/"+itoa(s.pid)+"/release/"+itoa(page.GoBackTo.ID)+"/go-back", nil)
	s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "went back"})
	page, _ = s.st.Release(s.pid)
	if page.Last.Version != "0.5.1" || !page.Last.GoingBack || page.GoBackTo != nil || page.Head != sha('a') || page.Suggested != "0.6.1" {
		t.Fatalf("last %+v, go back %+v, head %q, suggested %q", page.Last, page.GoBackTo, page.Head, page.Suggested)
	}
	html := s.get("/projects/" + itoa(s.pid) + "/release").Body.String()
	if !strings.Contains(html, "(gone back)") || !strings.Contains(html, "by alice@example.com") {
		t.Errorf("page:\n%s", html)
	}
}

// RL-13: a failed release may have made its tag, so the next suggestion
// comes after it.
func TestR1_SuggestionAfterAFailedRelease(t *testing.T) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), results(1, "pass")...)
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.6.0"}})
	s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "released", Previous: "0.5.1", PreviousCommit: sha('9')})
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.6.1"}})
	s.releaseDone(fakeworker.Report{Outcome: "failure", Summary: "check failed, went back"})
	if page, _ := s.st.Release(s.pid); page.Last.Version != "0.6.0" || page.Suggested != "0.6.2" {
		t.Fatalf("last %s, suggested %q", page.Last.Version, page.Suggested)
	}
}

// RL-31: a merge whose ask files are not as approved comes back: the
// epic is in review with the merged commit, its new ask diff and why;
// nothing counts as merged, and accepting again needs the new tick.
func TestR12_MergeBackToReview(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done("c0ffee"+itoa(int64(i))))
	}
	rep := done("c0ffee9")
	rep.AskFiles = []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "-old\n+epic"}}
	s.accepted(s.claimBuild(), rep)
	s.finishReview(e)
	s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"c0ffee9"}, "ask_ok": {"c0ffee9"}})
	c := s.claimNew("merge")
	why := "Back to review: the ask files \"reqs/req-x.md\" are not exactly as you approved them."
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0001",
		Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "-old\n+epic and main"}}}})
	if e = s.epic(e.ID); e.State != store.EpicReview || e.AcceptedCommit != "" {
		t.Fatalf("epic %s, accepted %q", e.State, e.AcceptedCommit)
	}
	if n := len(s.openTests()); n != 0 {
		t.Errorf("%d test runs started for a merge that reached nothing", n)
	}
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	if !strings.Contains(page, "Back to review: the ask files") || !strings.Contains(page, "epic and main") || !strings.Contains(page, `name="ask_ok" value="mmmm0001"`) {
		t.Fatalf("review page:\n%s", page)
	}
	if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"mmmm0001"}, "ask_ok": {"c0ffee9"}}); w.Code != http.StatusConflict {
		t.Errorf("accept with the old tick = %d", w.Code)
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"mmmm0001"}, "ask_ok": {"mmmm0001"}})
	m := decode(t, s.claimNew("merge").Merge)
	if m["commit"] != "mmmm0001" || m["ask_approved_commit"] != "mmmm0001" {
		t.Errorf("second merge claim %v", m)
	}
}

// RL-32: a fix that reports needs_planning is not tried again: it is
// failed at once, after one attempt, and "Needs you" offers planning.
func TestR10_FixNeedingPlanningStopsAtOnce(t *testing.T) {
	s := newTestedSetup(t)
	s.runTests(results(1, "fail")...)
	s.accepted(s.claimKind("triage"), triaged([]fakeworker.Fix{fixFor(1)}))
	c := s.claimKind("fix")
	need := "reqs/req-x.md must allow two snakes"
	s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "needs a protected file", NeedsPlanning: need})
	if tk, _ := s.st.Task(c.TaskID); tk.State != store.TaskFailed || tk.FailedAttempts != 1 {
		t.Fatalf("fix is %s after %d attempts", tk.State, tk.FailedAttempts)
	}
	if again, _, _ := s.wk.ClaimKinds(0, fullKinds, "", ""); again != nil && again.TaskID == c.TaskID {
		t.Fatal("the fix was handed out again")
	}
	home := s.get("/").Body.String()
	if !strings.Contains(home, need) || !strings.Contains(home, `action="/tasks/`+itoa(c.TaskID)+`/plan-from-fix"`) {
		t.Fatalf("Needs you:\n%s", home)
	}
	s.mustPost("/tasks/"+itoa(c.TaskID)+"/plan-from-fix", nil)
	if plans := s.openOf(store.KindPlan); len(plans) != 1 {
		t.Fatalf("plan tasks %+v", plans)
	}
}

// RL-31: a merge that went back to review reached nothing: it is not on
// the Release page, not its newest commit, and not in a triage claim.
func TestR12_MergeBackToReviewIsNotMerged(t *testing.T) {
	s := newTestedSetup(t)
	s.clk.Advance(time.Second)
	e, last := s.builtEpic("Menu")
	s.accept(e, last)
	why := "Back to review: ask files are not as approved."
	s.clk.Advance(time.Second)
	s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0001",
		Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "+x"}}}})
	page, err := s.st.Release(s.pid)
	if err != nil {
		t.Fatal(err)
	}
	if page.Head == "mmmm0001" {
		t.Errorf("the Release page's newest commit is the merge that went back to review")
	}
	for _, m := range page.Merged {
		if m.Commit == "mmmm0001" {
			t.Errorf("the Release page lists the merge that went back to review: %+v", m)
		}
	}
	s.clk.Advance(time.Second)
	s.runTests(results(1, "fail", 2, "pass")...)
	tr := decode(t, s.claimKind("triage").Triage)
	merged, _ := tr["merged_since"].([]any)
	if len(merged) == 0 {
		t.Fatalf("triage claim without merges: %v", tr)
	}
	for _, m := range merged {
		if m.(map[string]any)["commit"] == "mmmm0001" {
			t.Errorf("the triage claim lists the merge that went back to review")
		}
	}
}
