package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// fiveSteps are the steps the form can save; tag and deploy comes later.
var fiveSteps = []string{"approve_drafts", "start_planning", "approve_epics", "accept_epics", "approve_protected"}

// tickAllSix saves five steps through the form and inserts the sixth
// directly. E4 changes this to use the form. Saving the form afterwards
// removes the row, so call this last.
func (s planSetup) tickAllSix() {
	s.t.Helper()
	s.tick(fiveSteps...)
	if _, err := s.st.DB().Exec(`INSERT INTO auto_steps(project_id, step) VALUES (?, 'release')`, s.pid); err != nil {
		s.t.Fatal(err)
	}
}

func (s planSetup) mergeCount(e store.Epic) int { return len(s.tasksOf(e.ID, store.KindMerge)) }

func (s planSetup) needsYou(e store.Epic) bool {
	return strings.Contains(s.get("/").Body.String(), "/epics/"+itoa(e.ID))
}

func (s planSetup) page(e store.Epic) string { return s.get("/epics/" + itoa(e.ID)).Body.String() }

const notAccepted = "Not accepted automatically"

// R49: the project's setting accepts finished epics.
func TestAutoAccept(t *testing.T) {
	t.Run("a clean review is accepted by the setting with one merge task", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("ab00")
		rep := fullReview()
		rep.ReviewFindings = []fakeworker.ReviewFinding{{Severity: "minor", Text: "small"}}
		s.accepted(s.claimReview(), rep)
		got := s.epic(e.ID)
		if got.State != store.EpicAccepted || got.AcceptedCommit != "ab002" || s.mergeCount(e) != 1 {
			t.Fatalf("epic %s %q, %d merge tasks", got.State, got.AcceptedCommit, s.mergeCount(e))
		}
		if body := s.page(e); !strings.Contains(body, "project setting") || strings.Contains(body, notAccepted) {
			t.Fatal("history lacks the setting")
		}
		m := decode(t, s.claimNew("merge").Merge)
		if m["commit"] != "ab002" {
			t.Fatalf("merge claim %v", m)
		}
	})

	t.Run("the step off accepts nothing and shows no box", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtActive("ac00")
		s.accepted(s.claimReview(), fullReview())
		if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || strings.Contains(s.page(e), notAccepted) {
			t.Fatal("something happened")
		}
	})

	t.Run("a blocking finding left waits and says so", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("ad00")
		one := fullReview()
		one.ReviewFindings = []fakeworker.ReviewFinding{blocking("A")}
		s.accepted(s.claimReview(), one)
		s.accepted(s.claimBuild(), done("ad10"))
		two := fullReview()
		two.ReviewFindings = []fakeworker.ReviewFinding{blocking("B")}
		two.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: false, Note: "no"}}
		s.accepted(s.claimReview(), two)
		if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || !s.needsYou(e) || !strings.Contains(s.page(e), "A blocking finding is left") {
			t.Fatal("not waiting")
		}
	})

	t.Run("an earlier blocking finding judged not solved waits", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("ae00")
		one := fullReview()
		one.ReviewFindings = []fakeworker.ReviewFinding{blocking("A")}
		s.accepted(s.claimReview(), one)
		s.accepted(s.claimBuild(), done("ae10"))
		two := fullReview()
		two.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: false, Note: "still"}}
		s.accepted(s.claimReview(), two)
		if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || !strings.Contains(s.page(e), "A blocking finding is left") {
			t.Fatal("accepted")
		}
	})

	t.Run("a solved earlier finding is accepted", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("af00")
		one := fullReview()
		one.ReviewFindings = []fakeworker.ReviewFinding{blocking("A")}
		s.accepted(s.claimReview(), one)
		s.accepted(s.claimBuild(), done("af10"))
		two := fullReview()
		two.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: true, Note: "ok"}}
		s.accepted(s.claimReview(), two)
		if s.epic(e.ID).State != store.EpicAccepted || s.mergeCount(e) != 1 || s.epic(e.ID).AcceptedCommit != "af10" {
			t.Fatalf("epic %+v", s.epic(e.ID))
		}
	})

	t.Run("a cancelled review waits and says why", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("b100")
		rv := s.tasksOf(e.ID, store.KindReview)
		if len(rv) != 1 {
			t.Fatalf("%d review tasks", len(rv))
		}
		s.mustPost("/tasks/"+itoa(rv[0].ID)+"/cancel", nil)
		if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || !s.needsYou(e) || !strings.Contains(s.page(e), "review cancelled") || !strings.Contains(s.page(e), notAccepted) {
			t.Fatal("not waiting")
		}
	})

	t.Run("a review skipped by the human waits and says why", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("b200")
		s.mustPost("/epics/"+itoa(e.ID)+"/skip-review", nil)
		if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || !strings.Contains(s.page(e), "skipped by the human") {
			t.Fatal("not waiting")
		}
	})

	t.Run("protected files and a blocking finding are both listed", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtWithAsk("b300")
		rep := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		rep.ReviewFindings = []fakeworker.ReviewFinding{blocking("A")}
		s.accepted(s.claimReview(), rep)
		fx := done("b300f")
		fx.AskFiles = []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+A"}, {Path: "reqs/b.md", Diff: "+B"}}
		s.accepted(s.claimBuild(), fx)
		rep2 := fullReview().FullParts("reqs/a.md", "reqs/b.md")
		rep2.ReviewFindings = []fakeworker.ReviewFinding{blocking("B")}
		rep2.ReviewVerdicts = []fakeworker.ReviewVerdict{{Finding: 1, Solved: true, Note: "ok"}}
		s.accepted(s.claimReview(), rep2)
		body := s.page(e)
		if s.epic(e.ID).State != store.EpicReview || !strings.Contains(body, "A blocking finding is left") || !strings.Contains(body, "Protected files need your approval: reqs/a.md, reqs/b.md") {
			t.Fatalf("reasons missing:\n%s", body)
		}
	})

	t.Run("ticks saved while epics are in review apply at once", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		other := s.project("other")
		e, _ := s.builtEpic("Snake")
		s.mustPost("/projects/"+itoa(other)+"/automatic-steps", url.Values{"step": {"accept_epics"}})
		if s.epic(e.ID).State != store.EpicReview {
			t.Fatal("another project's tick accepted the epic")
		}
		s.tick("accept_epics")
		if s.epic(e.ID).State != store.EpicAccepted || s.mergeCount(e) != 1 {
			t.Fatal("not accepted at once")
		}
		s.tick("accept_epics") // again: nothing new
		s.tick()               // unticking undoes nothing
		if s.epic(e.ID).State != store.EpicAccepted || s.mergeCount(e) != 1 {
			t.Fatal("changed")
		}
		if n := len(s.tasksOf(e.ID, store.KindMerge)); n != 1 {
			t.Fatalf("%d merge tasks", n)
		}
	})

	t.Run("approve protected files saved last accepts the waiting epic", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtWithAsk("b400")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		if s.epic(e.ID).State != store.EpicReview || !strings.Contains(s.page(e), "Protected files need your approval") || !s.needsYou(e) {
			t.Fatal("not waiting")
		}
		s.tick("accept_epics", "approve_protected")
		got := s.epic(e.ID)
		if got.State != store.EpicAccepted || s.mergeCount(e) != 1 || got.AcceptedCommit != "b4009" {
			t.Fatalf("epic %+v", got)
		}
		if m := decode(t, s.claimNew("merge").Merge); m["ask_approved_commit"] != "b4009" {
			t.Fatalf("merge claim %v", m)
		}
	})

	t.Run("a missing review report or reviewed commit waits", func(t *testing.T) {
		for name, stmt := range map[string]string{
			"report": `DELETE FROM review_tried`,
			"commit": `UPDATE tasks SET review_commit = '' WHERE kind = 'review'`,
		} {
			s := newPlanSetup(t, 0)
			e := s.builtActive("b5" + name[:1])
			s.accepted(s.claimReview(), fullReview())
			if _, err := s.st.DB().Exec(stmt); err != nil {
				t.Fatal(err)
			}
			s.tick("accept_epics")
			if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 0 || !strings.Contains(s.page(e), "The epic was not reviewed") {
				t.Fatalf("%s: accepted or no reason:\n%s", name, s.page(e))
			}
		}
	})

	t.Run("T163: sent back by the merge stops", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtActive("b600")
		s.tickAllSix()
		s.accepted(s.claimReview(), fullReview())
		if s.epic(e.ID).State != store.EpicAccepted || s.mergeCount(e) != 1 {
			t.Fatal("not accepted by the setting")
		}
		why := "Back to review: protected files changed on both sides."
		s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0001",
			Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/req-x.md", Diff: "-old\n+both"}}}})
		check := func(when string) {
			t.Helper()
			if s.epic(e.ID).State != store.EpicReview || s.mergeCount(e) != 1 || !s.needsYou(e) {
				t.Fatalf("%s: epic %s, %d merge tasks", when, s.epic(e.ID).State, s.mergeCount(e))
			}
			if body := s.page(e); !strings.Contains(body, "was not reviewed") || !strings.Contains(body, notAccepted) {
				t.Fatalf("%s: page lacks the reason", when)
			}
		}
		check("after the merge report")
		s.tickAllSix()
		check("after the ticks are saved again")
	})

	t.Run("after a send back it needs a new review", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.tick("accept_epics")
		e := s.builtActive("b700")
		s.accepted(s.claimReview(), fullReview())
		if s.epic(e.ID).State != store.EpicAccepted {
			t.Fatal("not accepted")
		}
		why := "Back to review"
		s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0002",
			Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+x"}}}})
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"again"}})
		s.tick("accept_epics")
		if st := s.epic(e.ID).State; st == store.EpicAccepted || s.mergeCount(e) != 1 {
			t.Fatalf("accepted after the send back: %s", st)
		}
	})
}
