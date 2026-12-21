package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// approveTests adds an approved requirement with the given tests, each
// "automatic" or "human", and returns its number.
func (s planSetup) approveTests(title string, kinds ...string) int64 {
	s.t.Helper()
	var tests []store.TestInput
	for _, k := range kinds {
		tests = append(tests, store.TestInput{Title: k + " check", How: "try it", Expected: "it works", Kind: k})
	}
	n, err := s.st.SaveDraft(s.pid, store.RequirementInput{Title: title, Text: title + " text", Priority: 3, Tests: tests}, "user:1")
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.st.ApproveDraft(s.pid, n, "user:1"); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// mergeEpicFor takes an epic for requirement n from proposed to done,
// calling at() on the way while it is in work.
func (s planSetup) mergeEpicFor(n int64, inWork func()) store.Epic {
	s.t.Helper()
	es := s.propose(epicFor("Work", n))
	e := es[len(es)-1]
	s.mustPost("/epics/"+itoa(e.ID)+"/approve", nil)
	s.accepted(s.claim("split"), splitReport())
	s.accepted(s.claim("check"), passReport())
	inWork()
	last := ""
	for i := 0; i < 3; i++ {
		last = "c0de" + itoa(e.ID) + itoa(int64(i))
		s.accepted(s.claimBuild(), done(last))
	}
	s.finishReview(e)
	s.accept(s.epic(e.ID), last)
	s.accepted(s.claimNew("merge"), merged("m3rge"+itoa(e.ID)))
	return s.epic(e.ID)
}

func (s planSetup) progress(n int64) string {
	s.t.Helper()
	r, err := s.st.Requirement(s.pid, n)
	if err != nil {
		s.t.Fatal(err)
	}
	return r.Progress
}

func (s planSetup) result(n int64, test, result, note string) *httptest.ResponseRecorder {
	return s.post("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {test}, "result": {result}, "note": {note}})
}

// B6: a requirement with one automatic and one human test goes uncovered,
// in work, built, built (the automatic test passed), verified (the human
// test passed too).
func TestB6_ProgressFromEpicsAndResults(t *testing.T) {
	s := newPlanSetup(t, 0)
	n := s.approveTests("Saves", "automatic", "human")
	if p := s.progress(n); p != store.ProgressUncovered {
		t.Fatalf("progress %s, want uncovered", p)
	}
	s.mergeEpicFor(n, func() {
		if p := s.progress(n); p != store.ProgressInWork {
			t.Fatalf("progress %s, want in work", p)
		}
		if w := s.result(n, "T2", "pass", ""); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "results count once its epics are done") {
			t.Fatalf("a result while in work = %d", w.Code)
		}
	})
	if p := s.progress(n); p != store.ProgressBuilt {
		t.Fatalf("progress %s, want built", p)
	}
	// The daily test run is not in this version: its result goes in
	// directly, as the test task's report will put it.
	r, _ := s.st.Requirement(s.pid, n)
	if _, err := s.st.DB().Exec(`INSERT INTO test_results(test_id, version_id, commit_sha, result, at, who) VALUES (?, ?, 'm3rge', 'pass', ?, 'worker:1')`,
		r.Approved.Tests[0].ID, r.Approved.ID, store.Stamp(s.clk.Now())); err != nil {
		t.Fatal(err)
	}
	if p := s.progress(n); p != store.ProgressBuilt {
		t.Fatalf("progress %s after the automatic pass, want built", p)
	}
	if w := s.result(n, "T1", "pass", ""); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "only a test run gives its result") {
		t.Fatalf("a human result for an automatic test = %d", w.Code)
	}
	if w := s.result(n, "T2", "fail", " "); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a fail without a note = %d", w.Code)
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T2"}, "result": {"fail"}, "note": {"Saving lost the score."}})
	if p := s.progress(n); p != store.ProgressFailing {
		t.Fatalf("progress %s after a fail, want failing", p)
	}
	s.clk.Advance(1e9)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T2"}, "result": {"pass"}})
	if p := s.progress(n); p != store.ProgressVerified {
		t.Fatalf("progress %s after the pass, want verified", p)
	}
	if page := s.get("/projects/" + itoa(s.pid)).Body.String(); !strings.Contains(page, "T1 <span class=\"badge badge--success\">pass</span>") || !strings.Contains(page, "T2 <span class=\"badge badge--success\">pass</span>") {
		t.Error("the project page lacks the current results")
	}
}

// B11: a requirement with only human tests is in "Needs you" once its last
// live epic is done, and leaves it with a result.
func TestB11_HumanTestsNeedYouWhenBuilt(t *testing.T) {
	s := newPlanSetup(t, 0)
	n := s.approveTests("Looks", "human")
	s.mergeEpicFor(n, func() {
		if strings.Contains(s.get("/").Body.String(), "human check") {
			t.Fatal("a human test is in Needs you while its requirement is in work")
		}
	})
	home := s.get("/").Body.String()
	if !strings.Contains(home, "T1 human check") || !strings.Contains(home, "/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)) {
		t.Fatal("the human test is not in Needs you")
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T1"}, "result": {"pass"}})
	if strings.Contains(s.get("/").Body.String(), "T1 human check") {
		t.Fatal("the human test is still in Needs you after its result")
	}
}

// B14: a worker can't record a result for a human test; the human can.
func TestB14_OnlyTheHumanRecordsHumanResults(t *testing.T) {
	s := newPlanSetup(t, 0)
	n := s.approveTests("Looks", "human")
	s.mergeEpicFor(n, func() {})
	req := httptest.NewRequest(http.MethodPost, "/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", strings.NewReader("test=T1&result=pass"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+s.wk.Token)
	w := httptest.NewRecorder()
	s.srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("a worker's result = %d", w.Code)
	}
	if rs, _ := s.st.TestResults(s.reqID(n)); len(rs) != 0 {
		t.Fatalf("the worker's result was kept: %+v", rs)
	}
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T1"}, "result": {"pass"}})
	if rs, _ := s.st.TestResults(s.reqID(n)); len(rs) != 1 || rs[0].Who != "user:42" {
		t.Fatalf("results: %+v", rs)
	}
}

func (s planSetup) reqID(n int64) int64 {
	r, err := s.st.Requirement(s.pid, n)
	if err != nil {
		s.t.Fatal(err)
	}
	return r.ID
}

// B15: a requirement tested twice lists both results with version,
// commit, time and who, with no way to edit or delete them.
func TestB15_ResultsAreKept(t *testing.T) {
	s := newPlanSetup(t, 0)
	n := s.approveTests("Looks", "human")
	e := s.mergeEpicFor(n, func() {})
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T1"}, "result": {"fail"}, "note": {"Too dark."}})
	s.clk.Advance(60e9)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T1"}, "result": {"pass"}, "note": {"Better."}})
	page := s.get("/projects/" + itoa(s.pid) + "/requirements/" + itoa(n)).Body.String()
	i := strings.Index(page, "<h2>Test results</h2>")
	if i < 0 {
		t.Fatal("no results on the requirement page")
	}
	page = page[i:]
	for _, want := range []string{"Too dark.", "Better.", "m3rge" + itoa(e.ID), "2026-12-01 10:00 CET", "2026-12-01 10:01 CET", "alice@example.com", `data-label="Version" class="num">1<`} {
		if !strings.Contains(page, want) {
			t.Errorf("the results lack %q", want)
		}
	}
	for _, not := range []string{"/delete", "/results/"} {
		if strings.Contains(page, not) {
			t.Errorf("the page offers %s", not)
		}
	}
}

// RQ-8 with results: a failing requirement can be planned again, and the
// plan claim gives its current results.
func TestRQ8_PlanClaimGivesCurrentResults(t *testing.T) {
	s := newPlanSetup(t, 0)
	n := s.approveTests("Looks", "human")
	s.mergeEpicFor(n, func() {})
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/"+itoa(n)+"/results", url.Values{"test": {"T1"}, "result": {"fail"}, "note": {"Too dark."}})
	if w := s.startPlan(n); w.Code != http.StatusSeeOther {
		t.Fatalf("planning a failing requirement = %d", w.Code)
	}
	m := decode(t, s.claim("plan").Plan)
	toPlan, _ := m["requirements_to_plan"].([]any)
	if len(toPlan) != 1 {
		t.Fatalf("requirements to plan: %v", m["requirements_to_plan"])
	}
	if cr, _ := toPlan[0].(map[string]any)["current_results"].([]any); len(cr) != 1 || cr[0] != "T1 fail: Too dark." {
		t.Fatalf("current results: %v", toPlan[0].(map[string]any)["current_results"])
	}
}
