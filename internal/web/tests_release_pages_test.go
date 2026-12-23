package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTestsAndReleasePages(t *testing.T) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), results(1, "pass")...)
	s.approve("Another") // an approved requirement with no epic yet
	p := itoa(s.pid)

	t.Run("T85: actions need one project", func(t *testing.T) {
		actions := []struct{ path, offered string }{
			{"/requirements", "New requirement"},
			{"/epics", `action="/projects/` + p + `/plan"`},
			{"/sessions", `action="/projects/` + p + `/sessions"`},
			{"/tests", `action="/projects/` + p + `/test-runs"`},
			{"/release", `action="/projects/` + p + `/release"`},
		}
		s.choose("all", "requirements")
		for _, a := range actions {
			page := s.get(a.path).Body.String()
			mustContain(t, a.path+" with All projects", page, "Choose a project first")
			mustLack(t, a.path+" with All projects", page, a.offered, "Run tests now", "Tag and deploy", "Set test worker")
		}
		s.choose(p, "requirements")
		for _, a := range actions {
			mustContain(t, a.path+" with one project", s.get(a.path).Body.String(), a.offered)
		}
	})

	t.Run("old addresses lead to the new pages, choosing the project", func(t *testing.T) {
		for _, c := range []struct{ old, want string }{{"/projects/" + p + "/tests", "/tests"}, {"/projects/" + p + "/release", "/release"}} {
			for _, from := range []string{"all", p} {
				s.choose(from, "requirements")
				w := s.get(c.old)
				if w.Code != http.StatusSeeOther || w.Header().Get("Location") != c.want {
					t.Fatalf("GET %s = %d to %q", c.old, w.Code, w.Header().Get("Location"))
				}
				if got := chosen(t, s.get("/requirements").Body.String()); got != p {
					t.Errorf("from %s: chosen %s, want %s", from, got, p)
				}
			}
		}
	})

	t.Run("a refused release shows its reason on the Release page", func(t *testing.T) {
		s.choose("all", "requirements")
		s.mustPost("/projects/"+p+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.2"}})
		s.choose("all", "requirements")
		w := s.post("/projects/"+p+"/release", url.Values{"commit": {sha('a')}, "version": {"0.5.3"}})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "<h1>Release</h1>") || !strings.Contains(w.Body.String(), "alert--danger") {
			t.Fatalf("refused release = %d:\n%s", w.Code, w.Body.String())
		}
		if got := chosen(t, w.Body.String()); got != p {
			t.Errorf("chosen %s, want %s", got, p)
		}
	})
}

func TestTestsAndReleaseWithTwoProjects(t *testing.T) {
	s := newTestedSetup(t)
	s.testedAt(sha('a'), results(1, "pass")...)
	q := s.project("other")
	p := itoa(s.pid)
	s.choose("all", "tests")
	for _, path := range []string{"/tests", "/release"} {
		page := s.get(path).Body.String()
		mustContain(t, path+" all", page, `id="p`+p+`"`, `id="p`+itoa(q)+`"`, ">p<", ">other<", "Choose a project first")
		mustLack(t, path+" all", page, "Back to the project", "/projects/"+p+"/tests\"", "/projects/"+p+"/release\"")
	}
	s.choose(itoa(q), "tests")
	for _, path := range []string{"/tests", "/release"} {
		page := s.get(path).Body.String()
		mustContain(t, path+" one", page, `id="p`+itoa(q)+`"`)
		mustLack(t, path+" one", page, `id="p`+p+`"`)
	}
	mustContain(t, "/tests other", s.get("/tests").Body.String(), "Set a test command on", "/projects/"+itoa(q)+"/edit")
}
