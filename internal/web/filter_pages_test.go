package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// twoProjects is two projects that each have a requirement draft, an epic in
// review, a failed task, a session, a test run and a release. Names, titles
// and versions are unique to each project, and each has its own worker.
type twoProjects struct {
	planSetup
	a, b projData
}

type projData struct {
	planSetup
	name, draft, review, merged, failedTask, worker, commit, version string
	failedID, epicID, sessionID                                      int64
	reqNumber                                                        int64
}

func seedProject(h *harness, name, commit, version string) projData {
	h.t.Helper()
	pid := h.project(name)
	wid, wk := h.worker("W"+name, pid)
	s := planSetup{harness: h, pid: pid, wid: wid, wk: wk}
	d := projData{planSetup: s, name: name, draft: "Draft " + name, review: "Review goal " + name,
		merged: "Merged goal " + name, failedTask: "Failing task " + name, worker: "W" + name, commit: commit, version: version}
	if err := h.st.SetTestCommand(pid, "make test", "user:1"); err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.SetTestWorker(pid, wid); err != nil {
		h.t.Fatal(err)
	}
	s.mergedEpic(d.merged, false)
	s.testedAt(commit, results(1, "pass")...)
	s.mustPost("/projects/"+itoa(pid)+"/release", url.Values{"commit": {commit}, "version": {version}})
	s.releaseDone(fakeworker.Report{Outcome: "success", Summary: "released", Previous: "0.0.1", PreviousCommit: sha('9'),
		Steps: []fakeworker.Step{{Name: "tag", Outcome: "pass"}, {Name: "deploy", Outcome: "pass", Log: "ok"}}})
	e, _ := s.builtEpic(d.review)
	d.epicID = e.ID
	n, err := h.st.SaveDraft(pid, store.RequirementInput{Title: d.draft, Text: "x", Priority: 3}, "user:1")
	if err != nil {
		h.t.Fatal(err)
	}
	d.reqNumber = n
	f := s.addBuildTask(e, d.failedTask)
	s.setState(f.ID, store.TaskFailed)
	d.failedID = f.ID
	d.sessionID = h.openSession(pid, wid)
	if w := h.postImages(d.sessionID, "a picture", []upFile{{"g.png", pngBytes(h.t, 5, 5, int(pid)+500)}}, false); w.Code != http.StatusSeeOther {
		h.t.Fatalf("send image: %d", w.Code)
	}
	return d
}

func newTwoProjects(t *testing.T) twoProjects {
	h := newHarness(t)
	a := seedProject(h, "Alpha", sha('a'), "1.1.1")
	b := seedProject(h, "Bravo", sha('b'), "2.2.2")
	return twoProjects{planSetup: a.planSetup, a: a, b: b}
}

// mainOf is a page's main content: the dropdown always lists both projects.
func mainOf(t *testing.T, body string) string {
	t.Helper()
	i, j := strings.Index(body, "<main"), strings.Index(body, "</main>")
	if i < 0 || j < i {
		t.Fatalf("no main in page: %.200s", body)
	}
	return body[i:j]
}

func (p projData) marks() []string {
	return []string{p.name, p.draft, p.review, p.merged, p.failedTask, p.worker, p.commit, p.version}
}

// pageMarks are the marks each project page must show for a project.
func pageMarks(path string, p projData) []string {
	switch path {
	case "/":
		return []string{p.name, p.draft, p.review}
	case "/requirements":
		return []string{p.name, p.draft}
	case "/epics":
		return []string{p.name, p.review}
	case "/tasks":
		return []string{p.name, p.failedTask}
	case "/sessions":
		return []string{p.name, "/sessions/" + itoa(p.sessionID)}
	case "/gallery":
		return []string{p.name, "/sessions/" + itoa(p.sessionID)}
	case "/tests":
		return []string{p.name, p.commit[:7]}
	case "/release":
		return []string{p.name, p.version}
	}
	return nil
}

var projectPages = []string{"/", "/requirements", "/epics", "/tasks", "/sessions", "/gallery", "/tests", "/release"}

func TestFilterPages(t *testing.T) {
	s := newTwoProjects(t)

	t.Run("T82: one project chosen", func(t *testing.T) {
		s.choose(itoa(s.a.pid), "home")
		for _, path := range projectPages {
			page := mainOf(t, s.get(path).Body.String())
			mustContain(t, path, page, pageMarks(path, s.a)[1:]...)
			mustLack(t, path+" has the other project's", page, pageMarks(path, s.b)...)
			for _, m := range s.b.marks() {
				if m != s.b.commit && m != s.b.worker {
					mustLack(t, path+" has the other project's", page, m)
				}
			}
		}
		// Needs you counts only the chosen project.
		done := mainOf(t, s.get("/epics?filter=1&state=done").Body.String())
		mustContain(t, "done epics", done, "Merged goal Alpha")
		mustLack(t, "done epics", done, "Merged goal Bravo")
		mustLack(t, "default epics", mainOf(t, s.get("/epics").Body.String()), "Merged goal")
		home := mainOf(t, s.get("/").Body.String())
		mustContain(t, "Needs you", home, "Requirement drafts <span class=\"count\">1</span>")
	})

	t.Run("T83: All projects chosen", func(t *testing.T) {
		s.choose("all", "home")
		for _, path := range projectPages {
			page := mainOf(t, s.get(path).Body.String())
			mustContain(t, path, page, pageMarks(path, s.a)...)
			mustContain(t, path, page, pageMarks(path, s.b)...)
		}
		done := mainOf(t, s.get("/epics?filter=1&state=done").Body.String())
		mustContain(t, "done epics", done, "Merged goal Alpha", "Merged goal Bravo")
		home := mainOf(t, s.get("/").Body.String())
		mustContain(t, "Needs you", home, "Requirement drafts <span class=\"count\">2</span>")
	})

	t.Run("T84: Workers and Settings are not filtered", func(t *testing.T) {
		s.choose("all", "home")
		all := map[string]string{}
		for _, path := range []string{"/workers", "/settings"} {
			all[path] = mainOf(t, s.get(path).Body.String())
		}
		mustContain(t, "/workers", all["/workers"], s.a.worker, s.b.worker)
		for _, id := range []int64{s.a.pid, s.b.pid} {
			s.choose(itoa(id), "home")
			for path, want := range all {
				if got := mainOf(t, s.get(path).Body.String()); got != want {
					t.Errorf("%s with project %d differs from All projects", path, id)
				}
			}
		}
	})
}

var menuPaths = []string{"/", "/requirements", "/epics", "/tasks", "/sessions", "/gallery", "/tests", "/release", "/workers", "/settings"}
var menuLabels = []string{"Needs you", "Requirements", "Epics", "Tasks", "Sessions", "Gallery", "Tests", "Release", "Workers", "Settings"}

func TestMenuAndSwitching(t *testing.T) {
	s := newTwoProjects(t)
	navRE := regexp.MustCompile(`<a href="([^"]+)"( aria-current="page")?>([^<]+)</a>`)

	t.Run("T87: the + button is on every page", func(t *testing.T) {
		pages := append(append([]string{}, menuPaths...), "/epics/"+itoa(s.a.epicID))
		for _, choice := range []string{"all", itoa(s.a.pid)} {
			s.choose(choice, "home")
			for _, path := range pages {
				w := s.get(path)
				if w.Code != 200 {
					t.Fatalf("GET %s = %d", path, w.Code)
				}
				body := w.Body.String()
				i := strings.Index(body, `class="project-choice"`)
				j := strings.Index(body, "</nav>")
				if i < 0 || j < i {
					t.Fatalf("%s: no project choice in header", path)
				}
				box := body[i:j]
				if !strings.Contains(box, "<select") || !strings.Contains(box, `class="btn-icon project-add" href="/projects/new"`) {
					t.Errorf("%s with %s: no + next to the dropdown", path, choice)
				}
			}
		}
		empty := newHarness(t)
		if !strings.Contains(headerOf(t, empty.get("/").Body.String()), `class="btn-icon project-add" href="/projects/new"`) {
			t.Error("no + button when no project exists")
		}
		form := empty.get("/projects/new")
		if form.Code != 200 || !strings.Contains(form.Body.String(), `action="/projects"`) || !strings.Contains(form.Body.String(), `name="name"`) {
			t.Errorf("the + link does not open the new project form: %d", form.Code)
		}
	})

	t.Run("T90: menu items and the current page", func(t *testing.T) {
		s.choose("all", "home")
		for i, path := range menuPaths {
			w := s.get(path)
			if w.Code != 200 {
				t.Fatalf("GET %s = %d", path, w.Code)
			}
			body := w.Body.String()
			a, b := strings.Index(body, `<nav class="topnav"`), strings.Index(body, "</nav>")
			items := navRE.FindAllStringSubmatch(body[a:b], -1)
			if len(items) != 10 {
				t.Fatalf("%s: %d menu items", path, len(items))
			}
			marked := 0
			for k, it := range items {
				if it[1] != menuPaths[k] || it[3] != menuLabels[k] {
					t.Errorf("%s: item %d is %s %q", path, k, it[1], it[3])
				}
				if it[2] != "" {
					marked++
					if k != i {
						t.Errorf("%s: %s is marked", path, it[3])
					}
				}
			}
			if marked != 1 || strings.Contains(body[a:b], "Projects") {
				t.Errorf("%s: %d marked, or a Projects item", path, marked)
			}
		}
	})

	// switchFrom submits the dropdown's own form as found on the page, to
	// project id, and follows the redirect.
	switchFrom := func(t *testing.T, path string, id int64) (string, string) {
		t.Helper()
		body := s.get(path).Body.String()
		i := strings.Index(body, `action="/choice"`)
		if i < 0 {
			t.Fatalf("%s: no dropdown form", path)
		}
		form := body[i : i+strings.Index(body[i:], "</form>")]
		vals := url.Values{"project": {itoa(id)}}
		for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
			vals.Add(m[1], m[2])
		}
		w := s.post("/choice", vals)
		loc := w.Header().Get("Location")
		if w.Code != 303 || loc == "" {
			t.Fatalf("%s: switch = %d", path, w.Code)
		}
		next := s.get(loc)
		if next.Code != 200 || chosen(t, headerOf(t, next.Body.String())) != itoa(id) {
			t.Fatalf("%s: after the switch %s = %d, chosen %q", path, loc, next.Code, chosen(t, headerOf(t, next.Body.String())))
		}
		return loc, next.Body.String()
	}

	t.Run("T96: same page, other project", func(t *testing.T) {
		for _, path := range menuPaths {
			s.choose(itoa(s.a.pid), "home")
			loc, body := switchFrom(t, path, s.b.pid)
			if loc != path || !strings.Contains(body, `href="`+path+`" aria-current="page"`) {
				t.Errorf("from %s the switch led to %s", path, loc)
			}
		}
	})

	t.Run("T97: from one item to the list", func(t *testing.T) {
		items := []struct{ path, list string }{
			{"/epics/" + itoa(s.a.epicID), "/epics"},
			{"/tasks/" + itoa(s.a.failedID), "/tasks"},
			{"/projects/" + itoa(s.a.pid) + "/requirements/" + itoa(s.a.reqNumber), "/requirements"},
			{"/sessions/" + itoa(s.a.sessionID), "/sessions"},
		}
		for _, it := range items {
			s.choose(itoa(s.a.pid), "home")
			if loc, _ := switchFrom(t, it.path, s.b.pid); loc != it.list {
				t.Errorf("from %s the switch led to %s, want %s", it.path, loc, it.list)
			}
		}
	})
}
