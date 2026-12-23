package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func mustContain(t *testing.T, where, page string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(page, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func mustLack(t *testing.T, where, page string, nots ...string) {
	t.Helper()
	for _, w := range nots {
		if strings.Contains(page, w) {
			t.Errorf("%s has %q", where, w)
		}
	}
}

func TestEpicsTasksSessionsPages(t *testing.T) {
	s := newPlanSetup(t, 3)
	s.propose(epicFor("Alpha epic", 1))
	s.startPlan(2)
	sid := s.openSession(s.pid, s.wid)
	s.choose(itoa(s.pid), "epics")

	t.Run("T93: each page holds only its own kind", func(t *testing.T) {
		epics := s.get("/epics").Body.String()
		mustContain(t, "/epics", epics, "Alpha epic", "E1", ">Priority</th>", ">Progress</th>", "0 of 0", "<th>Requirements</th>", "R1", "plan task #", "proposed")
		mustLack(t, "/epics", epics, "Failed attempts", "Go to the open session", "Session "+itoa(sid), "Open a session")

		tasks := s.get("/tasks").Body.String()
		mustContain(t, "/tasks", tasks, ">Failed attempts</th>", ">Created</th>", ">State</th>", "plan")
		mustLack(t, "/tasks", tasks, "Alpha epic", ">Priority</th>", "Go to the open session", "Start planning")

		sessions := s.get("/sessions").Body.String()
		mustContain(t, "/sessions", sessions, "Go to the open session", "with worker W", "Session "+itoa(sid), "opened ", "open")
		mustLack(t, "/sessions", sessions, "Alpha epic", "Failed attempts", ">Priority</th>", "Start planning")
	})

	t.Run("T94: planning starts on Epics and a session opens on Sessions", func(t *testing.T) {
		h := newPlanSetup(t, 2)
		h.choose(itoa(h.pid), "epics")
		page := h.get("/epics").Body.String()
		mustContain(t, "/epics", page, `action="/projects/`+itoa(h.pid)+`/plan"`, `value="1" checked`, `value="2" checked`)
		w := h.post("/projects/"+itoa(h.pid)+"/plan", url.Values{"requirement": {"1", "2"}})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/epics" {
			t.Fatalf("start planning = %d to %q", w.Code, w.Header().Get("Location"))
		}
		mustContain(t, "/epics after planning", h.get("/epics").Body.String(), "plan task #")
		if c := h.claim("plan"); c == nil {
			t.Fatal("no plan task was created")
		}
		page = h.get("/sessions").Body.String()
		mustContain(t, "/sessions", page, `action="/projects/`+itoa(h.pid)+`/sessions"`, "Open a session")
		w = h.post("/projects/"+itoa(h.pid)+"/sessions", url.Values{"worker": {itoa(h.wid)}})
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/sessions/") {
			t.Fatalf("open session = %d to %q", w.Code, w.Header().Get("Location"))
		}
		mustContain(t, "/sessions after open", h.get("/sessions").Body.String(), "Go to the open session", "with worker W")
	})
}

func TestListPagesWithAllProjects(t *testing.T) {
	s := newPlanSetup(t, 2)
	s.propose(epicFor("Alpha epic", 1))
	s.startPlan(2)
	s.openSession(s.pid, s.wid)
	q := s.project("other")
	wid2, _ := s.worker("W2", q)
	n, err := s.st.SaveDraft(q, store.RequirementInput{Title: "Q req", Text: "x", Priority: 3,
		Tests: []store.TestInput{{Title: "Check", How: "run", Expected: "ok", Kind: "automatic"}}}, "user:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.ApproveDraft(q, n, "user:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.StartPlanning(q, []int64{n}, "user:1"); err != nil {
		t.Fatal(err)
	}
	s.openSession(q, wid2)
	s.choose("all", "epics")
	for _, path := range []string{"/epics", "/tasks", "/sessions"} {
		page := s.get(path).Body.String()
		mustContain(t, path, page, "Choose a project first", ">p<", ">other<")
		mustLack(t, path, page, "Start planning with", "Open a session</button>")
	}
	mustContain(t, "/epics", s.get("/epics").Body.String(), "Alpha epic", "(p)", "(other)")
	mustContain(t, "/sessions", s.get("/sessions").Body.String(), "in p, with worker W", "in other, with worker W2")
}

func TestOldProjectAddresses(t *testing.T) {
	h := newHarness(t)
	a, b := h.project("alpha"), h.project("beta")
	t.Run("/projects keeps the choice", func(t *testing.T) {
		h.choose(itoa(b), "requirements")
		w := h.get("/projects")
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/requirements" {
			t.Fatalf("GET /projects = %d to %q", w.Code, w.Header().Get("Location"))
		}
		if got := chosen(t, h.get("/requirements").Body.String()); got != itoa(b) {
			t.Errorf("chosen %s, want %d", got, b)
		}
	})
	t.Run("/projects/{id} chooses that project, also from All projects", func(t *testing.T) {
		for _, from := range []string{"all", itoa(b)} {
			h.choose(from, "requirements")
			w := h.get("/projects/" + itoa(a))
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/requirements" {
				t.Fatalf("GET /projects/%d = %d to %q", a, w.Code, w.Header().Get("Location"))
			}
			if got := chosen(t, h.get("/requirements").Body.String()); got != itoa(a) {
				t.Errorf("from %s: chosen %s, want %d", from, got, a)
			}
		}
	})
	t.Run("an unknown project is 404", func(t *testing.T) {
		if w := h.get("/projects/999"); w.Code != http.StatusNotFound {
			t.Errorf("GET /projects/999 = %d", w.Code)
		}
	})
	t.Run("the menu has no Projects item", func(t *testing.T) {
		page := h.get("/epics").Body.String()
		mustLack(t, "menu", page, `href="/projects"`, `href="/projects/`+itoa(a)+`"`)
	})
}

func TestRefusedPlanningShowsReasonOnEpics(t *testing.T) {
	s := newPlanSetup(t, 2)
	w := s.startPlan()
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "<h1>Epics</h1>") {
		t.Fatalf("nothing picked = %d, not the Epics page", w.Code)
	}
	if !strings.Contains(w.Body.String(), "problems") && !strings.Contains(strings.ToLower(w.Body.String()), "requirement") {
		t.Error("no reason shown")
	}
	if w := s.startPlan(1); w.Code != http.StatusSeeOther {
		t.Fatalf("start planning = %d", w.Code)
	}
	w = s.startPlan(2)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "<h1>Epics</h1>") {
		t.Fatalf("second start = %d, not the Epics page", w.Code)
	}
}
