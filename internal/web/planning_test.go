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

func TestB7_StartPlanning(t *testing.T) {
	s := newPlanSetup(t, 0)
	if _, err := s.st.SaveDraft(s.pid, store.RequirementInput{Title: "Only a draft", Text: "x", Priority: 3}, "user:1"); err != nil {
		t.Fatal(err)
	}
	r2, r3, r4 := s.approve("Two"), s.approve("Three"), s.approve("Four")
	s.propose(epicFor("Four", r4)) // R4 is now in work
	if p := s.requirement(s.pid, r4).Progress; p != store.ProgressInWork {
		t.Fatalf("R4 is %s, want in work", p)
	}

	s.choose(itoa(s.pid), "epics")
	page := s.get("/epics").Body.String()
	if !strings.Contains(page, `value="2" checked`) || !strings.Contains(page, `value="3" checked`) || strings.Contains(page, `name="requirement" value="4"`) || strings.Contains(page, `name="requirement" value="1"`) {
		t.Fatalf("the planning form should offer R2 and R3, checked, and not R1 or R4")
	}
	if w := s.startPlan(); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("planning with nothing picked = %d", w.Code)
	}
	if w := s.startPlan(r4); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("planning an in-work requirement = %d", w.Code)
	}
	if w := s.startPlan(r2, r3); w.Code != http.StatusSeeOther {
		t.Fatalf("start planning = %d %s", w.Code, w.Body.String())
	}
	if w := s.startPlan(r2); w.Code != http.StatusConflict {
		t.Fatalf("second start = %d, want 409", w.Code)
	}
	c := s.claim("plan")
	nums, _ := s.st.PlanRequirements(c.TaskID)
	if len(nums) != 2 || nums[0] != r2 || nums[1] != r3 {
		t.Fatalf("plan holds %v, want R2 and R3", nums)
	}
}

func TestB8_PlanClaimHoldsEverything(t *testing.T) {
	s := newPlanSetup(t, 0)
	r1, r2 := s.approve("One"), s.approve("Two")
	es := s.propose(epicFor("First try", r1))
	s.mustPost("/epics/"+itoa(es[0].ID)+"/reject", url.Values{"feedback": {"Too big, split it."}})
	s.startPlan(r1)
	c := s.claim("plan")
	var p struct {
		ToPlan []struct {
			Number   int64 `json:"number"`
			Versions []struct {
				State string            `json:"state"`
				Tests []fakeworker.Test `json:"tests"`
			} `json:"versions"`
			CurrentResults []string `json:"current_results"`
		} `json:"requirements_to_plan"`
		Others []struct {
			Number int64 `json:"number"`
		} `json:"other_requirements"`
		Epics []struct {
			Number int64  `json:"number"`
			State  string `json:"state"`
		} `json:"epics"`
		Rejected []struct {
			Feedback string `json:"feedback"`
		} `json:"rejected_epics"`
	}
	if err := json.Unmarshal(c.Plan, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.ToPlan) != 1 || p.ToPlan[0].Number != r1 || len(p.ToPlan[0].Versions) != 1 || p.ToPlan[0].Versions[0].State != "approved" ||
		len(p.ToPlan[0].Versions[0].Tests) != 1 || p.ToPlan[0].CurrentResults == nil {
		t.Fatalf("requirements to plan: %s", c.Plan)
	}
	if len(p.Others) != 1 || p.Others[0].Number != r2 {
		t.Fatalf("other requirements: %s", c.Plan)
	}
	if len(p.Epics) != 1 || p.Epics[0].State != "rejected" || len(p.Rejected) != 1 || p.Rejected[0].Feedback != "Too big, split it." {
		t.Fatalf("epics and feedback: %s", c.Plan)
	}
}

func TestB9_PlanMustCoverEveryRequirement(t *testing.T) {
	s := newPlanSetup(t, 0)
	r1, r2 := s.approve("One"), s.approve("Two")
	s.startPlan(r1, r2)
	c := s.claim("plan")
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{epicFor("One", r1)}})
	if len(s.epics()) != 0 {
		t.Fatal("a refused plan created epics")
	}
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: []fakeworker.Epic{epicFor("One", r1)},
		NotCovered: []fakeworker.NotCovered{{Requirement: r2, Reason: "It is unclear what Two means."}}})
	es := s.epics()
	if len(es) != 1 || es[0].State != store.EpicProposed {
		t.Fatalf("epics: %+v", es)
	}
	if page := s.get("/projects/" + itoa(s.pid) + "/requirements/" + itoa(r2)).Body.String(); !strings.Contains(page, "It is unclear what Two means.") {
		t.Fatal("the reason why not is not shown on R2")
	}
}

func TestB9_PlanEpicsMeetTQ27AndTQ46(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.startPlan(1)
	c := s.claim("plan")
	bad := epicFor("One", 1)
	bad.TestNote = ""
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "x", Epics: []fakeworker.Epic{bad}})
	a, b := epicFor("A", 1), epicFor("B", 1)
	a.Key, b.Key = "A", "B"
	a.DependsOn, b.DependsOn = []string{"B"}, []string{"A"}
	s.refused(c, fakeworker.Report{Outcome: "success", Summary: "x", Epics: []fakeworker.Epic{a, b}})
	b.DependsOn = nil
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "x", Epics: []fakeworker.Epic{a, b}})
	es := s.epics()
	if len(es) != 2 || len(es[0].DependsOn) != 1 || es[0].DependsOn[0].ID != es[1].ID {
		t.Fatalf("epic A should depend on B: %+v", es)
	}
}

// RQ-5, as decided for this slice: epics link to the version the plan
// claim gave, and are marked at once if a newer one was approved since.
func TestRQ5_PlanLinksTheVersionItWasGiven(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.startPlan(1)
	c := s.claim("plan")
	if _, err := s.st.SaveDraft(s.pid, store.RequirementInput{Number: 1, Title: "Requirement v2", Text: "new", Priority: 3,
		Tests: []store.TestInput{{Number: 1, Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}, "user:1"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.ApproveDraft(s.pid, 1, "user:1"); err != nil {
		t.Fatal(err)
	}
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "x", Epics: []fakeworker.Epic{epicFor("One", 1)}})
	e := s.epics()[0]
	if len(e.Requirements) != 1 || e.Requirements[0].Version != 1 || !e.RequirementChanged() {
		t.Fatalf("epic should link version 1 and be marked: %+v", e.Requirements)
	}
	if p := s.requirement(s.pid, 1).Progress; p != store.ProgressUncovered {
		t.Fatalf("R1 v2 is %s, want uncovered", p)
	}
	if page := s.get("/epics/" + itoa(e.ID)).Body.String(); !strings.Contains(page, "requirement changed") {
		t.Fatal("epic page does not say requirement changed")
	}
}

func TestB5_EpicCarriesOnMarkedRequirementChanged(t *testing.T) {
	s := newPlanSetup(t, 0)
	e := s.approvedEpic("Saves")
	if p := s.requirement(s.pid, 1).Progress; p != store.ProgressInWork {
		t.Fatalf("progress %s, want in work", p)
	}
	if _, err := s.st.SaveDraft(s.pid, store.RequirementInput{Number: 1, Title: "Saves v2", Text: "new", Priority: 3,
		Tests: []store.TestInput{{Number: 1, Title: "t", How: "h", Expected: "e", Kind: "automatic"}}}, "user:1"); err != nil {
		t.Fatal(err)
	}
	if p := s.requirement(s.pid, 1).Progress; p != store.ProgressInWork {
		t.Fatalf("before approval: %s, want in work", p)
	}
	s.st.ApproveDraft(s.pid, 1, "user:1")
	if p := s.requirement(s.pid, 1).Progress; p != store.ProgressUncovered {
		t.Fatalf("after approval: %s, want uncovered", p)
	}
	if !s.epic(e.ID).RequirementChanged() {
		t.Fatal("epic not marked requirement changed")
	}
	s.claim("split") // it carries on
}

func TestB16_NeedsYouHoldsEpics(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.propose(epicFor("Visible goal", 1))
	page := s.get("/").Body.String()
	if !strings.Contains(page, "Visible goal") || !strings.Contains(page, "proposed") {
		t.Fatal("a proposed epic is not in Needs you")
	}
}

func TestB26_ManyUncoveredRequirementsWait(t *testing.T) {
	s := newPlanSetup(t, 100)
	reqs, _ := s.st.Requirements(s.pid)
	for _, r := range reqs {
		if r.Progress != store.ProgressUncovered {
			t.Fatalf("R%d is %s", r.Number, r.Progress)
		}
	}
	if page := s.get("/").Body.String(); strings.Contains(page, "Requirement text") || strings.Contains(page, `href="/projects/`+itoa(s.pid)+`/requirements/1"`) {
		t.Fatal("uncovered requirements show in Needs you")
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/plan", url.Values{"requirement": {"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}})
	c := s.claim("plan")
	if nums, _ := s.st.PlanRequirements(c.TaskID); len(nums) != 10 {
		t.Fatalf("plan holds %d requirements, want 10", len(nums))
	}
}

func TestA58_ClaimOnlyTheKindsAsked(t *testing.T) {
	s := newPlanSetup(t, 0)
	s.approvedEpic("First")
	c := s.claim("split")
	s.accepted(c, splitReport()) // a check task is ready now
	s.startPlan(s.approve("Second"))

	if c, r, _ := s.wk.Claim(0); c != nil || r.Status != http.StatusNoContent {
		t.Fatalf("a claim without kinds got %v", r)
	}
	until := testStart.Add(3 * 24 * time.Hour).Format(time.RFC3339)
	if c, r, _ := s.wk.ClaimKinds(0, []string{"write"}, "ahead of the weekly pace", until); c != nil || r.Status != http.StatusNoContent {
		t.Fatalf("a write-only claim got %v", r)
	}
	page := s.get("/workers").Body.String()
	if !strings.Contains(page, "ahead of the weekly pace") || !strings.Contains(page, "2026-12-04") {
		t.Fatal("the workers page does not show why and until when")
	}
	page = s.get("/workers/" + itoa(s.wid)).Body.String()
	if !strings.Contains(page, "ahead of the weekly pace") || !strings.Contains(page, "2026-12-04") {
		t.Fatal("the worker's own page does not show why and until when")
	}
	c, r, _ := s.wk.ClaimKinds(0, []string{"plan", "check"}, "", "")
	if c == nil || c.Kind != "plan" {
		t.Fatalf("plan and check claim got %v", r)
	}
	if !strings.Contains(s.get("/workers").Body.String(), "plan,check") {
		t.Fatal("the workers page does not show the kinds")
	}
	if page := s.get("/workers/" + itoa(s.wid)).Body.String(); !strings.Contains(page, "plan,check") || strings.Contains(page, "ahead of the weekly pace") {
		t.Fatal("the worker's own page does not show the new kinds, or still shows the old reason")
	}
}

func TestA10_PlanningKindsOrder(t *testing.T) {
	s := newPlanSetup(t, 0)
	e1 := s.approvedEpic("Low")
	s.accepted(s.claim("split"), splitReport()) // E1 has a ready check
	s.approvedEpic("Split waits")               // E2 has a ready split
	s.startPlan(s.approve("Plan me"))
	_ = e1
	for _, want := range []string{"plan", "check", "split"} {
		c := s.claim(want)
		switch want {
		case "plan":
			s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "x", Epics: []fakeworker.Epic{epicFor("P", 3)}})
		case "check":
			s.accepted(c, blockReport("needs more"))
		case "split":
			s.accepted(c, splitReport())
		}
	}
}

func TestA15_PlanningKindsFailureReport(t *testing.T) {
	s := newPlanSetup(t, 1)
	s.startPlan(1)
	c := s.claim("plan")
	s.refused(c, fakeworker.Report{Outcome: "failure", Summary: "x", Epics: []fakeworker.Epic{epicFor("One", 1)}})
	s.refused(c, fakeworker.Report{Outcome: "failure"})
	s.accepted(c, fakeworker.Report{Outcome: "failure", Summary: "could not read the repo"})
	if task := s.task(c.TaskID); task.State != store.TaskReady || task.FailedAttempts != 1 {
		t.Fatalf("task %+v", task)
	}
}

// The write reply keeps the shape the released worker reads.
func TestTQ62_WriteClaimShapeIsUnchanged(t *testing.T) {
	s := newWriteSetup(t)
	_, r, _ := s.wk.Claim(0)
	var m map[string]any
	json.Unmarshal(r.Body, &m)
	want := map[string]bool{"kind": true, "task_id": true, "run_id": true, "lease_end": true, "project": true, "earlier_runs": true, "write": true, "limits": true}
	for k := range m {
		if !want[k] {
			t.Fatalf("write claim has new key %q", k)
		}
	}
	if len(m) != len(want) {
		t.Fatalf("write claim keys: %v", m)
	}
	proj := m["project"].(map[string]any)
	if len(proj) != 5 {
		t.Fatalf("project keys changed: %v", proj)
	}
}
