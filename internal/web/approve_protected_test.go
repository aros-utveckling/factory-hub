package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func (s planSetup) setSteps(steps ...string) {
	s.t.Helper()
	if err := s.st.SetAutoSteps(s.pid, steps, "user:1"); err != nil {
		s.t.Fatal(err)
	}
}

// R50: the setting approves protected files when the human accepts.
func TestApproveProtectedBySetting(t *testing.T) {
	t.Run("T166: the human accepts without ticking files", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.setSteps(store.StepApproveProtected)
		e := s.builtWithAsk("d1d1000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		last := "d1d10009"
		body := s.get("/epics/" + itoa(e.ID)).Body.String()
		if strings.Contains(body, `name="ask_file"`) || strings.Contains(body, `name="ask_ok"`) || strings.Contains(body, "data-approve-all") || strings.Contains(body, "approve-all.js") {
			t.Fatal("page asks for a tick")
		}
		for _, w := range []string{"DIFF-A", "DIFF-B", "explains reqs/a.md", "explains reqs/b.md", "setting approves"} {
			if !strings.Contains(body, w) {
				t.Errorf("missing %q", w)
			}
		}
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}})
		if s.epic(e.ID).State != store.EpicAccepted {
			t.Fatal("not accepted")
		}
		body = s.get("/epics/" + itoa(e.ID)).Body.String()
		if !strings.Contains(body, "DIFF-A") || !strings.Contains(body, "explains reqs/b.md") || strings.Contains(body, `name="ask_file"`) {
			t.Error("accepted page lacks files")
		}
		if !strings.Contains(body, "project setting") || !strings.Contains(body, "reqs/a.md, reqs/b.md") {
			t.Error("history lacks the setting's approval")
		}
		m := decode(t, s.claimNew("merge").Merge)
		if m["ask_approved_commit"] != last {
			t.Fatalf("merge claim: %v", m)
		}
		s.accepted(s.claimNew("merge"), merged("ffff0002"))
	})

	t.Run("the setting changed after the page was opened", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("d2d2000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		last := "d2d20009"
		s.setSteps(store.StepApproveProtected) // on after a page with ticks was opened
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last}})
		if s.epic(e.ID).State != store.EpicAccepted {
			t.Fatal("not accepted")
		}

		s2 := newPlanSetup(t, 0)
		s2.setSteps(store.StepApproveProtected)
		e2 := s2.builtWithAsk("d3d3000")
		s2.accepted(s2.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		s2.setSteps() // off after a page without ticks was opened
		if w := s2.post("/epics/"+itoa(e2.ID)+"/accept", url.Values{"commit": {"d3d30009"}}); w.Code != http.StatusConflict {
			t.Fatalf("accept = %d", w.Code)
		}
		if s2.epic(e2.ID).State != store.EpicReview {
			t.Fatal("left review")
		}
	})

	t.Run("an outdated commit is refused with the tick on", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.setSteps(store.StepApproveProtected)
		e := s.builtWithAsk("d4d4000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		if w := s.post("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"c0ffee1"}}); w.Code != http.StatusConflict {
			t.Fatalf("accept = %d", w.Code)
		}
		if s.epic(e.ID).State != store.EpicReview {
			t.Fatal("left review")
		}
	})

	t.Run("an epic without ask files gets no approval entry", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.setSteps(store.StepApproveProtected)
		e, last := s.builtEpic("Snake")
		s.accept(e, last)
		evs, err := s.st.EpicEvents(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Who == store.SettingActor {
				t.Fatalf("entry by setting: %+v", ev)
			}
		}
		if m := decode(t, s.claimNew("merge").Merge); m["ask_approved_commit"] != "" && m["ask_approved_commit"] != nil {
			t.Fatalf("merge claim: %v", m)
		}
	})
}

func TestApproveProtectedSavedWhileLaterStepsRefused(t *testing.T) {
	h := newHarness(t)
	p := h.project("p")
	h.mustPost("/projects/"+itoa(p)+"/automatic-steps", url.Values{"step": {"approve_protected"}})
	if on, _, _ := ticked(t, h.editPage(p)); strings.Join(on, ",") != "approve_protected" {
		t.Fatalf("ticks: %v", on)
	}
	for _, bad := range []string{"accept_epics", "release"} {
		if w := h.post("/projects/"+itoa(p)+"/automatic-steps", url.Values{"step": {"approve_protected", bad}}); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
}
