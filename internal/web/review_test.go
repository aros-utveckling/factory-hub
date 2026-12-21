package web

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

func skipped(reason string) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "nothing to do", SkipReason: reason}
}

func TestReviewTask(t *testing.T) {
	t.Run("T14: finished builds create a review, not human review", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		s.accepted(s.claimBuild(), done("aaaa0001"))
		s.accepted(s.claimBuild(), skipped("D2 is not needed"))
		if n := len(s.tasksOf(e.ID, store.KindReview)); n != 0 {
			t.Fatalf("%d review tasks before the last build", n)
		}
		s.accepted(s.claimBuild(), done("aaaa0003"))
		reviews := s.tasksOf(e.ID, store.KindReview)
		if len(reviews) != 1 || reviews[0].State != store.TaskReady || reviews[0].ReviewCommit != "aaaa0003" {
			t.Fatalf("review tasks %+v", reviews)
		}
		if got := s.epic(e.ID); got.State != store.EpicActive || got.NotReviewed != "" {
			t.Fatalf("epic is %s, not reviewed %q", got.State, got.NotReviewed)
		}
		if home := s.get("/").Body.String(); strings.Contains(home, "built: accept or send back") {
			t.Error("the epic is in Needs you before its review")
		}
	})

	t.Run("T15: the review claim holds the work, not the builders' words", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, tasks := s.activeEpic("Snake")
		cid, err := s.st.AddComment(states2id(tasks, "Skeleton"), "How big?", "user:1")
		if err != nil {
			t.Fatal(err)
		}
		c := s.claimBuild()
		rep := done("bbbb0001")
		rep.Summary = "SUMMARYMARK built it"
		rep.CommentAnswers = []fakeworker.CommentAnswer{{Comment: cid, Answer: "ANSWERMARK twenty lines"}}
		s.accepted(c, rep)
		skip := skipped("SKIPMARK not needed")
		s.accepted(s.claimBuild(), skip)
		last := done("bbbb0003")
		last.Summary = "SUMMARYMARK again"
		s.accepted(s.claimBuild(), last)

		c, r, err := s.wk.ClaimKinds(0, append([]string{"review"}, buildKinds...), "", "")
		if err != nil || c == nil || c.Kind != "review" {
			t.Fatalf("review claim: %+v %v %v", c, r, err)
		}
		for _, mark := range []string{"SUMMARYMARK", "ANSWERMARK", "SKIPMARK"} {
			if strings.Contains(string(r.Body), mark) {
				t.Errorf("the review claim holds %s: %s", mark, r.Body)
			}
		}
		rv := decode(t, c.Review)
		if rv["commit"] != "bbbb0003" || rv["base_branch"] == "" {
			t.Errorf("claim %v", rv)
		}
		if got := len(rv["tasks"].([]any)); got != 3 {
			t.Errorf("%d tasks in the claim", got)
		}
		for _, want := range []string{tasks[0].Brief, tasks[1].Brief, tasks[2].Brief, "Check "} {
			if !strings.Contains(string(c.Review), want) {
				t.Errorf("the claim lacks %q", want)
			}
		}
		if rv["earlier_findings"] == nil || rv["fix_answers"] == nil {
			t.Errorf("no place for earlier findings and fix answers: %v", rv)
		}
		if rv["epic"].(map[string]any)["goal"] != e.Goal {
			t.Errorf("epic in claim: %v", rv["epic"])
		}
	})

	t.Run("T32: back from the merge goes straight to the human", func(t *testing.T) {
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
		why := "Back to review: the ask files are not exactly as you approved them."
		s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0001",
			Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "-old\n+both"}}}})
		if got := s.epic(e.ID); got.State != store.EpicReview {
			t.Fatalf("epic is %s, want review", got.State)
		}
		if reviews := s.tasksOf(e.ID, store.KindReview); len(reviews) != 1 || reviews[0].State != store.TaskDone {
			t.Errorf("review tasks %+v, want only the finished first one", reviews)
		}
		if w, err := s.st.EpicWork(e.ID); err != nil || w.LastCommit != "mmmm0001" {
			t.Errorf("review commit %q %v", w.LastCommit, err)
		}
	})
}

// A review report with an area left empty is refused, naming it, and the
// task stays running; a blocking finding without a full proof is minor;
// an accepted review sends the epic to the human.
func TestReviewReport(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("dddd000"+itoa(int64(i))))
	}
	c := s.claimReview()

	bad := fullReview()
	bad.Tried.WeakenedTests = " "
	r := s.refused(c, bad)
	if !strings.Contains(string(r.Body), "weakened tests (weakened_tests)") {
		t.Errorf("reason: %s", r.Body)
	}
	for _, rep := range []fakeworker.Report{
		{Outcome: "success", Summary: "x"},
		{Outcome: "success", Summary: "x", Tried: fakeworker.FullTried(), ReviewFindings: []fakeworker.ReviewFinding{{Severity: "huge", Text: "t"}}},
		{Outcome: "success", Summary: "x", Tried: fakeworker.FullTried(), ReviewFindings: []fakeworker.ReviewFinding{{Severity: "minor"}}},
		{Outcome: "failure", Summary: "x", Tried: fakeworker.FullTried()},
	} {
		s.refused(c, rep)
	}
	if got := s.epic(e.ID); got.State != store.EpicActive {
		t.Fatalf("epic %s after refused reports", got.State)
	}

	ok := fullReview()
	ok.ReviewFindings = []fakeworker.ReviewFinding{
		{Severity: "blocking", Text: "proved", Proof: &fakeworker.ReviewProof{Command: "go test", Result: "FAIL"}},
		{Severity: "blocking", Text: "no command", Proof: &fakeworker.ReviewProof{Result: "FAIL"}},
		{Severity: "minor", Text: "nit"},
	}
	s.accepted(c, ok)
	// A blocking finding with a full proof gives one fix task (R6): the epic stays active.
	if got := s.epic(e.ID); got.State != store.EpicActive || len(s.tasksOf(e.ID, store.KindBuild)) != 4 {
		t.Fatalf("epic %s after its review", got.State)
	}
	rr, err := s.st.EpicReview(e.ID)
	if err != nil || len(rr.Findings) != 3 || len(rr.Tried) != 6 {
		t.Fatalf("review %+v %v", rr, err)
	}
	if f := rr.Findings; f[0].Severity != "blocking" || f[1].Severity != "minor" || !f[1].Downgraded || f[2].Downgraded {
		t.Errorf("findings %+v", f)
	}
}

// The claim order is merge, review, triage, ... and a review is handed out
// only while its epic is active.
func TestReviewClaimOrder(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("eeee000"+itoa(int64(i))))
	}
	if err := s.st.PauseEpic(e.ID, "user:1"); err != nil {
		t.Fatal(err)
	}
	if c, _, err := s.wk.ClaimKinds(0, []string{"merge", "review", "triage"}, "", ""); err != nil || c != nil {
		t.Fatalf("a review of a paused epic was handed out: %+v %v", c, err)
	}
	if err := s.st.ResumeEpic(e.ID, "user:1"); err != nil {
		t.Fatal(err)
	}
	c, _, err := s.wk.ClaimKinds(0, []string{"merge", "review", "triage"}, "", "")
	if err != nil || c == nil || c.Kind != "review" {
		t.Fatalf("claim %+v %v", c, err)
	}
}

// With no commit at all there is no review: the epic goes to the human,
// marked not reviewed. Cancelling a review does the same.
func TestReviewSkipped(t *testing.T) {
	t.Run("T39: no commit goes straight to the human, not reviewed", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), skipped("not needed"))
		}
		got := s.epic(e.ID)
		if got.State != store.EpicReview || got.NotReviewed != "no commit" || len(s.tasksOf(e.ID, store.KindReview)) != 0 {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		body := strings.ToLower(s.get("/epics/" + itoa(e.ID)).Body.String())
		if !strings.Contains(body, "not reviewed") || !strings.Contains(body, "no commit") {
			t.Errorf("the epic page does not say it was not reviewed for no commit")
		}
	})
	t.Run("cancelled review", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("ffff000"+itoa(int64(i))))
		}
		if err := s.st.Cancel(s.tasksOf(e.ID, store.KindReview)[0].ID, "user:1"); err != nil {
			t.Fatal(err)
		}
		got := s.epic(e.ID)
		if got.State != store.EpicReview || got.NotReviewed != "review cancelled" {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"again"}})
		if got := s.epic(e.ID); got.NotReviewed != "" {
			t.Errorf("not reviewed %q after a send back", got.NotReviewed)
		}
	})
}

// The epic page lists a review's areas and findings with their proof, and a
// review task's page renders.
func TestReviewPage(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("abab000"+itoa(int64(i))))
	}
	c := s.claimReview()
	rep := fullReview()
	rep.ReviewFindings = []fakeworker.ReviewFinding{
		{Severity: "minor", Text: "FINDING-ONE", Proof: &fakeworker.ReviewProof{Command: "CMD-ONE", Result: "RESULT-ONE"}},
		{Severity: "blocking", Text: "FINDING-TWO", Proof: &fakeworker.ReviewProof{Result: "RESULT-TWO"}},
	}
	s.accepted(c, rep)
	body := s.get("/epics/" + itoa(e.ID)).Body.String()
	rr, err := s.st.EpicReview(e.ID)
	if err != nil || len(rr.Tried) != 6 {
		t.Fatalf("review %+v %v", rr, err)
	}
	for _, a := range rr.Tried {
		if a.Text == "" || !strings.Contains(body, html.EscapeString(a.Words)) || !strings.Contains(body, html.EscapeString(a.Text)) {
			t.Errorf("page lacks area %q", a.Words)
		}
	}
	for _, want := range []string{"FINDING-ONE", "CMD-ONE", "RESULT-ONE", "FINDING-TWO", "RESULT-TWO", "kept as minor"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	id := s.tasksOf(e.ID, store.KindReview)[0].ID
	r := s.get("/tasks/" + itoa(id))
	if r.Code != 200 || !strings.Contains(r.Body.String(), "abab0002") {
		t.Errorf("task page %d", r.Code)
	}
}

// The summary's parts and the ask file notes: each missing part and each
// missing or odd explanation is refused with its name; a full report is
// stored and the claim lists the ask files.
func TestReviewSummary(t *testing.T) {
	s := newPlanSetup(t, 0)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done("ffff000"+itoa(int64(i))))
	}
	last := done("ffff0009")
	last.AskFiles = []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+a"}, {Path: "reqs/b.md", Diff: "+b"}}
	s.accepted(s.claimBuild(), last)
	c := s.claimReview()
	rv := decode(t, c.Review)
	if got := rv["ask_files"].([]any); len(got) != 2 || got[0] != "reqs/a.md" || got[1] != "reqs/b.md" {
		t.Fatalf("ask_files %v", got)
	}

	both := []string{"reqs/a.md", "reqs/b.md"}
	for _, part := range []string{"changes", "found", "fixed", "left", "check_yourself"} {
		rep := fullReview().FullParts(both...)
		switch part {
		case "changes":
			rep.Changes = " "
		case "found":
			rep.Found = ""
		case "fixed":
			rep.Fixed = ""
		case "left":
			rep.Left = ""
		case "check_yourself":
			rep.CheckYourself = ""
		}
		if r := s.refused(c, rep); !strings.Contains(string(r.Body), part+": nothing said") {
			t.Errorf("%s: reason %s", part, r.Body)
		}
	}
	for name, tc := range map[string]struct {
		notes []fakeworker.AskFileNote
		want  string
	}{
		"missing": {[]fakeworker.AskFileNote{{Path: "reqs/a.md", Explanation: "x"}}, "no explanation for reqs/b.md"},
		"empty":   {[]fakeworker.AskFileNote{{Path: "reqs/a.md", Explanation: "x"}, {Path: "reqs/b.md", Explanation: " "}}, "explanation for reqs/b.md is empty"},
		"other":   {[]fakeworker.AskFileNote{{Path: "reqs/a.md", Explanation: "x"}, {Path: "reqs/b.md", Explanation: "y"}, {Path: "reqs/c.md", Explanation: "z"}}, "reqs/c.md is not an ask file"},
	} {
		rep := fullReview().FullParts()
		rep.AskFileNotes = tc.notes
		if r := s.refused(c, rep); !strings.Contains(string(r.Body), tc.want) {
			t.Errorf("%s: reason %s", name, r.Body)
		}
	}
	s.accepted(c, fullReview().FullParts(both...))
	rr, err := s.st.EpicReview(e.ID)
	if err != nil || rr.Commit != "ffff0009" || len(rr.Parts) != 6 || len(rr.AskNotes) != 2 {
		t.Fatalf("review %+v %v", rr, err)
	}
	for i, k := range []string{"changes", "tried", "found", "fixed", "left", "check_yourself"} {
		if rr.Parts[i].Key != k {
			t.Errorf("part %d is %s, want %s", i, rr.Parts[i].Key, k)
		}
	}
	if rr.Parts[0].Text != "it adds the snake" || rr.AskNotes["reqs/b.md"] != "explains reqs/b.md" {
		t.Errorf("texts %+v %v", rr.Parts, rr.AskNotes)
	}
}

// failedReviewSetup builds an epic whose builds are done and claims its
// review, with the given attempt limit.
func failedReviewSetup(t *testing.T, limit int) (planSetup, store.Epic, *fakeworker.Claim) {
	s := newPlanSetup(t, 0)
	s.st.SetLimits(15, limit, 30)
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("1e1e000"+itoa(int64(i))))
	}
	return s, e, s.claimReview()
}

func TestReviewFailedAtLimit(t *testing.T) {
	t.Run("T30: a review failed at its limit reaches the human's page not reviewed", func(t *testing.T) {
		s, e, c := failedReviewSetup(t, 1)
		s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "SUMMARYMARK claude broke"})
		rv := s.tasksOf(e.ID, store.KindReview)
		if len(rv) != 1 || rv[0].State != store.TaskFailed {
			t.Fatalf("review tasks %+v", rv)
		}
		got := s.epic(e.ID)
		if got.State != store.EpicReview || !strings.HasPrefix(got.NotReviewed, "review failed: ") || !strings.Contains(got.NotReviewed, "SUMMARYMARK") {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "Not reviewed") || !strings.Contains(body, "SUMMARYMARK") {
			t.Errorf("the page lacks the not-reviewed note")
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"1e1e0002"}})
		if got := s.epic(e.ID); got.State != store.EpicAccepted {
			t.Fatalf("epic %s after accept", got.State)
		}
		if n := len(s.tasksOf(e.ID, store.KindMerge)); n != 1 {
			t.Errorf("%d merge tasks", n)
		}
	})
	t.Run("limit 2 retries the review", func(t *testing.T) {
		s, e, c := failedReviewSetup(t, 2)
		s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "once"})
		rv := s.tasksOf(e.ID, store.KindReview)
		if got := s.epic(e.ID); got.State != store.EpicActive || len(rv) != 1 || rv[0].State != store.TaskReady {
			t.Fatalf("epic %s, reviews %+v", got.State, rv)
		}
	})
	t.Run("an expired lease at the limit", func(t *testing.T) {
		s, e, _ := failedReviewSetup(t, 1)
		s.clk.Advance(16 * time.Minute)
		s.srv.Sweep()
		if got := s.epic(e.ID); got.State != store.EpicReview || got.NotReviewed != "review failed: lease expired" {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
	})
	t.Run("send back after a failed review, and refused retry", func(t *testing.T) {
		s, e, c := failedReviewSetup(t, 1)
		s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "boom"})
		id := s.tasksOf(e.ID, store.KindReview)[0].ID
		if err := s.st.Retry(id, "user:1"); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("retry: %v", err)
		}
		if task := s.task(id); task.State != store.TaskFailed {
			t.Fatalf("task %s after refused retry", task.State)
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"again"}})
		if task := s.task(id); task.State != store.TaskCancelled {
			t.Fatalf("failed review is %s after send back", task.State)
		}
		s.accepted(s.claimNew("split"), splitReport())
		s.accepted(s.claimNew("check"), passReport())
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("2e2e000"+itoa(int64(i))))
		}
		var ready int
		for _, r := range s.tasksOf(e.ID, store.KindReview) {
			if r.State == store.TaskReady {
				ready++
			}
		}
		if ready != 1 {
			t.Errorf("%d ready review tasks after the new builds", ready)
		}
	})
}

// The human skips a review that is waiting or running (R8).
func TestSkipReview(t *testing.T) {
	skipPath := func(e store.Epic) string { return "/epics/" + itoa(e.ID) + "/skip-review" }
	finish := func(t *testing.T, s planSetup, e store.Epic) {
		t.Helper()
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(strings.ToLower(body), "not reviewed") || !strings.Contains(body, "skipped by the human") {
			t.Errorf("the epic page does not say it was skipped by the human")
		}
		before := len(s.tasksOf(e.ID, store.KindMerge))
		s.accept(e, "ccdd0002")
		if n := len(s.tasksOf(e.ID, store.KindMerge)); before != 0 || n != 1 {
			t.Errorf("merge tasks before %d, after %d", before, n)
		}
	}
	build := func(s planSetup) store.Epic {
		e, _ := s.activeEpic("Snake")
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("ccdd000"+itoa(int64(i))))
		}
		return e
	}

	t.Run("T37: skipping a running review", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := build(s)
		c := s.claimReview()
		s.mustPost(skipPath(e), url.Values{})
		got := s.epic(e.ID)
		if got.State != store.EpicReview || got.NotReviewed != "skipped by the human" {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		r, err := s.wk.Report(c.RunID, fullReview())
		if err != nil || r.Status == 200 {
			t.Fatalf("late report accepted: %v %v", r, err)
		}
		got = s.epic(e.ID)
		if got.State != store.EpicReview || got.NotReviewed != "skipped by the human" {
			t.Fatalf("after the late report: epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		if rv, err := s.st.EpicReview(e.ID); err != nil || len(rv.Tried) != 0 {
			t.Errorf("a review report was stored: %+v %v", rv, err)
		}
		finish(t, s, e)
	})

	t.Run("T38: skipping a review nobody has claimed", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := build(s)
		s.mustPost(skipPath(e), url.Values{})
		if got := s.epic(e.ID); got.State != store.EpicReview || got.NotReviewed != "skipped by the human" {
			t.Fatalf("epic %s, not reviewed %q", got.State, got.NotReviewed)
		}
		c, r, err := s.wk.ClaimKinds(0, append([]string{"review"}, buildKinds...), "", "")
		if err != nil || c != nil {
			t.Fatalf("claim after the skip: %+v %v %v", c, r, err)
		}
		finish(t, s, e)
	})

	t.Run("the skip button shows only with an open review", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		if strings.Contains(s.get("/epics/"+itoa(e.ID)).Body.String(), skipPath(e)) {
			t.Error("skip button without a review task")
		}
		if w := s.post(skipPath(e), url.Values{}); w.Code != http.StatusConflict {
			t.Errorf("skip without a review = %d", w.Code)
		}
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("ccdd000"+itoa(int64(i))))
		}
		if !strings.Contains(s.get("/epics/"+itoa(e.ID)).Body.String(), `action="`+skipPath(e)+`"`) {
			t.Error("no skip button with a ready review")
		}
		s.mustPost(skipPath(e), url.Values{})
		if strings.Contains(s.get("/epics/"+itoa(e.ID)).Body.String(), skipPath(e)) {
			t.Error("skip button in review")
		}
		if w := s.post(skipPath(e), url.Values{}); w.Code != http.StatusConflict {
			t.Errorf("second skip = %d", w.Code)
		}
		if got := s.epic(e.ID); got.State != store.EpicReview {
			t.Errorf("epic %s", got.State)
		}
	})
}
