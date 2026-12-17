package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// reqForm builds a requirement form with the given tests, each as
// {number, title, how, expected, kind}.
func reqForm(title, text, priority string, tests ...[5]string) url.Values {
	f := url.Values{"title": {title}, "text": {text}, "priority": {priority}}
	for _, t := range tests {
		f.Add("test_number", t[0])
		f.Add("test_title", t[1])
		f.Add("test_how", t[2])
		f.Add("test_expected", t[3])
		f.Add("test_kind", t[4])
	}
	return f
}

var okTest = [5]string{"", "Starts", "Run the binary", "It prints ready", "automatic"}

func (h *harness) requirement(pid, number int64) store.Requirement {
	h.t.Helper()
	r, err := h.st.Requirement(pid, number)
	if err != nil {
		h.t.Fatalf("requirement R%d: %v", number, err)
	}
	return r
}

func TestB1_HumanCreatesEditsApprovesRetires(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	base := fmt.Sprintf("/projects/%d/requirements", pid)

	h.mustPost(base, reqForm("Boots", "The app boots.", "3", okTest))
	h.mustPost(base+"/1/edit", reqForm("Boots fast", "The app boots in 1s.", "4", [5]string{"1", "Starts", "Run it", "Ready in 1s", "automatic"}))
	if r := h.requirement(pid, 1); r.Draft == nil || r.Draft.Title != "Boots fast" || len(r.Versions) != 1 {
		t.Fatalf("after edit: %+v", r)
	}
	h.mustPost(base+"/1/approve", nil)
	if r := h.requirement(pid, 1); r.Approved == nil || r.Draft != nil || r.Progress != store.ProgressUncovered {
		t.Fatalf("after approve: %+v", r)
	}
	h.mustPost(base+"/1/retire", nil)
	if r := h.requirement(pid, 1); !r.Retired || r.Approved != nil {
		t.Fatalf("after retire: %+v", r)
	}
	if page := h.get(base + "/1"); !strings.Contains(page.Body.String(), "retired") {
		t.Fatalf("requirement page does not show retired")
	}
	// The worker half (refused approve, discard, retire) is in
	// TestB1_WorkerCannotApproveDiscardRetire.
}

func TestB2_RequirementNeedsFieldsAndNumbersAreNotReused(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	base := fmt.Sprintf("/projects/%d/requirements", pid)
	h.mustPost(base, reqForm("One", "first", "3", okTest))
	h.mustPost(base, reqForm("Two", "second", "3", okTest))
	h.mustPost(base+"/2/retire", nil)

	for _, f := range []url.Values{
		reqForm("", "text", "3"),
		reqForm("Title", "", "3"),
		reqForm("Title", "text", ""),
		reqForm("Title", "text", "6"),
	} {
		if w := h.post(base, f); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("incomplete form %v accepted: %d", f, w.Code)
		}
	}
	w := h.mustPost(base, reqForm("Three", "third", "2"))
	if loc := w.Header().Get("Location"); loc != base+"/3" {
		t.Fatalf("complete requirement went to %q, want number 3", loc)
	}
}

func TestB3_ApproveNeedsATest(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	base := fmt.Sprintf("/projects/%d/requirements", pid)
	h.mustPost(base, reqForm("No test", "text", "3"))
	if w := h.post(base+"/1/approve", nil); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "at least one test") {
		t.Fatalf("approve without test: %d", w.Code)
	}
	if r := h.requirement(pid, 1); r.Approved != nil {
		t.Fatal("approved without a test")
	}
	h.mustPost(base+"/1/edit", reqForm("No test", "text", "3", okTest))
	h.mustPost(base+"/1/approve", nil)
	if r := h.requirement(pid, 1); r.Approved == nil {
		t.Fatal("approve with a test failed")
	}
}

func TestB4_TestNeedsAllFieldsAndGetsANewNumber(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	base := fmt.Sprintf("/projects/%d/requirements", pid)
	h.mustPost(base, reqForm("Other", "takes T1", "3", okTest))
	for i := 1; i <= 4; i++ {
		tc := okTest
		tc[i] = ""
		if w := h.post(base, reqForm("R", "text", "3", tc)); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("test without field %d accepted: %d", i, w.Code)
		}
	}
	h.mustPost(base, reqForm("R", "text", "3", okTest))
	r := h.requirement(pid, 2)
	if len(r.Draft.Tests) != 1 || r.Draft.Tests[0].Number != 2 {
		t.Fatalf("tests: %+v", r.Draft.Tests)
	}
}

// TestB5_NewVersionKeepsOldReadable covers the part of B5 that applies
// without epics: the old version applies until the new one is approved,
// then stays readable. Epics and "requirement changed" come later.
func TestB5_NewVersionKeepsOldReadable(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	base := fmt.Sprintf("/projects/%d/requirements", pid)
	h.mustPost(base, reqForm("R", "text", "3", okTest))
	h.mustPost(base+"/1/approve", nil)
	h.mustPost(base+"/1/edit", reqForm("R", "text", "3", [5]string{"1", "Starts", "Run the binary", "It prints READY", "automatic"}))

	r := h.requirement(pid, 1)
	if r.Approved == nil || r.Approved.Version != 1 || r.Approved.Tests[0].Expected != "It prints ready" || r.Progress != store.ProgressUncovered {
		t.Fatalf("before approval: %+v", r)
	}
	h.mustPost(base+"/1/approve", nil)
	r = h.requirement(pid, 1)
	if r.Approved.Version != 2 || r.Versions[1].State != store.VersionReplaced || r.Versions[1].Tests[0].Expected != "It prints ready" {
		t.Fatalf("after approval: %+v", r)
	}
	if page := h.get(base + "/1").Body.String(); !strings.Contains(page, "It prints ready") || !strings.Contains(page, "It prints READY") {
		t.Fatal("page does not show both versions")
	}
}
