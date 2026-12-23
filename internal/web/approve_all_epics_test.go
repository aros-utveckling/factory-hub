package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

var (
	epicFormRE   = regexp.MustCompile(`(?s)<form class="accept-all"[^>]*action="([^"]*)">(.*?)</form>`)
	epicFieldRE  = regexp.MustCompile(`name="(epic|token)" value="([^"]*)"`)
	epicButtonRE = regexp.MustCompile(`Approve all \((\d+)\)`)
)

func epicForm(t *testing.T, page string) (string, url.Values) {
	t.Helper()
	m := epicFormRE.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no Approve all form on the page")
	}
	v := url.Values{}
	for _, f := range epicFieldRE.FindAllStringSubmatch(m[2], -1) {
		v.Add(f[1], html.UnescapeString(f[2]))
	}
	return html.UnescapeString(m[1]), v
}

func hasApproveAll(page string) bool { return epicButtonRE.MatchString(page) }

func (s planSetup) splitTasks(e store.Epic) int {
	s.t.Helper()
	ts, err := s.st.Tasks(e.ProjectID)
	if err != nil {
		s.t.Fatal(err)
	}
	n := 0
	for _, t := range ts {
		if t.EpicID == e.ID && t.Kind == store.KindSplit {
			n++
		}
	}
	return n
}

func (s planSetup) editEpic(e store.Epic, title string) {
	s.t.Helper()
	s.mustPost("/epics/"+itoa(e.ID)+"/edit", url.Values{"title": {title}, "goal": {e.Goal}, "criteria": {e.Criteria},
		"test_note": {e.TestNote}, "priority": {"3"}, "requirement": {itoa(e.Requirements[0].Number)}})
}

func TestApproveAllEpics(t *testing.T) {
	t.Run("T175: all proposed epics are approved", func(t *testing.T) {
		s := newPlanSetup(t, 3)
		es := s.propose(epicFor("A", 1), epicFor("B", 2), epicFor("C", 3))
		s.mustPost("/epics/"+itoa(es[2].ID)+"/reject", url.Values{"feedback": {"no"}})
		p2 := s.project("second")
		s2 := planSetup{harness: s.harness, pid: p2}
		s2.wid, s2.wk = s.worker("W3", p2)
		s2.approve("Other")
		other := s2.propose(epicFor("Other", 1))[0]

		s.choose(itoa(s.pid), "epics")
		page := s.get("/epics").Body.String()
		if m := epicButtonRE.FindStringSubmatch(page); m == nil || m[1] != "2" {
			t.Fatalf("button: %v", m)
		}
		action, form := epicForm(t, page)
		if w := s.post(action, form); w.Code != http.StatusSeeOther {
			t.Fatalf("approve all: %d %s", w.Code, w.Body.String())
		}
		for _, e := range es[:2] {
			got := s.epic(e.ID)
			if got.State != store.EpicApproved {
				t.Errorf("E%d is %s", e.Number, got.State)
			}
			if n := s.splitTasks(got); n != 1 {
				t.Errorf("E%d has %d split tasks", e.Number, n)
			}
		}
		if got := s.epic(es[2].ID).State; got != store.EpicRejected {
			t.Errorf("rejected epic is %s", got)
		}
		if got, _ := s.st.Epic(other.ID); got.State != store.EpicProposed {
			t.Errorf("other project's epic is %s", got.State)
		}
		if hasApproveAll(s.get("/epics").Body.String()) {
			t.Error("button still shown")
		}
	})

	t.Run("T176: not offered with All projects", func(t *testing.T) {
		s := newPlanSetup(t, 1)
		s.propose(epicFor("A", 1))
		p2 := s.project("second")
		s2 := planSetup{harness: s.harness, pid: p2}
		s2.wid, s2.wk = s.worker("W3", p2)
		s2.approve("Other")
		s2.propose(epicFor("Other", 1))
		s.choose("all", "epics")
		if hasApproveAll(s.get("/epics").Body.String()) {
			t.Error("button offered")
		}
	})

	t.Run("T177: new or changed epics are left", func(t *testing.T) {
		s := newPlanSetup(t, 3)
		es := s.propose(epicFor("A", 1), epicFor("B", 2))
		s.choose(itoa(s.pid), "epics")
		action, old := epicForm(t, s.get("/epics").Body.String())
		s.editEpic(es[1], "B edited")
		s.propose(epicFor("C", 3))
		w := s.post(action, old)
		if w.Code != http.StatusOK {
			t.Fatalf("answer %d", w.Code)
		}
		body := w.Body.String()
		for _, want := range []string{"B edited", "it has changed since the page was shown", "it is new since the page was shown"} {
			if !strings.Contains(body, want) {
				t.Errorf("page lacks %q", want)
			}
		}
		got := s.epics()
		if got[0].State != store.EpicApproved || got[1].State != store.EpicProposed || got[2].State != store.EpicProposed {
			t.Errorf("states %s %s %s", got[0].State, got[1].State, got[2].State)
		}
	})

	t.Run("button shows with proposed unticked and ticks are kept", func(t *testing.T) {
		s := newPlanSetup(t, 2)
		es := s.propose(epicFor("A", 1), epicFor("B", 2))
		s.mustPost("/epics/"+itoa(es[1].ID)+"/approve", nil)
		s.choose(itoa(s.pid), "epics")
		page := s.get("/epics?filter=1&state=approved").Body.String()
		if !hasApproveAll(page) || !strings.Contains(page, "Approve all (1)") {
			t.Fatal("no button with one proposed epic")
		}
		action, form := epicForm(t, page)
		if !strings.Contains(action, "state=approved") || !strings.Contains(action, "filter=1") {
			t.Errorf("action loses the ticks: %s", action)
		}
		w := s.post(action, form)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/epics?filter=1&state=approved" {
			t.Errorf("answer %d to %q", w.Code, w.Header().Get("Location"))
		}
	})

	t.Run("a rejected epic is named, pressing twice makes one split task, foreign epic ignored", func(t *testing.T) {
		s := newPlanSetup(t, 2)
		es := s.propose(epicFor("A", 1), epicFor("B", 2))
		s.choose(itoa(s.pid), "epics")
		action, old := epicForm(t, s.get("/epics").Body.String())
		s.mustPost("/epics/"+itoa(es[1].ID)+"/reject", url.Values{"feedback": {"no"}})
		old.Add("epic", "99")
		old.Add("token", "x")
		w := s.post(action, old)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "it is no longer proposed") {
			t.Fatalf("answer %d: %s", w.Code, w.Body.String())
		}
		again := s.post(action, old)
		if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "it is no longer proposed") {
			t.Fatalf("second press: %d", again.Code)
		}
		if n := s.splitTasks(s.epic(es[0].ID)); n != 1 {
			t.Errorf("%d split tasks", n)
		}
		if n := s.splitTasks(s.epic(es[1].ID)); n != 0 {
			t.Errorf("rejected epic has %d split tasks", n)
		}
	})

	t.Run("an epic with a dependency has a waiting split task", func(t *testing.T) {
		s := newPlanSetup(t, 2)
		a, b := epicFor("A", 1), epicFor("B", 2)
		a.Key, b.Key, b.DependsOn = "E1", "E2", []string{"E1"}
		s.propose(a, b)
		s.choose(itoa(s.pid), "epics")
		action, form := epicForm(t, s.get("/epics").Body.String())
		if w := s.post(action, form); w.Code != http.StatusSeeOther {
			t.Fatalf("answer %d %s", w.Code, w.Body.String())
		}
		es := s.epics()
		ts, _ := s.st.Tasks(s.pid)
		for _, tk := range ts {
			if tk.EpicID == es[1].ID && tk.Kind == store.KindSplit && tk.State != store.TaskWaiting {
				t.Errorf("dependent split task is %s", tk.State)
			}
			if tk.EpicID == es[0].ID && tk.Kind == store.KindSplit && tk.State != store.TaskReady {
				t.Errorf("first split task is %s", tk.State)
			}
		}
	})
}
