package web

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

var epicStates = []string{"proposed", "approved", "active", "paused", "review", "accepted", "done", "rejected", "cancelled"}
var taskStates = []string{"waiting", "ready", "running", "failed", "done", "skipped", "cancelled"}

var boxRE = regexp.MustCompile(`<input type="checkbox" name="state" value="([a-z]+)"( checked)?`)

// boxes reads the state checkboxes of a page's main part.
func boxes(t *testing.T, body string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	var order []string
	for _, m := range boxRE.FindAllStringSubmatch(mainOf(t, body), -1) {
		out[m[1]] = m[2] != ""
		order = append(order, m[1])
	}
	if len(order) != len(out) {
		t.Errorf("a state checkbox is repeated: %v", order)
	}
	return out
}

// listed says which of the ids have a row link inside main.
func listed(t *testing.T, body, prefix string, ids map[string]int64) map[string]bool {
	t.Helper()
	m := mainOf(t, body)
	out := map[string]bool{}
	for state, id := range ids {
		out[state] = strings.Contains(m, `href="`+prefix+itoa(id)+`"`)
	}
	return out
}

type stateData struct {
	planSetup
	epics, tasks map[string]int64
}

func seedStates(t *testing.T) stateData {
	s := newPlanSetup(t, 9)
	var eps []fakeworker.Epic
	for i := int64(1); i <= 9; i++ {
		eps = append(eps, epicFor("Goal "+itoa(i), i))
	}
	list := s.propose(eps...)
	d := stateData{planSetup: s, epics: map[string]int64{}, tasks: map[string]int64{}}
	for i, st := range epicStates {
		if _, err := s.st.DB().Exec(`UPDATE epics SET state = ? WHERE id = ?`, st, list[i].ID); err != nil {
			t.Fatal(err)
		}
		d.epics[st] = list[i].ID
	}
	for _, st := range taskStates {
		task := s.addBuildTask(list[0], "Task "+st)
		s.setState(task.ID, st)
		d.tasks[st] = task.ID
	}
	return d
}

func tickedPath(path string, states ...string) string {
	q := url.Values{"filter": {"1"}}
	for _, s := range states {
		q.Add("state", s)
	}
	return path + "?" + q.Encode()
}

func checkPage(t *testing.T, where, body, prefix string, all []string, ids map[string]int64, ticked map[string]bool) {
	t.Helper()
	b := boxes(t, body)
	if len(b) != len(all) {
		t.Errorf("%s: %d checkboxes, want %d", where, len(b), len(all))
	}
	rows := listed(t, body, prefix, ids)
	for _, st := range all {
		on, has := b[st]
		if !has || on != ticked[st] {
			t.Errorf("%s: checkbox %s = %v (present %v), want %v", where, st, on, has, ticked[st])
		}
		if rows[st] != ticked[st] {
			t.Errorf("%s: row of %s shown = %v, want %v", where, st, rows[st], ticked[st])
		}
	}
}

func setOf(all []string, in ...string) map[string]bool {
	m := map[string]bool{}
	for _, s := range all {
		m[s] = false
	}
	for _, s := range in {
		m[s] = true
	}
	return m
}

func TestStateCheckboxes(t *testing.T) {
	d := seedStates(t)
	d.choose(itoa(d.pid), "home")
	epicDefault := setOf(epicStates, "proposed", "approved", "active", "paused", "review", "accepted")
	taskDefault := setOf(taskStates, "waiting", "ready", "running", "failed")

	t.Run("T100: default for epics", func(t *testing.T) {
		checkPage(t, "/epics", d.get("/epics").Body.String(), "/epics/", epicStates, d.epics, epicDefault)
	})
	t.Run("T101: default for tasks", func(t *testing.T) {
		checkPage(t, "/tasks", d.get("/tasks").Body.String(), "/tasks/", taskStates, d.tasks, taskDefault)
	})
	t.Run("T102: ticking and unticking states", func(t *testing.T) {
		for _, c := range []struct {
			path, prefix string
			all          []string
			ids          map[string]int64
		}{{"/epics", "/epics/", epicStates, d.epics}, {"/tasks", "/tasks/", taskStates, d.tasks}} {
			p := tickedPath(c.path, "done")
			checkPage(t, p, d.get(p).Body.String(), c.prefix, c.all, c.ids, setOf(c.all, "done"))
			p = tickedPath(c.path, c.all...)
			checkPage(t, p, d.get(p).Body.String(), c.prefix, c.all, c.ids, setOf(c.all, c.all...))
		}
	})
	t.Run("no state ticked", func(t *testing.T) {
		for _, c := range []struct {
			path, prefix, want string
			all                []string
			ids                map[string]int64
		}{{"/epics", "/epics/", "No epic has a ticked state.", epicStates, d.epics}, {"/tasks", "/tasks/", "No task has a ticked state.", taskStates, d.tasks}} {
			body := d.get(c.path + "?filter=1").Body.String()
			checkPage(t, c.path, body, c.prefix, c.all, c.ids, setOf(c.all))
			mustContain(t, c.path, mainOf(t, body), c.want)
			mustLack(t, c.path, mainOf(t, body), "yet.")
			// The dropdown form carries the empty filter, and the switch keeps it.
			loc, after := switchWith(t, d.harness, c.path+"?filter=1", "all")
			if loc != c.path+"?filter=1" {
				t.Errorf("switch led to %s", loc)
			}
			checkPage(t, loc, after, c.prefix, c.all, c.ids, setOf(c.all))
		}
	})
	t.Run("unknown states are ignored", func(t *testing.T) {
		body := d.get("/epics?filter=1&state=done&state=bogus&state=ready").Body.String()
		checkPage(t, "epics", body, "/epics/", epicStates, d.epics, setOf(epicStates, "done"))
		w := d.post("/choice", url.Values{"project": {itoa(d.pid)}, "page": {"epics"}, "filter": {"1"}, "state": {"done", "bogus", "ready", "done"}})
		if loc := w.Header().Get("Location"); loc != "/epics?filter=1&state=done" {
			t.Errorf("redirect %q", loc)
		}
		w = d.post("/choice", url.Values{"project": {itoa(d.pid)}, "page": {"tasks"}, "state": {"done"}})
		if loc := w.Header().Get("Location"); loc != "/tasks" {
			t.Errorf("without filter: redirect %q", loc)
		}
		w = d.post("/choice", url.Values{"project": {itoa(d.pid)}, "page": {"sessions"}, "filter": {"1"}, "state": {"done"}})
		if loc := w.Header().Get("Location"); loc != "/sessions" {
			t.Errorf("other page: redirect %q", loc)
		}
	})
	t.Run("menu links have no query", func(t *testing.T) {
		mustContain(t, "menu", d.get("/epics").Body.String(), `<a href="/epics"`, `<a href="/tasks"`)
	})
}

// switchWith submits the dropdown form of the page at path, as found, to
// the project (an id or "all"), and follows the redirect.
func switchWith(t *testing.T, h *harness, path, project string) (string, string) {
	t.Helper()
	body := h.get(path).Body.String()
	i := strings.Index(body, `action="/choice"`)
	if i < 0 {
		t.Fatalf("%s: no dropdown form", path)
	}
	form := body[i : i+strings.Index(body[i:], "</form>")]
	vals := url.Values{"project": {project}}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
		vals.Add(m[1], m[2])
	}
	w := h.post("/choice", vals)
	loc := w.Header().Get("Location")
	if w.Code != 303 || loc == "" {
		t.Fatalf("switch = %d", w.Code)
	}
	return loc, h.get(loc).Body.String()
}

func TestStateCheckboxesTwoProjects(t *testing.T) {
	h := newHarness(t)
	type proj struct {
		s          planSetup
		done, redy int64
	}
	var ps []proj
	for _, name := range []string{"Alpha", "Bravo"} {
		pid := h.project(name)
		wid, wk := h.worker("W"+name, pid)
		s := planSetup{harness: h, pid: pid, wid: wid, wk: wk}
		s.approve("Req " + name)
		e := s.propose(epicFor("Goal "+name, 1))[0]
		a, b := s.addBuildTask(e, "Done "+name), s.addBuildTask(e, "Ready "+name)
		s.setState(a.ID, store.TaskDone)
		ps = append(ps, proj{s, a.ID, b.ID})
	}
	t.Run("T103: switching project keeps the states", func(t *testing.T) {
		h.choose(itoa(ps[0].s.pid), "home")
		loc, body := switchWith(t, h, tickedPath("/tasks", "done"), itoa(ps[1].s.pid))
		if loc != tickedPath("/tasks", "done") {
			t.Fatalf("switch led to %s", loc)
		}
		ids := map[string]int64{"b-done": ps[1].done, "b-ready": ps[1].redy, "a-done": ps[0].done, "a-ready": ps[0].redy}
		got := listed(t, body, "/tasks/", ids)
		if !got["b-done"] || got["b-ready"] || got["a-done"] || got["a-ready"] {
			t.Errorf("rows after the switch: %v", got)
		}
		if b := boxes(t, body); !b["done"] || len(b) != 7 || strings.Count(mainOf(t, body), " checked") != 1 {
			t.Errorf("ticks after the switch: %v", b)
		}
		loc, body = switchWith(t, h, loc, "all")
		got = listed(t, body, "/tasks/", ids)
		if !got["b-done"] || !got["a-done"] || got["b-ready"] || got["a-ready"] {
			t.Errorf("rows with All projects: %v (%s)", got, loc)
		}
	})
	t.Run("no filter, no query", func(t *testing.T) {
		h.choose(itoa(ps[0].s.pid), "home")
		if loc, _ := switchWith(t, h, "/tasks", itoa(ps[1].s.pid)); loc != "/tasks" {
			t.Errorf("redirect %q", loc)
		}
	})
}

func TestEpicsPagePlanningWithNothingTicked(t *testing.T) {
	s := newPlanSetup(t, 2)
	s.choose(itoa(s.pid), "home")
	page := mainOf(t, s.get("/epics?filter=1").Body.String())
	mustContain(t, "no plan task", page, `action="/projects/`+itoa(s.pid)+`/plan"`, "No epics yet.")
	s.mustPost("/projects/"+itoa(s.pid)+"/plan", url.Values{"requirement": {"1"}})
	page = mainOf(t, s.get("/epics?filter=1").Body.String())
	mustContain(t, "open plan task", page, "plan task #")
	mustLack(t, "open plan task", page, `action="/projects/`+itoa(s.pid)+`/plan"`)
}
