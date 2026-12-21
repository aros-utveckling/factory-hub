package web

import (
	"html"
	"net/url"
	"strings"
	"testing"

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
	if got := s.epic(e.ID); got.State != store.EpicReview {
		t.Fatalf("epic %s after its review", got.State)
	}
	rr, err := s.st.EpicReview(e.ID)
	if err != nil || len(rr.Findings) != 3 || len(rr.Tried) != 6 {
		t.Fatalf("review %+v %v", rr, err)
	}
	if f := rr.Findings; f[0].Severity != "blocking" || f[1].Severity != "minor" || !f[1].Downgraded || f[2].Downgraded {
		t.Errorf("findings %+v", f)
	}
	if h := s.get("/").Body.String(); !strings.Contains(h, "built: accept or send back") {
		t.Error("the reviewed epic is not in Needs you")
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
		{Severity: "blocking", Text: "FINDING-ONE", Proof: &fakeworker.ReviewProof{Command: "CMD-ONE", Result: "RESULT-ONE"}},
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
