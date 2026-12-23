package worker_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Drawings in a reply, rendered in the test-run box (the fake podman and
// its fake chromium stand in for the real box here).

// drawEnv is a stand-in box env whose podman is a wrapper that logs every
// command line and every start message, and whose box passed its check.
func drawEnv(t *testing.T, broken bool, runs ...run) (*boxEnv, string) {
	t.Helper()
	b := newStandInEnv(t)
	if err := b.st.ReopenSession(b.sid, b.wid); err != nil {
		t.Fatal(err)
	}
	if len(runs) > 0 {
		b.script(runs...)
	}
	if broken {
		// the start check fails: Claude can't run in the box
		b.box["claude"] = "/opt/fake/missing"
	}
	b.writeSettings()
	log := filepath.Join(t.TempDir(), "podman.log")
	wrap := filepath.Join(t.TempDir(), "podman")
	script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\ntee -a '" + log + ".in' | '" + bins.fakePodman + "' \"$@\"\n"
	if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DRAW_WRAP", wrap)
	return b, log
}

func (b *boxEnv) startDraw(log string) func() {
	cfg := b.boxConfig()
	cfg.Podman = os.Getenv("DRAW_WRAP")
	return b.start(cfg)
}

func html(caption, extra string, w, h int) map[string]any {
	m := map[string]any{"caption": caption, "html": "<html><body><h1>" + extra + "</h1></body></html>"}
	if w > 0 {
		m["width"], m["height"] = w, h
	}
	return m
}

func svg(caption string) map[string]any {
	return map[string]any{"caption": caption, "svg": `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>`}
}

func answerImgs(reply string, imgs ...map[string]any) map[string]any {
	a := answer(reply)
	a["images"] = imgs
	return a
}

// hubSizes are the sizes of the PNG files the hub holds, sorted.
func (e *env) hubSizes() []string {
	e.t.Helper()
	var out []string
	es, _ := os.ReadDir(e.imgDir)
	for _, f := range es {
		b, err := os.ReadFile(filepath.Join(e.imgDir, f.Name()))
		if err != nil {
			continue
		}
		if c, err := png.DecodeConfig(bytes.NewReader(b)); err == nil {
			out = append(out, fmt.Sprintf("%dx%d", c.Width, c.Height))
		}
	}
	sort.Strings(out)
	return out
}

func readLog(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

func (b *boxEnv) drawRuns(log string) int { return strings.Count(readLog(log), " testrun") }

func TestDrawingsAreRendered(t *testing.T) {
	b, log := drawEnv(t, false)
	b.script(run{Usage: b.okUsage(), Sh: picsShell(map[string][]byte{"p.png": testPNG(t, 5)}),
		Output: answerImgs("Here are three.",
			html("The page", "Hello", 640, 480),
			map[string]any{"caption": "From the repo", "path": "p.png"},
			svg("A box"))})
	b.send("Show me.")
	b.startDraw(log)
	b.waitFor("the reply", 60*time.Second, func() bool { return len(b.replies()) == 1 })
	if r := b.lastRun(); r.Outcome != "success" {
		t.Fatalf("run ended %q\n%s", r.Outcome, b.log.String())
	}
	if got := strings.Join(b.hubSizes(), ","); got != "1200x800,4x4,640x480" {
		t.Errorf("the hub holds %s", got)
	}
	b.hubFileOf(testPNG(t, 5))
	// the schema and the prompt offer drawings; the tools are as before
	c := b.calls()[0]
	if !strings.Contains(c.arg("--json-schema"), `"html"`) || !strings.Contains(c.Stdin, "# Drawings") {
		t.Error("a worker with a box does not offer drawings")
	}
	if c.arg("--tools") != "Read,Glob,Grep" {
		t.Errorf("tools changed: %v", c.Args)
	}
	// the box has no network, no socket, and no token anywhere
	pl := readLog(log)
	var line string
	for _, l := range strings.Split(pl, "\n") {
		if strings.HasSuffix(l, " testrun") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no testrun box was started: %s", pl)
	}
	if !strings.Contains(line, "--network none") || strings.Contains(line, "/sock") || strings.Contains(line, "p.sock") {
		t.Errorf("the box's command line: %s", line)
	}
	if strings.Count(pl, " testrun") != 1 {
		t.Errorf("want one box for all drawings: %s", pl)
	}
	if strings.Contains(pl, boxToken) || strings.Contains(readLog(log+".in"), boxToken) || strings.Contains(readLog(log+".in"), "oat01") {
		t.Error("a token reached the box's command line or start message")
	}
	// the run folder and refs are gone
	if es, _ := filepath.Glob(filepath.Join(b.dir, "b", "*")); len(es) != 0 {
		t.Errorf("left behind: %v", es)
	}
	clone, _ := filepath.Glob(filepath.Join(b.dir, "repos", "*"))
	if len(clone) == 0 {
		t.Fatal("no clone")
	}
	refs, _ := exec.Command("git", "-C", clone[0], "for-each-ref", "refs/fh").Output()
	if len(refs) != 0 {
		t.Errorf("refs left behind: %s", refs)
	}
}

func TestDrawingFailureIsCorrected(t *testing.T) {
	b, log := drawEnv(t, false)
	b.script(
		run{Usage: b.okUsage(), Output: answerImgs("First.", html("Login page", "FAKE-FAIL", 0, 0))},
		run{Usage: b.okUsage(), Output: answerImgs("Fixed.", html("Login page", "fine", 300, 200))})
	b.send("Show me.")
	b.startDraw(log)
	b.waitFor("the reply", 60*time.Second, func() bool { return len(b.replies()) == 1 })
	calls := b.calls()
	if len(calls) != 2 {
		t.Fatalf("Claude ran %d times\n%s", len(calls), b.log.String())
	}
	for _, want := range []string{"image 1", "could not be rendered", "page crashed", "without this drawing"} {
		if !strings.Contains(calls[1].Stdin, want) {
			t.Errorf("the correction lacks %q:\n%s", want, calls[1].Stdin)
		}
	}
	if got := b.replies(); len(got) != 1 || got[0] != "Fixed." {
		t.Errorf("replies: %v", got)
	}
	if got := strings.Join(b.hubSizes(), ","); got != "300x200" {
		t.Errorf("the hub holds %s", got)
	}
}

func TestDrawingBadResultsAreRefused(t *testing.T) {
	b, log := drawEnv(t, false)
	b.script(
		run{Usage: b.okUsage(), Output: answerImgs("One.", html("Words", "FAKE-NOT-PNG", 0, 0))},
		run{Usage: b.okUsage(), Output: answerImgs("Two.", html("Huge", "FAKE-HUGE", 0, 0))},
		run{Usage: b.okUsage(), Output: answerImgs("Three.", html("Fine", "ok", 200, 200))})
	b.send("Show me.")
	b.startDraw(log)
	b.waitFor("the reply", 60*time.Second, func() bool { return len(b.replies()) == 1 })
	calls := b.calls()
	if len(calls) != 3 {
		t.Fatalf("Claude ran %d times\n%s", len(calls), b.log.String())
	}
	if !strings.Contains(calls[1].Stdin, "not a PNG") {
		t.Errorf("correction 1: %s", calls[1].Stdin)
	}
	if !strings.Contains(calls[2].Stdin, "too big") {
		t.Errorf("correction 2: %s", calls[2].Stdin)
	}
	if got := strings.Join(b.hubSizes(), ","); got != "200x200" {
		t.Errorf("the hub holds %s", got)
	}
}

func TestDrawingSourceRulesGoBackToClaude(t *testing.T) {
	b, log := drawEnv(t, false)
	both := html("Both", "x", 0, 0)
	both["path"] = "p.png"
	b.script(
		run{Usage: b.okUsage(), Output: answerImgs("One.", both)},
		run{Usage: b.okUsage(), Output: answerImgs("Two.", map[string]any{"caption": "None"})},
		run{Usage: b.okUsage(), Output: answerImgs("Three.", html("Small", "x", 50, 50))},
		run{Usage: b.okUsage(), Output: answerImgs("Four.", html("Fine", "x", 120, 100))})
	b.send("Show me.")
	// three corrections are the most the worker asks for
	b.startDraw(log)
	b.waitFor("the reply", 60*time.Second, func() bool { return len(b.replies()) == 1 })
	calls := b.calls()
	if len(calls) != 4 {
		t.Fatalf("Claude ran %d times\n%s", len(calls), b.log.String())
	}
	for i, want := range []string{"exactly one of path, html and svg", "exactly one of path, html and svg", "100 to 2000"} {
		if !strings.Contains(calls[i+1].Stdin, want) {
			t.Errorf("correction %d lacks %q:\n%s", i+1, want, calls[i+1].Stdin)
		}
	}
	if n := b.drawRuns(log); n != 1 {
		t.Errorf("a box was started %d times for refused sources", n)
	}
}

func TestOnlyPathsWithoutAWorkingBox(t *testing.T) {
	check := func(t *testing.T, b *env, start func(), log string) {
		t.Helper()
		b.send("Show me.")
		start()
		b.waitFor("the reply", 60*time.Second, func() bool { return len(b.replies()) == 1 })
		calls := b.calls()
		if len(calls) != 2 {
			t.Fatalf("Claude ran %d times\n%s", len(calls), b.log.String())
		}
		c := calls[0]
		if strings.Contains(c.arg("--json-schema"), `"html"`) || strings.Contains(c.arg("--json-schema"), `"svg"`) {
			t.Error("the schema offers drawings")
		}
		if strings.Contains(strings.ToLower(c.Stdin), "drawing") || strings.Contains(strings.ToLower(c.arg("--append-system-prompt")), "drawing") {
			sp := c.arg("--append-system-prompt")
			t.Errorf("the prompt speaks of drawings: %q", sp+c.Stdin)
		}
		if !strings.Contains(calls[1].Stdin, "not possible") {
			t.Errorf("the correction lacks the reason:\n%s", calls[1].Stdin)
		}
		if log != "" && strings.Contains(readLog(log), " testrun") {
			t.Error("a box was started for the reply")
		}
	}
	script := func(e *env) {
		e.script(run{Usage: e.okUsage(), Output: answerImgs("One.", svg("A box"))},
			run{Usage: e.okUsage(), Output: answer("Plain.")})
	}
	t.Run("no box in the settings", func(t *testing.T) {
		e := newEnv(t)
		script(e)
		check(t, e, func() { e.start(e.config()) }, "")
	})
	t.Run("the start check failed", func(t *testing.T) {
		b, log := drawEnv(t, true)
		script(b.env)
		check(t, b.env, func() { b.startDraw(log) }, log)
	})
}

func TestRenderedImagesSurviveARestart(t *testing.T) {
	b, log := drawEnv(t, false)
	b.script(run{WaitFile: b.gate(), Usage: b.okUsage(), Output: answerImgs("Drawn.", html("Page", "x", 320, 240))})
	b.send("Show me.")
	stop := b.startDraw(log)
	b.waitFor("Claude to start", 20*time.Second, b.claudeStarted)
	b.down()
	b.release()
	b.waitFor("a failed send", 60*time.Second, func() bool { return strings.Contains(b.log.String(), "sending the report failed") })
	data, err := os.ReadFile(filepath.Join(b.dir, "state", "report.json"))
	if err != nil || !strings.Contains(string(data), `"data"`) || !strings.Contains(string(data), "repo_url") {
		t.Fatalf("the saved report: %v %s", err, data)
	}
	if n := b.drawRuns(log); n != 1 {
		t.Fatalf("%d boxes before the restart", n)
	}
	stop()
	b.startDraw(log)
	b.waitFor("the restarted worker to find the report", 20*time.Second, func() bool {
		return strings.Contains(b.log.String(), "sending the report saved before the restart")
	})
	b.up()
	b.advanceUntil("the report", time.Second, 2*time.Minute, func() bool { return len(b.replies()) == 1 })
	if n := len(b.calls()); n != 1 {
		t.Errorf("Claude ran %d times", n)
	}
	if n := b.drawRuns(log); n != 1 {
		t.Errorf("rendered again after the restart: %d boxes", n)
	}
	if got := strings.Join(b.hubSizes(), ","); got != "320x240" {
		t.Errorf("the hub holds %s", got)
	}
	_ = base64.StdEncoding
}

// With the real box image: skipped where podman is missing. The image
// needs Chromium for drawings; without it Claude is told so.
func TestDrawingInTheRealBox(t *testing.T) {
	b := newBoxEnv(t)
	b.script(
		run{Usage: b.okUsage(), Output: answerImgs("Drawn.", svg("A box"))},
		run{Usage: b.okUsage(), Output: answer("Plain.")})
	b.send("Show me.")
	b.start(b.boxConfig())
	b.waitFor("a reply", 3*time.Minute, func() bool { return len(b.replies()) == 1 })
	if calls := b.calls(); len(calls) == 2 && !strings.Contains(calls[1].Stdin, "no browser") {
		t.Errorf("the correction does not say why:\n%s", calls[1].Stdin)
	}
}
