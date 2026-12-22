package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestRequirementsPage(t *testing.T) {
	h := newHarness(t)
	a, b := h.project("alpha"), h.project("beta")
	h.mustPost("/projects/"+itoa(a)+"/requirements", url.Values{"title": {"Alpha thing"}, "text": {"x"}, "priority": {"3"}})
	h.mustPost("/projects/"+itoa(b)+"/requirements", url.Values{"title": {"Beta thing"}, "text": {"x"}, "priority": {"3"}})

	t.Run("one project chosen", func(t *testing.T) {
		h.choose(itoa(a), "requirements")
		page := h.get("/requirements").Body.String()
		for _, want := range []string{"Alpha thing", "New requirement", "/projects/" + itoa(a) + "/edit", "<th>Current results</th>"} {
			if !strings.Contains(page, want) {
				t.Errorf("lacks %q", want)
			}
		}
		if strings.Contains(page, "Beta thing") || strings.Contains(page, "Choose a project first") {
			t.Error("shows the other project or the choose note")
		}
	})
	t.Run("All projects chosen", func(t *testing.T) {
		h.choose("all", "requirements")
		page := h.get("/requirements").Body.String()
		for _, want := range []string{"Alpha thing", "Beta thing", "<td data-label=\"Project\">alpha</td>", "<td data-label=\"Project\">beta</td>", "Choose a project first"} {
			if !strings.Contains(page, want) {
				t.Errorf("lacks %q", want)
			}
		}
		if strings.Contains(page, "New requirement") || strings.Contains(page, "no project yet") {
			t.Error("offers New requirement, or says there is no project")
		}
	})
	t.Run("no project", func(t *testing.T) {
		h2 := newHarness(t)
		page := h2.get("/requirements").Body.String()
		if !strings.Contains(page, "Choose a project first") || !strings.Contains(page, "+ button") {
			t.Error("does not point to the + button")
		}
	})
	t.Run("switching from Edit project and forms leads to Requirements", func(t *testing.T) {
		for _, path := range []string{"/projects/" + itoa(a) + "/edit", "/projects/new", "/projects/" + itoa(a) + "/requirements/new", "/projects/" + itoa(a) + "/requirements/1"} {
			body := h.get(path).Body.String()
			m := regexp.MustCompile(`name="page" value="([^"]*)"`).FindStringSubmatch(body)
			if m == nil || m[1] != "requirements" {
				t.Errorf("%s: page key %v", path, m)
			}
		}
	})
}

func TestEditProjectKeepsTestCommandOnRefusedSave(t *testing.T) {
	h := newHarness(t)
	p := h.project("alpha")
	h.mustPost("/projects/"+itoa(p)+"/test-command", url.Values{"command": {"make check"}})
	w := h.post("/projects/"+itoa(p)+"/edit", url.Values{"name": {""}})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused save: %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"<code>make check</code>", "Test command"} {
		if !strings.Contains(body, want) {
			t.Errorf("refused save lacks %q", want)
		}
	}
	if strings.Contains(h.get("/projects/new").Body.String(), "Set test command") {
		t.Error("new project form shows the test command card")
	}
}

func TestRQ19(t *testing.T) {
	h := newHarness(t)
	p := h.project("snake")
	if err := h.st.SetTestCommand(p, "npm test", "user:42"); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(time.Minute)
	h.choose(itoa(p), "requirements")

	t.Run("T95: project details are on Edit project", func(t *testing.T) {
		reqs := h.get("/requirements").Body.String()
		m := regexp.MustCompile(`href="(/projects/\d+/edit)"`).FindStringSubmatch(reqs)
		if m == nil {
			t.Fatal("no Edit project link on Requirements")
		}
		page := h.get(m[1]).Body.String()
		for _, want := range []string{"unit tests", "<code>npm test</code>", "2026-12-01 10:00 CET"} {
			if !strings.Contains(page, want) {
				t.Errorf("Edit project lacks %q", want)
			}
		}
		w := h.mustPost("/projects/"+itoa(p)+"/test-command", url.Values{"command": {"npm run all"}})
		if loc := w.Header().Get("Location"); loc != m[1] {
			t.Errorf("setting the command leads to %q, want %q", loc, m[1])
		}
		page = h.get(m[1]).Body.String()
		if !strings.Contains(page, "<code>npm run all</code>") || !strings.Contains(page, "<code>npm test</code>") || !strings.Contains(page, "user") {
			t.Error("new command or history missing")
		}
		evs, _ := h.st.TestCommandEvents(p)
		if len(evs) != 2 || evs[0].Command != "npm run all" {
			t.Errorf("history: %+v", evs)
		}
	})
}
