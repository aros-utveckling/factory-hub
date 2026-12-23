package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
)

var allSixSteps = []string{"approve_drafts", "start_planning", "approve_epics", "accept_epics", "approve_protected", "release"}

// ticked returns the keys of the checked boxes on an Edit project page, and
// how many step boxes the page has and how many of those are disabled.
func ticked(t *testing.T, body string) (on []string, boxes, disabled int) {
	t.Helper()
	for _, m := range regexp.MustCompile(`<input type="checkbox" name="step" value="([a-z_]+)"([^>]*)>`).FindAllStringSubmatch(body, -1) {
		boxes++
		if strings.Contains(m[2], "checked") {
			on = append(on, m[1])
		}
		if strings.Contains(m[2], "disabled") {
			disabled++
		}
	}
	return
}

func (h *harness) editPage(p int64) string {
	h.t.Helper()
	w := h.get("/projects/" + itoa(p) + "/edit")
	if w.Code != http.StatusOK {
		h.t.Fatalf("Edit project = %d", w.Code)
	}
	return w.Body.String()
}

func TestAutoSteps(t *testing.T) {
	t.Run("T148: all off by default", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("new")
		on, boxes, disabled := ticked(t, h.editPage(p))
		if len(on) != 0 || boxes != 6 || disabled != 3 {
			t.Fatalf("new project: on %v, %d boxes, %d disabled", on, boxes, disabled)
		}
		if !strings.Contains(h.editPage(p), "Comes later") {
			t.Error("no note that the last three come later")
		}

		dump, err := os.ReadFile("../store/testdata/hub-0.4.0.sql")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		db, err := sql.Open("sqlite", filepath.Join(dir, "factory-hub.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(dump)); err != nil {
			t.Fatal(err)
		}
		db.Close()
		clk := clock.NewFake(time.Date(2026, 12, 1, 9, 10, 0, 0, time.UTC))
		srv, st, stub := newTestServerAt(t, dir, clk)
		stub.grant("42")
		old := &harness{t: t, dir: dir, srv: srv, st: st, clk: clk, stub: stub}
		old.signIn()
		ps, err := st.Projects()
		if err != nil || len(ps) == 0 {
			t.Fatalf("projects: %v %v", ps, err)
		}
		on, boxes, _ = ticked(t, old.editPage(ps[0].ID))
		if len(on) != 0 || boxes != 6 {
			t.Fatalf("upgraded project: on %v, %d boxes", on, boxes)
		}
	})

	t.Run("T149: ticks are saved for one project only", func(t *testing.T) {
		h := newHarness(t)
		a, b := h.project("a"), h.project("b")
		h.mustPost("/projects/"+itoa(a)+"/automatic-steps", url.Values{"step": {"approve_drafts", "approve_epics"}})
		body := h.editPage(a)
		on, _, _ := ticked(t, body)
		if strings.Join(on, ",") != "approve_drafts,approve_epics" {
			t.Fatalf("first project: %v", on)
		}
		if !strings.Contains(body, "2026-12-01 10:00 CET") || !strings.Contains(body, "approve requirement drafts: on") {
			t.Errorf("history missing: %s", body)
		}
		bodyB := h.editPage(b)
		if on, _, _ := ticked(t, bodyB); len(on) != 0 || strings.Contains(bodyB, ": on") {
			t.Fatalf("second project: %v", on)
		}
		// Same ticks again: no new line. Unticking: one.
		h.mustPost("/projects/"+itoa(a)+"/automatic-steps", url.Values{"step": {"approve_epics", "approve_drafts"}})
		if evs, _ := h.st.AutoStepEvents(a); len(evs) != 2 {
			t.Fatalf("unchanged save: %d events", len(evs))
		}
		h.mustPost("/projects/"+itoa(a)+"/automatic-steps", url.Values{"step": {"approve_epics"}})
		if evs, _ := h.st.AutoStepEvents(a); len(evs) != 3 || evs[0].On {
			t.Fatalf("untick: %+v", evs)
		}
	})

	t.Run("T151: a worker can't change the ticks", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("p")
		_, token, err := h.st.CreateWorker("w")
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/projects/" + itoa(p) + "/automatic-steps", "/projects/" + itoa(p) + "/edit"} {
			form := url.Values{"step": allSixSteps, "name": {"hacked"}, "repo_url": {"x"}, "base_branch": {"x"}, "test_approach": {"x"}}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			h.srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
				t.Fatalf("%s: %d", path, w.Code)
			}
		}
		if on, _, _ := ticked(t, h.editPage(p)); len(on) != 0 {
			t.Fatalf("ticks changed: %v", on)
		}
		if evs, _ := h.st.AutoStepEvents(p); len(evs) != 0 {
			t.Fatalf("history: %+v", evs)
		}
		if got, _ := h.st.Project(p); got.Name != "p" {
			t.Fatalf("project changed: %q", got.Name)
		}
	})

	t.Run("steps that come later are refused and nothing is saved", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("p")
		for _, bad := range []string{"accept_epics", "approve_protected", "release", "nonsense"} {
			w := h.post("/projects/"+itoa(p)+"/automatic-steps", url.Values{"step": {"approve_drafts", bad}})
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: %d", bad, w.Code)
			}
		}
		if on, _, _ := ticked(t, h.editPage(p)); len(on) != 0 {
			t.Fatalf("saved %v", on)
		}
		if evs, _ := h.st.AutoStepEvents(p); len(evs) != 0 {
			t.Fatalf("history: %+v", evs)
		}
	})

	t.Run("the ordinary project form keeps the ticks", func(t *testing.T) {
		h := newHarness(t)
		p := h.project("p")
		h.mustPost("/projects/"+itoa(p)+"/automatic-steps", url.Values{"step": {"start_planning"}})
		h.mustPost("/projects/"+itoa(p)+"/edit", url.Values{"name": {"p2"}, "repo_url": {"r"}, "base_branch": {"main"}, "test_approach": {"t"}})
		if on, _, _ := ticked(t, h.editPage(p)); strings.Join(on, ",") != "start_planning" {
			t.Fatalf("ticks: %v", on)
		}
	})
}
