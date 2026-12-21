package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// builtWithAsk builds an epic with two ask files and reports a review.
func (s planSetup) builtWithAsk(tag string) store.Epic {
	e, _ := s.activeEpic("Snake")
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done(tag+itoa(int64(i))))
	}
	last := done(tag + "9")
	last.AskFiles = []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+DIFF-A"}, {Path: "reqs/b.md", Diff: "+DIFF-B"}}
	s.accepted(s.claimBuild(), last)
	return e
}

// R7: the summary page.
func TestReviewSummaryPage(t *testing.T) {
	t.Run("T26: summary parts in order at the top", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, _ := s.activeEpic("Snake")
		for i := 0; i < 3; i++ {
			s.accepted(s.claimBuild(), done("d00d000"+itoa(int64(i))))
		}
		rep := fullReview()
		rep.Changes, rep.Found, rep.Fixed, rep.Left, rep.CheckYourself = "TXT-CHANGES", "TXT-FOUND", "TXT-FIXED", "TXT-LEFT", "TXT-CHECK"
		s.accepted(s.claimReview(), rep)
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		rr, _ := s.st.EpicReview(e.ID)
		pos := -1
		for _, w := range []string{"TXT-CHANGES", rr.Tried[0].Text, "TXT-FOUND", "TXT-FIXED", "TXT-LEFT", "TXT-CHECK"} {
			i := strings.Index(body, w)
			if i < 0 || i < pos {
				t.Fatalf("%q at %d after %d", w, i, pos)
			}
			pos = i
		}
		for _, w := range []string{"Ready for your review", "Build work", `<h2>Tasks</h2>`} {
			if i := strings.Index(body, w); i >= 0 && i < pos {
				t.Errorf("%q comes before the summary", w)
			}
		}
		if strings.Index(body, "Ready for your review") < strings.Index(body, "Reviewer&#39;s summary") {
			t.Error("the summary is not first")
		}
	})

	t.Run("T27: each ask file is explained", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("e0e0000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		ia, ib := strings.Index(body, "explains reqs/a.md"), strings.Index(body, "explains reqs/b.md")
		ta := strings.Index(body, `name="ask_file" value="reqs/a.md"`)
		tb := strings.Index(body, `name="ask_file" value="reqs/b.md"`)
		if ia < 0 || ib < 0 || ta < 0 || tb < 0 {
			t.Fatalf("page lacks notes or ticks: %d %d %d %d", ia, ib, ta, tb)
		}
		if !(ia < ta && ta < ib && ib < tb) {
			t.Errorf("order: %d %d %d %d", ia, ta, ib, tb)
		}
		if !strings.Contains(body, `name="ask_ok"`) {
			t.Error("no ask_ok tick")
		}
	})

	t.Run("T36: the page shows the reviewed commit", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("f1f1000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "Reviewed commit <code") || !strings.Contains(body, "f1f10009") || strings.Contains(body, "was not reviewed") {
			t.Fatalf("first page:\n%s", body)
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"f1f10009"}, "ask_ok": {"f1f10009"}})
		why := "Back to review: the ask files are not as you approved them."
		s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "mmmm0001",
			Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+x"}}}})
		body = s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "Reviewed commit <code class=\"wrap\">f1f10009") || !strings.Contains(body, "The newest commit <code class=\"wrap\">mmmm0001</code> was not reviewed.") {
			t.Fatalf("second page:\n%s", body)
		}
	})
}
