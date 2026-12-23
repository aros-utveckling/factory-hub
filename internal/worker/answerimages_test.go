package worker_test

import (
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Pictures from the repo in a reply (R34).

var liveStamp = regexp.MustCompile(`/live\?since=([0-9a-f]+)`)

// writeShell makes a shell command that creates the repo pictures in the
// clone, as Claude's work (the repo in tests has no pictures).
func picsShell(files map[string][]byte) string {
	var cmds []string
	for name, data := range files {
		cmds = append(cmds, "echo "+base64.StdEncoding.EncodeToString(data)+" | base64 -d > "+name)
	}
	return strings.Join(cmds, "; ")
}

func (e *env) liveBody(since string) string {
	e.t.Helper()
	resp, err := e.human().Get(e.url() + "/sessions/" + itoa64(e.sid) + "/live?since=" + since)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func itoa64(n int64) string { return strings.TrimSpace(strings.Repeat(" ", 0) + fmtInt(n)) }

func fmtInt(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func answerWithImages(reply string, imgs ...map[string]string) map[string]any {
	a := answer(reply)
	a["images"] = imgs
	return a
}

func TestReplyImagesFromTheRepo(t *testing.T) {
	t.Run("T111: images in a reply", func(t *testing.T) {
		e := newEnv(t)
		e.script(run{Usage: e.okUsage(), Sh: picsShell(map[string][]byte{"one.png": testPNG(t, 1), "two.png": testPNG(t, 2)}),
			Output: answerWithImages("Which one?", map[string]string{"caption": "First mockup", "path": "one.png"}, map[string]string{"caption": "Second mockup", "path": "two.png"})})
		e.send("Show me options.")
		page, err := e.human().Get(e.url() + "/sessions/" + itoa64(e.sid))
		if err != nil {
			t.Fatal(err)
		}
		pb, _ := io.ReadAll(page.Body)
		page.Body.Close()
		m := liveStamp.FindStringSubmatch(string(pb))
		if m == nil {
			t.Fatal("the session page does not poll")
		}
		e.start(e.config())
		e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
		live := e.liveBody(m[1])
		for _, want := range []string{"Which one?", "First mockup", "Second mockup"} {
			if !strings.Contains(live, want) {
				t.Errorf("the live update lacks %q:\n%s", want, live)
			}
		}
		if n := strings.Count(live, "<img"); n != 2 {
			t.Errorf("want 2 images in the live update, got %d", n)
		}
		e.hubFileOf(testPNG(t, 1))
		e.hubFileOf(testPNG(t, 2))
		if !strings.Contains(e.calls()[0].Stdin, "Pictures in your reply") {
			t.Error("the write prompt does not tell Claude it can show pictures")
		}
		if c := e.calls()[0]; c.arg("--tools") != "Read,Glob,Grep" {
			t.Errorf("tools changed: %v", c.Args)
		}
	})

	t.Run("T112: a bad image is refused", func(t *testing.T) {
		e := newEnv(t)
		e.script(
			run{Usage: e.okUsage(), Sh: "echo just words > notes.txt; " + picsShell(map[string][]byte{"ok.png": testPNG(t, 3)}),
				Output: answerWithImages("Here.", map[string]string{"caption": "Notes", "path": "notes.txt"})},
			run{Usage: e.okUsage(), Output: answerWithImages("Fixed.", map[string]string{"caption": "Good one", "path": "ok.png"})})
		e.send("Show me.")
		e.start(e.config())
		e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
		calls := e.calls()
		if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "refused") || !strings.Contains(calls[1].Stdin, "Notes") {
			t.Fatalf("the correction lacks the hub's reason: %+v", calls)
		}
		if got := e.replies(); len(got) != 1 || got[0] != "Fixed." {
			t.Fatalf("replies: %v", got)
		}
		if r := e.lastRun(); r.Outcome != "success" {
			t.Fatalf("run ended %q", r.Outcome)
		}
		e.hubFileOf(testPNG(t, 3))
	})
}

func TestReplyImagesWithoutImagesSendsTheSameReport(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("Plain.", goodDraft)})
	e.send("Hello")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	if e.lastRun().Outcome != "success" {
		t.Fatal("not a success")
	}
}

func TestReplyImagesSurviveARestart(t *testing.T) {
	e := newEnv(t)
	e.script(run{WaitFile: e.gate(), Usage: e.okUsage(), Sh: picsShell(map[string][]byte{"p.png": testPNG(t, 7)}),
		Output: answerWithImages("With a picture.", map[string]string{"caption": "Pic", "path": "p.png"})})
	e.send("Show me.")
	stop := e.start(e.config())
	e.waitFor("Claude to start", 5*time.Second, e.claudeStarted)
	e.down()
	e.release()
	e.waitFor("a failed send", 5*time.Second, func() bool { return strings.Contains(e.log.String(), "sending the report failed") })
	saved := filepath.Join(e.dir, "state", "report.json")
	b, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(b), base64.StdEncoding.EncodeToString(testPNG(t, 7))) {
		t.Fatalf("the saved report lacks the image bytes: %v", err)
	}
	stop()
	// the file is gone: the saved report must not need it again
	e.start(e.config())
	e.waitFor("the restarted worker to find the report", 5*time.Second, func() bool {
		return strings.Contains(e.log.String(), "sending the report saved before the restart")
	})
	e.up()
	e.advanceUntil("the report", time.Second, 2*time.Minute, func() bool { return len(e.replies()) == 1 })
	if n := len(e.calls()); n != 1 {
		t.Fatalf("Claude ran %d times", n)
	}
	e.hubFileOf(testPNG(t, 7))
}
