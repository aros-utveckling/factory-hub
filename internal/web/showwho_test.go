package web

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// whenText is how the pages show a time.
func whenText(t time.Time) string {
	return t.In(time.FixedZone("CET", 3600)).Format("2006-01-02 15:04 MST")
}

// stepTimes are the times the steps of one project's walk happened.
type stepTimes struct{ approved, planned, proposal, files, accepted, release time.Time }

// walk takes a requirement through approval, planning, an epic that changes
// two protected files, and a release, with the clock one hour further at
// each step. With auto the project has all six steps ticked and the first
// release, which is always the human's, was made before. Every step the
// project does itself happens at the time of the event that triggers it.
func walk(t *testing.T, auto bool) (planSetup, store.Epic, int64, stepTimes) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), passing(1)...)
	s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.2"}})
	s.releaseDone(releasedOK)
	var tm stepTimes
	step := func() time.Time { s.clk.Advance(time.Hour); return s.clk.Now() }
	// A worker's draft is approved by the setting, or by the human.
	tm.approved = step()
	n, err := s.st.SaveDraft(s.pid, store.RequirementInput{Title: "Menu", Text: "menu text", Priority: 3,
		Tests: []store.TestInput{{Title: "Check Menu", How: "run it", Expected: "it works", Kind: "automatic"}}}, store.WorkerActor(s.wid))
	if err != nil {
		t.Fatal(err)
	}
	if auto {
		s.tickAllSix() // the saved draft is approved and planning starts at once
	}
	if !auto {
		tm.approved = step()
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/approve", nil)
		tm.planned = step()
		s.startPlan(n)
	} else {
		tm.planned = tm.approved
	}
	tm.proposal = step()
	c := s.claim("plan")
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{epicFor("Menu", n)}})
	e := s.epics()[len(s.epics())-1]
	if !auto {
		s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)
	}
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	for i := 0; i < 2; i++ {
		s.accepted(s.claimBuild(), done(fmt.Sprintf("b%d00%d", e.ID, i)))
	}
	last := done(fmt.Sprintf("b%d009", e.ID))
	last.AskFiles = []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+DIFF-A"}, {Path: "reqs/b.md", Diff: "+DIFF-B"}}
	s.accepted(s.claimBuild(), last)
	tm.accepted = step()
	s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
	if !auto {
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {last.Commit}, "ask_ok": {last.Commit}, "ask_file": {"reqs/a.md", "reqs/b.md"}})
	}
	tm.files = tm.accepted
	if got := s.epic(e.ID); got.State != store.EpicAccepted {
		t.Fatalf("epic is %s, want accepted", got.State)
	}
	s.accepted(s.claimNew("merge"), merged(sha('b')))
	tm.release = step()
	s.testedAt(sha('b'), passing(2)...)
	if !auto {
		s.mustPost("/projects/"+itoa(s.pid)+"/release", url.Values{"commit": {sha('b')}, "version": {"0.6.0"}})
	}
	s.releaseDone(releasedOK)
	return s, s.epic(e.ID), n, tm
}

// section is the page text from a heading to the end of its card.
func section(t *testing.T, body, heading string) string {
	t.Helper()
	i := strings.Index(body, "<h2>"+heading+"</h2>")
	if i < 0 {
		t.Fatalf("no %q card:\n%s", heading, body)
	}
	rest := body[i:]
	if j := strings.Index(rest, "</ul>"); j >= 0 {
		return rest[:j]
	}
	return rest
}

// R52: the pages tell the project's setting from the human.
func TestShowWho(t *testing.T) {
	t.Run("T173: automatic and human are shown differently", func(t *testing.T) {
		for _, auto := range []bool{true, false} {
			s, e, n, tm := walk(t, auto)
			who := store.SettingName
			if !auto {
				who = "alice@example.com"
			}
			wordsOf := func(a string) string { return a }
			_ = wordsOf
			req := s.get("/projects/" + itoa(s.pid) + "/requirements/" + itoa(n)).Body.String()
			epic := s.get("/epics/" + itoa(e.ID)).Body.String()
			rel := s.get("/release").Body.String()
			// Requirement page: the approval, then who started planning.
			wantIn(t, auto, req, "Approved "+whenText(tm.approved)+" by "+who)
			workerWho := who
			wantIn(t, auto, req, "planning started "+whenText(tm.planned)+" by "+workerWho)
			// Epic page: the decisions.
			dec := section(t, epic, "Decisions")
			last := fmt.Sprintf("b%d009", e.ID)
			wantIn(t, auto, dec, "<li>proposal approved · "+whenText(tm.proposal)+" · "+who+"</li>")
			wantIn(t, auto, dec, `<li>protected files approved (commit <code class="wrap">`+last+`</code>) · `+whenText(tm.files)+" · "+who+"</li>")
			wantIn(t, auto, dec, `<li>result accepted (commit <code class="wrap">`+last+`</code>) · `+whenText(tm.accepted)+" · "+who+"</li>")
			if !auto {
				// The human made each entry in a project with no step ticked.
				for _, body := range []string{req, epic, rel} {
					if strings.Contains(body, "project setting") || strings.Contains(body, "started automatically") {
						t.Errorf("a page of the project with no step says automatic")
					}
				}
			}
			// Release page: the release entry has its own who and when.
			if auto {
				wantIn(t, true, rel, "started automatically "+whenText(tm.release)+" by the project setting")
				task := s.get("/tasks/" + itoa(s.releases()[0].TaskID)).Body.String()
				wantIn(t, true, task, "started automatically "+whenText(tm.release)+" by the project setting")
				wantIn(t, true, task, store.SettingName)
			} else {
				wantIn(t, true, rel, "pressed "+whenText(tm.release)+" by "+who)
			}
		}
	})
}

// wantIn checks that text is in body; for the project with no steps the
// human's name stands in the same place.
func wantIn(t *testing.T, _ bool, body, text string) {
	t.Helper()
	if !strings.Contains(body, text) {
		t.Errorf("missing %q in:\n%s", text, body)
	}
}

func (s planSetup) names() map[string]string {
	s.t.Helper()
	m, err := s.st.ActorNames()
	if err != nil {
		s.t.Fatal(err)
	}
	return m
}

// decisions returns the epic's decisions as "what who" lines.
func (s planSetup) decisions(e store.Epic) []store.EpicDecision {
	s.t.Helper()
	d, err := s.st.EpicDecisions(e.ID)
	if err != nil {
		s.t.Fatal(err)
	}
	return d
}

func fileEvents(t *testing.T, s planSetup, e store.Epic) []store.EpicEvent {
	t.Helper()
	evs, err := s.st.EpicEvents(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.EpicEvent
	for _, ev := range evs {
		if strings.HasPrefix(ev.Note, "approved protected files for commit") {
			out = append(out, ev)
		}
	}
	return out
}

func TestShowWhoMore(t *testing.T) {
	humanTick := func(last string) url.Values {
		return url.Values{"commit": {last}, "ask_ok": {last}, "ask_file": {"reqs/a.md", "reqs/b.md"}}
	}

	t.Run("the setting approves the files and the human accepts", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		s.setSteps(store.StepApproveProtected)
		e := s.builtWithAsk("e1e1000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", url.Values{"commit": {"e1e10009"}})
		d := s.decisions(e)
		if len(d) != 3 || d[1].What != store.DecisionFiles || d[1].Who != store.SettingActor || d[2].What != store.DecisionAccepted || d[2].Who == store.SettingActor || d[2].Who == "" {
			t.Fatalf("decisions: %+v", d)
		}
		dec := section(t, s.page(e), "Decisions")
		if !strings.Contains(dec, "protected files approved") || strings.Count(dec, store.SettingName) != 1 || !strings.Contains(dec, "alice@example.com") {
			t.Errorf("page:\n%s", dec)
		}
	})

	t.Run("the human's tick is an event with the commit, and no files means none", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("e2e2000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", humanTick("e2e20009"))
		evs := fileEvents(t, s, e)
		if len(evs) != 1 || evs[0].Who == store.SettingActor || !strings.Contains(evs[0].Note, "e2e20009: reqs/a.md, reqs/b.md") {
			t.Fatalf("file events: %+v", evs)
		}
		s2 := newPlanSetup(t, 0)
		e2, last := s2.builtEpic("Plain")
		s2.accept(e2, last)
		if got := fileEvents(t, s2, e2); len(got) != 0 {
			t.Fatalf("an epic without protected files has file events: %+v", got)
		}
		if d := s2.decisions(e2); len(d) != 2 || d[0].What != store.DecisionProposal || d[1].What != store.DecisionAccepted {
			t.Fatalf("decisions: %+v", d)
		}
	})

	t.Run("two acceptances after a send back, and the send back is no approval", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e, last := s.builtEpic("Snake")
		s.accept(e, last)
		why := "Back to review"
		s.accepted(s.claimNew("merge"), fakeworker.Report{Outcome: "success", Summary: why, Commit: "aaaa0002",
			Review: &fakeworker.Review{Reason: why, AskFiles: []fakeworker.AskFile{{Path: "reqs/a.md", Diff: "+x"}}}})
		s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"again"}})
		if st := s.epic(e.ID).State; st != store.EpicApproved {
			t.Fatalf("after the send back: %s", st)
		}
		s.finishCycle(e)
		last2 := "beef002"
		s.accept(e, last2)
		d := s.decisions(e)
		var kinds []string
		for _, x := range d {
			kinds = append(kinds, x.What)
		}
		want := []string{store.DecisionProposal, store.DecisionAccepted, store.DecisionAccepted}
		if strings.Join(kinds, ",") != strings.Join(want, ",") {
			t.Fatalf("decisions: %v, want %v", kinds, want)
		}
		if d[1].Commit != last || d[2].Commit != last2 {
			t.Errorf("commits: %+v", d)
		}
	})

	t.Run("an older epic without a file event still shows who approved the files", func(t *testing.T) {
		s := newPlanSetup(t, 0)
		e := s.builtWithAsk("e3e3000")
		s.accepted(s.claimReview(), fullReview().FullParts("reqs/a.md", "reqs/b.md"))
		s.mustPost("/epics/"+itoa(e.ID)+"/accept", humanTick("e3e30009"))
		if _, err := s.st.DB().Exec(`DELETE FROM epic_events WHERE note LIKE 'approved protected files%'`); err != nil {
			t.Fatal(err)
		}
		d := s.decisions(e)
		if len(d) != 3 || d[1].What != store.DecisionFiles || d[1].Commit != "e3e30009" || d[1].Who != d[2].Who || d[1].At != d[2].At || d[1].Who == store.SettingActor {
			t.Fatalf("decisions: %+v", d)
		}
	})
}
