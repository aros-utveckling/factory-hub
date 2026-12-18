package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// allKinds is what a worker within its pace asks for.
var allKinds = []string{"write", "plan", "split", "check"}

// planSetup is a project with worker W, which takes every kind.
type planSetup struct {
	*harness
	pid, wid int64
	wk       *fakeworker.Worker
}

func newPlanSetup(t *testing.T, approved int) planSetup {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	s := planSetup{harness: h, pid: pid, wid: wid, wk: wk}
	for i := 0; i < approved; i++ {
		s.approve("Requirement")
	}
	return s
}

// approve adds an approved requirement with one automatic test and
// returns its number.
func (s planSetup) approve(title string) int64 {
	s.t.Helper()
	n, err := s.st.SaveDraft(s.pid, store.RequirementInput{Title: title, Text: title + " text", Priority: 3,
		Tests: []store.TestInput{{Title: "Check " + title, How: "run it", Expected: "it works", Kind: "automatic"}}}, "user:1")
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.st.ApproveDraft(s.pid, n, "user:1"); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// claim claims with every kind and wants a task of the given kind.
func (s planSetup) claim(kind string) *fakeworker.Claim {
	s.t.Helper()
	return s.claimBy(s.wk, kind)
}

func (s planSetup) claimBy(wk *fakeworker.Worker, kind string) *fakeworker.Claim {
	s.t.Helper()
	c, r, err := wk.ClaimKinds(0, allKinds, "", "")
	if err != nil || c == nil {
		s.t.Fatalf("claim %s: %v %v", kind, r, err)
	}
	if c.Kind != kind {
		s.t.Fatalf("claim got a %s task, want %s: %s", c.Kind, kind, r.Body)
	}
	return c
}

func (s planSetup) accepted(c *fakeworker.Claim, rep fakeworker.Report) {
	s.t.Helper()
	r, err := s.wk.Report(c.RunID, rep)
	if err != nil || r.Status != http.StatusOK {
		s.t.Fatalf("report on %s run %d: %v %v", c.Kind, c.RunID, r, err)
	}
}

func (s planSetup) refused(c *fakeworker.Claim, rep fakeworker.Report) fakeworker.Response {
	s.t.Helper()
	r, err := s.wk.Report(c.RunID, rep)
	if err != nil || r.Status != http.StatusBadRequest {
		s.t.Fatalf("want the report refused, got %v %v", r, err)
	}
	if st := s.task(c.TaskID).State; st != store.TaskRunning {
		s.t.Fatalf("task is %s after a refused report, want running", st)
	}
	return r
}

// startPlan starts planning with the given requirement numbers.
func (s planSetup) startPlan(numbers ...int64) *httptest.ResponseRecorder {
	f := url.Values{}
	for _, n := range numbers {
		f.Add("requirement", itoa(n))
	}
	return s.post("/projects/"+itoa(s.pid)+"/plan", f)
}

// propose plans every requirement the epics name and returns the
// project's epics afterwards.
func (s planSetup) propose(epics ...fakeworker.Epic) []store.Epic {
	s.t.Helper()
	seen := map[int64]bool{}
	var nums []int64
	for _, e := range epics {
		for _, n := range e.Requirements {
			if !seen[n] {
				seen[n] = true
				nums = append(nums, n)
			}
		}
	}
	f := url.Values{}
	for _, n := range nums {
		f.Add("requirement", itoa(n))
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/plan", f)
	c := s.claim("plan")
	s.accepted(c, fakeworker.Report{Outcome: "success", Summary: "planned", Epics: epics})
	return s.epics()
}

func (s planSetup) epics() []store.Epic {
	s.t.Helper()
	es, err := s.st.Epics(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	return es
}

func (s planSetup) epic(id int64) store.Epic {
	s.t.Helper()
	e, err := s.st.Epic(id)
	if err != nil {
		s.t.Fatal(err)
	}
	return e
}

func epicFor(goal string, reqs ...int64) fakeworker.Epic {
	return fakeworker.Epic{Goal: goal, Criteria: goal + " works", TestNote: "unit tests", Priority: 3, Requirements: reqs}
}

// approvedEpic proposes one epic for a new requirement and approves it.
func (s planSetup) approvedEpic(goal string) store.Epic {
	s.t.Helper()
	n := s.approve(goal)
	es := s.propose(epicFor(goal, n))
	e := es[len(es)-1]
	s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)
	return s.epic(e.ID)
}

func threeDrafts() []fakeworker.DraftTask {
	return []fakeworker.DraftTask{
		{Key: "D1", Title: "Skeleton", Brief: "Make it run", Criteria: "It starts", Tests: "T1 start test", Priority: 4},
		{Key: "D2", Title: "Saving", Brief: "Save state", Criteria: "State survives", Tests: "T2 save test", Priority: 3, DependsOn: []string{"D1"}},
		{Key: "D3", Title: "Menu", Brief: "Add a menu", Criteria: "Menu shows", Priority: 2, DependsOn: []string{"D1"}},
	}
}

func splitReport(answers ...fakeworker.Answer) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "split", Approach: "Small Go program.", Tasks: threeDrafts(), Answers: answers}
}

func passReport(verdicts ...fakeworker.Verdict) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "checked", Verdicts: verdicts}
}

func blockReport(text string, verdicts ...fakeworker.Verdict) fakeworker.Report {
	return fakeworker.Report{Outcome: "success", Summary: "checked", Verdicts: verdicts,
		Findings: []fakeworker.Finding{{Severity: "blocking", About: "D2", Text: text}}}
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// decode reads a claim part into a generic map.
func decode(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return m
}

// tasksOf returns an epic's tasks of a kind.
func (s planSetup) tasksOf(epicID int64, kind string) []store.Task {
	s.t.Helper()
	ts, err := s.st.Tasks(s.pid)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Task
	for _, t := range ts {
		if t.EpicID == epicID && t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}
