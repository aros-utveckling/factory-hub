package worker_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Diagrams on proposed epics (R42): a plan answer gives each epic images by
// repo path or as a drawing.

func epicOut(key, title string, imgs ...map[string]any) map[string]any {
	m := map[string]any{"key": key, "title": title, "goal": "A game that saves", "criteria": "Saving works",
		"test_note": "Builds T1 as a unit test", "priority": 4, "requirements": []int{1}, "depends_on": []string{}}
	if len(imgs) > 0 {
		m["images"] = imgs
	}
	return m
}

func planWith(epics ...map[string]any) map[string]any {
	es := []any{}
	for _, e := range epics {
		es = append(es, e)
	}
	return map[string]any{"summary": "Planned.", "not_covered": []any{}, "epics": es}
}

func (e *env) getPage(path string) (int, string) {
	e.t.Helper()
	resp, err := e.human().Get(e.url() + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPlanDiagrams(t *testing.T) {
	t.Run("T138: diagrams on a proposed epic", func(t *testing.T) {
		e := planningEnv(t)
		e.script(run{Usage: e.okUsage(), Sh: picsShell(map[string][]byte{"flow.png": testPNG(t, 1), "data.png": testPNG(t, 2)}),
			Output: planWith(
				epicOut("E1", "Saving", map[string]any{"caption": "The save flow", "path": "flow.png"}, map[string]any{"caption": "The data layout", "path": "data.png"}),
				epicOut("E2", "Loading"))})
		e.start(e.config())
		e.waitFor("two proposed epics", 10*time.Second, func() bool { return len(e.epics()) == 2 })
		es := e.epics()
		for _, ep := range es {
			if ep.State != "proposed" {
				t.Errorf("epic %d is %s", ep.ID, ep.State)
			}
		}
		imgs, err := e.st.EpicImages(es[0].ID)
		if err != nil || len(imgs) != 2 {
			t.Fatalf("diagrams: %v %v", imgs, err)
		}
		code, page := e.getPage("/epics/" + itoa64(es[0].ID))
		if code != 200 || !strings.Contains(page, "The save flow") || !strings.Contains(page, "The data layout") {
			t.Fatalf("the epic page lacks the diagrams: %d", code)
		}
		for _, im := range imgs {
			href := "/epics/" + itoa64(es[0].ID) + "/images/" + itoa64(im.ID)
			if !strings.Contains(page, `href="`+href+`"`) {
				t.Errorf("no link to full size: %s", href)
			}
			if c, _ := e.getPage(href); c != 200 {
				t.Errorf("full size %s: %d", href, c)
			}
		}
		e.hubFileOf(testPNG(t, 1))
		e.hubFileOf(testPNG(t, 2))
		if r := e.tasksOfKind("plan"); len(r) != 1 || e.lastRun().Outcome != "success" {
			t.Fatalf("the plan run did not succeed")
		}
		_, page2 := e.getPage("/epics/" + itoa64(es[1].ID))
		if strings.Contains(page2, "Diagrams") || strings.Contains(page2, "/images/") {
			t.Error("the second epic shows diagrams")
		}
		if got, _ := e.st.EpicImages(es[1].ID); len(got) != 0 {
			t.Errorf("the second epic holds %d diagrams", len(got))
		}
	})

	t.Run("T139: a bad diagram is refused", func(t *testing.T) {
		e := planningEnv(t)
		e.script(
			run{Usage: e.okUsage(), Sh: "echo just words > notes.txt; " + picsShell(map[string][]byte{"ok.png": testPNG(t, 3)}),
				Output: planWith(epicOut("E1", "Saving", map[string]any{"caption": "Notes", "path": "notes.txt"}))},
			run{Usage: e.okUsage(), Output: planWith(epicOut("E1", "Saving", map[string]any{"caption": "The flow", "path": "ok.png"}))})
		e.start(e.config())
		e.waitFor("the epic", 10*time.Second, func() bool { return len(e.epics()) == 1 })
		calls := e.calls()
		if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "refused") || !strings.Contains(calls[1].Stdin, "epic 1, image 1") {
			t.Fatalf("the correction lacks the hub's reason: %+v", calls)
		}
		if r := e.lastRun(); r.Outcome != "success" {
			t.Fatalf("run ended %q", r.Outcome)
		}
		imgs, _ := e.st.EpicImages(e.epics()[0].ID)
		if len(imgs) != 1 {
			t.Fatalf("diagrams: %d", len(imgs))
		}
		e.hubFileOf(testPNG(t, 3))
		if n := e.hubFiles(); n != 1 {
			t.Errorf("the hub holds %d files", n)
		}
	})

	t.Run("T140: the planner knows it can add diagrams", func(t *testing.T) {
		e := planningEnv(t)
		e.script(run{Usage: e.okUsage(), Output: planOut})
		e.start(e.config())
		e.waitFor("the epic", 10*time.Second, func() bool { return len(e.epics()) == 1 })
		c := e.calls()[0]
		p := strings.ToLower(c.Stdin)
		if !strings.Contains(p, "diagrams with captions") || !strings.Contains(p, "optional") || !strings.Contains(p, "help") {
			t.Errorf("the prompt does not offer diagrams:\n%s", c.Stdin)
		}
		if strings.Contains(c.arg("--json-schema"), `"html"`) || strings.Contains(p, "drawing") {
			t.Error("a worker without a box offers drawings")
		}
		if !strings.Contains(c.arg("--json-schema"), `"images"`) {
			t.Error("the schema has no images")
		}
		if c.arg("--tools") != "Read,Glob,Grep" {
			t.Errorf("tools changed: %v", c.Args)
		}
	})
}

func TestPlanWithoutImagesIsAsBefore(t *testing.T) {
	e := planningEnv(t)
	e.script(run{Usage: e.okUsage(), Output: planOut})
	e.start(e.config())
	e.waitFor("the epic", 10*time.Second, func() bool { return len(e.epics()) == 1 })
	if n := e.hubFiles(); n != 0 {
		t.Errorf("the hub holds %d files", n)
	}
}

func TestPlanDrawingWithoutABox(t *testing.T) {
	e := planningEnv(t)
	e.script(
		run{Usage: e.okUsage(), Output: planWith(epicOut("E1", "Saving", svg("A box")))},
		run{Usage: e.okUsage(), Output: planOut})
	e.start(e.config())
	e.waitFor("the epic", 10*time.Second, func() bool { return len(e.epics()) == 1 })
	calls := e.calls()
	if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "epic 1, image 1") || !strings.Contains(calls[1].Stdin, "not possible") {
		t.Fatalf("the correction lacks the reason: %+v", calls)
	}
}

func TestPlanDrawingIsRendered(t *testing.T) {
	b, log := drawEnv(t, false)
	if err := b.st.CloseSession(b.sid, "user:1"); err != nil {
		t.Fatal(err)
	}
	addPlan(b.env)
	b.script(run{Usage: b.okUsage(), Sh: picsShell(map[string][]byte{"p.png": testPNG(t, 5)}),
		Output: planWith(
			epicOut("E1", "Saving", html("The page", "Hello", 640, 480), map[string]any{"caption": "From the repo", "path": "p.png"}),
			epicOut("E2", "Loading", svg("A box")))})
	b.startDraw(log)
	b.waitFor("two epics", 60*time.Second, func() bool { return len(b.epics()) == 2 })
	if got := strings.Join(b.hubSizes(), ","); got != "1200x800,4x4,640x480" {
		t.Errorf("the hub holds %s", got)
	}
	c := b.calls()[0]
	if !strings.Contains(c.arg("--json-schema"), `"html"`) || !strings.Contains(c.Stdin, "html") {
		t.Error("a worker with a box does not offer drawings")
	}
	if c.arg("--tools") != "Read,Glob,Grep" {
		t.Errorf("tools changed: %v", c.Args)
	}
	if n := strings.Count(readLog(log), " testrun"); n != 1 {
		t.Errorf("want one box for all drawings, got %d", n)
	}
	if es, _ := filepath.Glob(filepath.Join(b.dir, "b", "*")); len(es) != 0 {
		t.Errorf("left behind: %v", es)
	}
}

// hubFiles counts the image files in the hub's folder (not its marker).
func (e *env) hubFiles() int {
	es, _ := os.ReadDir(e.imgDir)
	n := 0
	for _, f := range es {
		if !strings.HasPrefix(f.Name(), ".") {
			n++
		}
	}
	return n
}
