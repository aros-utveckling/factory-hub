package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

func TestA39_ProjectFormRequiresFields(t *testing.T) {
	h := newHarness(t)
	full := url.Values{"name": {"Game"}, "repo_url": {"git@x:game"}, "base_branch": {"main"}, "test_approach": {"unit tests"}}
	for _, missing := range []string{"name", "repo_url", "base_branch", "test_approach"} {
		form := url.Values{}
		for k, v := range full {
			if k != missing {
				form[k] = v
			}
		}
		if w := h.post("/projects", form); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("without %s: %d", missing, w.Code)
		}
	}
	if ps, _ := h.st.Projects(); len(ps) != 0 {
		t.Fatalf("refused forms created %d projects", len(ps))
	}
	w := h.post("/projects", full)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("complete form: %d %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "/requirements" {
		t.Fatalf("created project leads to %q, want /requirements", loc)
	}
	ps, _ := h.st.Projects()
	if page := h.get("/projects/" + itoa(ps[0].ID) + "/edit"); !strings.Contains(page.Body.String(), "git@x:game") {
		t.Fatalf("Edit project: %s", page.Body.String())
	}
}

// B27 (human part): the human sets the test command; Edit project
// shows it with who and when. The build report part is in build_test.go.
func TestB27_HumanSetsTestCommand(t *testing.T) {
	h := newHarness(t)
	p := h.project("snake")
	h.mustPost("/projects/"+itoa(p)+"/test-command", url.Values{"command": {"npm test"}})
	h.clk.Advance(time.Minute)
	h.mustPost("/projects/"+itoa(p)+"/test-command", url.Values{"command": {"npm test && npm run test:e2e"}})
	body := h.get("/projects/" + itoa(p) + "/edit").Body.String()
	for _, want := range []string{"<code>npm test &amp;&amp; npm run test:e2e</code>", "<code>npm test</code>", "2026-12-01 10:01 CET"} {
		if !strings.Contains(body, want) {
			t.Errorf("Edit project lacks %q", want)
		}
	}
	evs, err := h.st.TestCommandEvents(p)
	if err != nil || len(evs) != 2 || evs[0].Who != store.UserActor(42) {
		t.Fatalf("history: %+v %v", evs, err)
	}
}
