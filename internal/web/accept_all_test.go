package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
)

var (
	acceptFormRE  = regexp.MustCompile(`(?s)<form class="accept-all"[^>]*action="([^"]*)">(.*?)</form>`)
	acceptFieldRE = regexp.MustCompile(`name="(draft|token)" value="([^"]*)"`)
	acceptBtnRE   = regexp.MustCompile(`Accept all \((\d+)\)`)
)

// acceptFields reads the Accept all form of a page: its action and fields.
func acceptFields(t *testing.T, page string) (string, url.Values) {
	t.Helper()
	m := acceptFormRE.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no Accept all form on the page")
	}
	v := url.Values{}
	for _, f := range acceptFieldRE.FindAllStringSubmatch(m[2], -1) {
		v.Add(f[1], html.UnescapeString(f[2]))
	}
	return m[1], v
}

func hasAccept(page string) bool { return acceptFormRE.MatchString(page) }

func buttonN(t *testing.T, page string) string {
	t.Helper()
	m := acceptBtnRE.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no Accept all button")
	}
	return m[1]
}

func wDraft(number int64, title string, withTest bool) fakeworker.Draft {
	d := fakeworker.Draft{Number: number, Title: title, Text: title + " text", Priority: 3}
	if withTest {
		d.Tests = []fakeworker.Test{{Title: "Check", How: "Do it", Expected: "Works", Kind: "automatic"}}
	}
	return d
}

func (s writeSetup) draftsFromWorker(ds ...fakeworker.Draft) {
	s.t.Helper()
	c := s.mustClaim(s.wk)
	if r, err := s.wk.Report(c.RunID, reply("Drafted.", ds...)); err != nil || r.Status != 200 {
		s.t.Fatalf("report: %v %v", r, err)
	}
	s.send(s.sid, "More please.")
}

func (s writeSetup) state(n int64) (draft, approved bool) {
	r := s.requirement(s.pid, n)
	return r.Draft != nil, r.Approved != nil
}

func (s writeSetup) sessionPage() string { return s.get("/sessions/" + itoa(s.sid)).Body.String() }

func TestAcceptAllSession(t *testing.T) {
	t.Run("T142: all drafts in the session are approved", func(t *testing.T) {
		s := newWriteSetup(t)
		base := "/projects/" + itoa(s.pid) + "/requirements"
		s.mustPost(base, reqForm("Old", "old", "3", okTest))
		s.mustPost(base+"/1/approve", nil)
		s.draftsFromWorker(wDraft(1, "Old better", true), wDraft(0, "B", true), wDraft(0, "C", true))
		s.mustPost(base, reqForm("Other session", "x", "3", okTest)) // R4, by hand
		page := s.sessionPage()
		if n := buttonN(t, page); n != "3" {
			t.Fatalf("button says %s, want 3", n)
		}
		if !strings.Contains(page, "only the drafts from this session") && !strings.Contains(page, "covers only the drafts from this session") {
			t.Error("no note about the other draft")
		}
		action, form := acceptFields(t, page)
		w := s.post(action, form)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("accept all: %d %s", w.Code, w.Body.String())
		}
		for _, n := range []int64{1, 2, 3} {
			if d, a := s.state(n); d || !a {
				t.Errorf("R%d: draft %v approved %v", n, d, a)
			}
		}
		if d, a := s.state(4); !d || a {
			t.Errorf("R4 from another source: draft %v approved %v", d, a)
		}
		r := s.requirement(s.pid, 1)
		if r.Approved.Version != 2 || r.Versions[1].State != "replaced" {
			t.Errorf("R1 versions: %+v", r.Versions)
		}
		if hasAccept(s.sessionPage()) {
			t.Error("button still shown")
		}
	})

	t.Run("T143: a draft without a test is left", func(t *testing.T) {
		s := newWriteSetup(t)
		s.draftsFromWorker(wDraft(0, "Has test A", true), wDraft(0, "Has test B", true), wDraft(0, "Bare", false))
		page := s.sessionPage()
		if n := buttonN(t, page); n != "2" {
			t.Fatalf("button says %s, want 2", n)
		}
		action, form := acceptFields(t, page)
		if len(form["draft"]) != 3 {
			t.Fatalf("form carries %d drafts, want 3", len(form["draft"]))
		}
		w := s.post(action, form)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "Bare") || !strings.Contains(body, "it has no test") || !strings.Contains(body, "2 approved") {
			t.Fatalf("answer %d lacks the named draft: %s", w.Code, body)
		}
		if d, a := s.state(3); !d || a {
			t.Error("the draft without a test was approved")
		}
		if _, a := s.state(1); !a {
			t.Error("R1 not approved")
		}
		if hasAccept(body) {
			t.Error("button shown with only a draft without a test")
		}
	})

	t.Run("T144: a draft changed after the page was shown is left", func(t *testing.T) {
		s := newWriteSetup(t)
		s.draftsFromWorker(wDraft(0, "One", true), wDraft(0, "Two", true))
		action, old := acceptFields(t, s.sessionPage())
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements/2/edit", reqForm("Two", "changed text", "3", [5]string{"2", "Check", "Do it", "Works", "automatic"}))
		w := s.post(action, old)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "R2") || !strings.Contains(body, "it has changed since the page was shown") {
			t.Fatalf("answer %d: %s", w.Code, body)
		}
		if _, a := s.state(1); !a {
			t.Error("unchanged draft not approved")
		}
		if d, a := s.state(2); !d || a {
			t.Error("changed draft was approved")
		}
	})

	t.Run("only drafts without a test: no button", func(t *testing.T) {
		s := newWriteSetup(t)
		s.draftsFromWorker(wDraft(0, "Bare", false))
		if hasAccept(s.sessionPage()) {
			t.Error("button shown")
		}
	})

	t.Run("discarded, new and foreign numbers", func(t *testing.T) {
		s := newWriteSetup(t)
		p2 := s.project("other")
		s.mustPost("/projects/"+itoa(p2)+"/requirements", reqForm("Foreign", "x", "3", okTest))
		s.draftsFromWorker(wDraft(0, "One", true), wDraft(0, "Two", true))
		action, form := acceptFields(t, s.sessionPage())
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements/2/discard", nil)
		s.draftsFromWorker(wDraft(0, "Late", true))
		form.Add("draft", "1") // R1 of the other project does not matter: same number, other project
		form.Add("token", "bogus")
		w := s.post(action, form)
		body := w.Body.String()
		for _, want := range []string{"it is no longer open", "it is new since the page was shown"} {
			if !strings.Contains(body, want) {
				t.Errorf("lacks %q", want)
			}
		}
		if _, a := s.state(1); !a {
			t.Error("R1 not approved")
		}
		if d, a := s.state(3); !d || a {
			t.Error("new draft approved")
		}
		if r, _ := s.st.Requirement(p2, 1); r.Approved != nil {
			t.Error("the other project's draft was approved")
		}
	})

	t.Run("live refresh follows the number and the tokens", func(t *testing.T) {
		s := newWriteSetup(t)
		s.draftsFromWorker(wDraft(0, "One", true))
		page := s.sessionPage()
		m := stampRE.FindStringSubmatch(page)
		_, old := acceptFields(t, page)
		live := "/sessions/" + itoa(s.sid) + "/live?since=" + m[1]
		if w := s.get(live); w.Code != http.StatusNoContent {
			t.Fatalf("unchanged: %d", w.Code)
		}
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/edit", reqForm("One", "edited", "3", [5]string{"1", "Check", "Do it", "Works", "automatic"}))
		w := s.get(live)
		if w.Code != http.StatusOK {
			t.Fatalf("after edit: %d", w.Code)
		}
		_, fresh := acceptFields(t, w.Body.String())
		if fresh["token"][0] == old["token"][0] {
			t.Error("token did not follow the edit")
		}
		s.draftsFromWorker(wDraft(0, "Two", true))
		w = s.get(live)
		if buttonN(t, w.Body.String()) != "2" {
			t.Error("number did not follow the new draft")
		}
		s.post("/sessions/"+itoa(s.sid)+"/accept-all", old)
		if _, a := s.state(1); a {
			t.Error("old fields approved the changed version")
		}
	})
}

func TestAcceptAllRequirements(t *testing.T) {
	t.Run("T145: all drafts in the chosen project are approved", func(t *testing.T) {
		s := newWriteSetup(t)
		p2 := s.project("second")
		s.mustPost("/projects/"+itoa(p2)+"/requirements", reqForm("Elsewhere", "x", "3", okTest))
		s.draftsFromWorker(wDraft(0, "From session", true))
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("By hand", "x", "3", okTest))
		s.choose(itoa(s.pid), "requirements")
		page := s.get("/requirements").Body.String()
		if n := buttonN(t, page); n != "2" {
			t.Fatalf("button says %s, want 2", n)
		}
		action, form := acceptFields(t, page)
		if w := s.post(action, form); w.Code != http.StatusSeeOther {
			t.Fatalf("accept all: %d %s", w.Code, w.Body.String())
		}
		for _, n := range []int64{1, 2} {
			if d, a := s.state(n); d || !a {
				t.Errorf("R%d: draft %v approved %v", n, d, a)
			}
		}
		if r, _ := s.st.Requirement(p2, 1); r.Draft == nil {
			t.Error("the second project's draft was approved")
		}
		if hasAccept(s.get("/requirements").Body.String()) {
			t.Error("button still shown")
		}
	})

	t.Run("T146: not offered with All projects", func(t *testing.T) {
		s := newWriteSetup(t)
		p2 := s.project("second")
		s.mustPost("/projects/"+itoa(p2)+"/requirements", reqForm("Elsewhere", "x", "3", okTest))
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Here", "x", "3", okTest))
		s.choose("all", "requirements")
		if hasAccept(s.get("/requirements").Body.String()) {
			t.Error("button offered")
		}
	})

	t.Run("T147: drafts that can't be approved are left and named", func(t *testing.T) {
		s := newWriteSetup(t)
		base := "/projects/" + itoa(s.pid) + "/requirements"
		s.mustPost(base, reqForm("Good", "x", "3", okTest))
		s.mustPost(base, reqForm("Changing", "x", "3", okTest))
		s.mustPost(base, reqForm("Bare", "x", "3"))
		s.choose(itoa(s.pid), "requirements")
		page := s.get("/requirements").Body.String()
		if n := buttonN(t, page); n != "2" {
			t.Fatalf("button says %s, want 2", n)
		}
		action, old := acceptFields(t, page)
		s.mustPost(base+"/2/edit", reqForm("Changing", "new text", "3", [5]string{"2", "Starts", "Run the binary", "It prints ready", "automatic"}))
		w := s.post(action, old)
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("answer %d", w.Code)
		}
		for _, want := range []string{"Changing", "it has changed since the page was shown", "Bare", "it has no test"} {
			if !strings.Contains(body, want) {
				t.Errorf("lacks %q", want)
			}
		}
		if _, a := s.state(1); !a {
			t.Error("R1 not approved")
		}
		for _, n := range []int64{2, 3} {
			if d, a := s.state(n); !d || a {
				t.Errorf("R%d approved", n)
			}
		}
	})

	t.Run("only drafts without a test: no button", func(t *testing.T) {
		s := newWriteSetup(t)
		s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Bare", "x", "3"))
		s.choose(itoa(s.pid), "requirements")
		if hasAccept(s.get("/requirements").Body.String()) {
			t.Error("button shown")
		}
	})
}
