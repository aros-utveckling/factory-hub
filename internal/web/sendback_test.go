package web

import (
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// newKinds is what a 0.4.0 worker asks for: every kind, merge included.
var newKinds = []string{"write", "plan", "split", "check", "build", "merge"}

// claimNew claims as a 0.4.0 worker and wants a task of the given kind.
func (s planSetup) claimNew(kind string) *fakeworker.Claim {
	s.t.Helper()
	c, r, err := s.wk.ClaimKinds(0, newKinds, "", "")
	if err != nil || c == nil || c.Kind != kind {
		s.t.Fatalf("claim: want a %s task, got %+v %v %v", kind, c, r, err)
	}
	return c
}

// reviewEpic makes an epic whose first breakdown took two rounds with a
// blocking finding F1 and a minor one F2, and whose three build tasks are
// done, so it is in review.
func (s planSetup) reviewEpic(goal string) store.Epic {
	s.t.Helper()
	e := s.approvedEpic(goal)
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), blockReport("D2 needs a test"))
	s.accepted(s.claim("split"), splitReport(fakeworker.Answer{Finding: 1, Answer: "D2 has one now"}))
	pass := passReport(fakeworker.Verdict{Finding: 1, Solved: yes()})
	pass.Findings = []fakeworker.Finding{{Severity: "minor", About: "D3", Text: "Menu could be nicer"}}
	s.accepted(s.claim("check"), pass)
	for i := 0; i < 3; i++ {
		s.accepted(s.claimBuild(), done("c0ffee"+itoa(int64(i))))
	}
	s.finishReview(e)
	if e = s.epic(e.ID); e.State != store.EpicReview {
		s.t.Fatalf("epic is %s, want review", e.State)
	}
	return e
}

// A60: after a send back the new split and check claims hold the feedback
// and the epic branch, the round is 1 with nothing to answer or judge, a
// check without blocking findings creates only the new tasks, and the
// old rounds are still shown.
func TestA60_SendBackStartsAtRoundOne(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.reviewEpic("Snake")
	if w := s.post("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {" "}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("send back without feedback = %d", w.Code)
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"Make the snake faster."}})
	if e = s.epic(e.ID); e.State != store.EpicApproved || e.Cycle != 2 {
		t.Fatalf("after the send back: %s, cycle %d", e.State, e.Cycle)
	}

	// A worker before 0.4.0 reads only the base branch, so it gets no
	// split task of a sent-back epic.
	if c, _, err := s.wk.ClaimKinds(0, allKinds, "", ""); err != nil || c != nil {
		t.Fatalf("a 0.3.0 claim got %+v %v", c, err)
	}
	for _, kind := range []string{"split", "check"} {
		c := s.claimNew(kind)
		part := c.Split
		if kind == "check" {
			part = c.Check
		}
		m := decode(t, part)
		fb, _ := m["feedback"].([]any)
		if len(fb) != 1 || fb[0] != "Make the snake faster." || m["start_from"] != e.Branch || m["round"] != 1.0 || m["cycle"] != 2.0 {
			t.Errorf("%s claim: feedback %v, start_from %v, round %v, cycle %v", kind, m["feedback"], m["start_from"], m["round"], m["cycle"])
		}
		if m["findings_to_answer"] != nil || m["findings_to_judge"] != nil {
			t.Errorf("%s claim has findings from before the send back: %v %v", kind, m["findings_to_answer"], m["findings_to_judge"])
		}
		if kind == "split" {
			s.accepted(c, splitReport())
		} else {
			s.accepted(c, passReport())
		}
	}
	if e = s.epic(e.ID); e.State != store.EpicActive || e.Total != 6 || e.Finished != 3 {
		t.Fatalf("after the new check: %s, %d of %d finished", e.State, e.Finished, e.Total)
	}
	builds := s.tasksOf(e.ID, store.KindBuild)
	if len(builds) != 6 {
		t.Fatalf("%d build tasks, want the 3 old and 3 new ones", len(builds))
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].ID < builds[j].ID })
	for i, b := range builds {
		if want := 1 + i/3; b.Cycle != want {
			t.Errorf("build task %d is in cycle %d, want %d", b.ID, b.Cycle, want)
		}
	}
	page := s.get("/epics/" + itoa(e.ID)).Body.String()
	for _, want := range []string{"Version 3 · round 1", "Version 2, round 2: before send back 1", "Version 1, round 1: before send back 1",
		"D2 needs a test", "Menu could be nicer", "Make the snake faster.", "round 1 of 5 · cycle 2"} {
		if !strings.Contains(page, want) {
			t.Errorf("epic page lacks %q", want)
		}
	}
}

// A60, with a blocking check after the send back: rounds, findings and
// checks from before it do not count, so the next split answers only the
// new finding, the check judges only it, and the round limit counts
// rounds of this cycle.
func TestA60_RoundsCountWithinTheCycle(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.reviewEpic("Snake")
	if err := s.st.SetRoundLimit(2); err != nil {
		t.Fatal(err)
	}
	s.mustPost("/epics/"+itoa(e.ID)+"/send-back", url.Values{"feedback": {"Faster."}})
	s.accepted(s.claimNew("split"), splitReport())
	s.accepted(s.claimNew("check"), blockReport("D1 is too big"))
	c := s.claimNew("split")
	m := decode(t, c.Split)
	toAnswer, _ := m["findings_to_answer"].([]any)
	if m["round"] != 2.0 || len(toAnswer) != 1 || toAnswer[0].(map[string]any)["text"] != "D1 is too big" {
		t.Fatalf("round %v, findings to answer %v", m["round"], m["findings_to_answer"])
	}
	n := int64(toAnswer[0].(map[string]any)["number"].(float64))
	s.accepted(c, splitReport(fakeworker.Answer{Finding: n, Answer: "split it"}))
	c = s.claimNew("check")
	toJudge, _ := decode(t, c.Check)["findings_to_judge"].([]any)
	if len(toJudge) != 1 || int64(toJudge[0].(map[string]any)["number"].(float64)) != n {
		t.Fatalf("findings to judge %v", toJudge)
	}
	s.accepted(c, blockReport("D3 is unclear", fakeworker.Verdict{Finding: n, Solved: yes()}))
	if e = s.epic(e.ID); !e.AtLimit || e.Round != 2 || e.RoundsAllowed != 2 {
		t.Fatalf("after round 2 of 2 blocked: at limit %v, round %d of %d", e.AtLimit, e.Round, e.RoundsAllowed)
	}
	if open := len(s.tasksOf(e.ID, store.KindSplit)); open != 4 {
		t.Fatalf("%d split tasks, want 4 and no new one at the limit", open)
	}
}
