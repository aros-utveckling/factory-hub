package worker_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Images of a writing session reach Claude (R33). The hub, the worker and
// the fake Claude are real; the human is a signed-in browser.

type imgFile struct {
	name string
	data []byte
}

func testPNG(t testing.TB, seed int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 4, 4))
	im.Set(0, 0, color.RGBA{uint8(seed), uint8(seed >> 8), 9, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// sendImages posts a message with images through the hub's session page, as
// a browser does.
func (e *env) sendImages(text string, files ...imgFile) {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mw.WriteField("text", text)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("images", f.name)
		fw.Write(f.data)
	}
	mw.Close()
	resp, err := e.human().Post(fmt.Sprintf("%s/sessions/%d/messages", e.url(), e.sid), mw.FormDataContentType(), &b)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("sending images: %s", resp.Status)
	}
}

// seenImage is what fakeclaude records about an image in its prompt.
type seenImage struct {
	Message     int    `json:"message"`
	MessageID   int64  `json:"message_id"`
	Text        string `json:"text"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
	Unavailable string `json:"unavailable"`
	Error       string `json:"error"`
	Outside     bool   `json:"outside"`
}

// seen is what the fake Claude's n-th call found.
func (e *env) seen(n int) []seenImage {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.home, fmt.Sprintf("images-%d.json", n)))
	if err != nil {
		e.t.Fatalf("call %d recorded no images: %v", n, err)
	}
	var out []seenImage
	if err := json.Unmarshal(b, &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// runFolders lists the image folders of runs in every clone.
func (e *env) runFolders() []string {
	m, _ := filepath.Glob(filepath.Join(e.dir, "repos", "*", ".git", "factory-images", "run-*"))
	return m
}

// hubFileOf finds the file the hub stored for the image with this content.
func (e *env) hubFileOf(data []byte) string {
	e.t.Helper()
	es, _ := os.ReadDir(e.imgDir)
	for _, f := range es {
		p := filepath.Join(e.imgDir, f.Name())
		if b, err := os.ReadFile(p); err == nil && bytes.Equal(b, data) {
			return p
		}
	}
	e.t.Fatal("the hub holds no file with that content")
	return ""
}

func (e *env) imageRun(extra ...run) {
	first := run{ReadImages: true, Usage: e.okUsage(), Sh: "git status --porcelain", Output: answer("I looked.")}
	e.script(append([]run{first}, extra...)...)
}

func TestImagesReachClaude(t *testing.T) {
	t.Run("T109: all images are read and tied to their message", func(t *testing.T) {
		e := newEnv(t)
		e.imageRun()
		a, b, c := testPNG(t, 1), testPNG(t, 2), testPNG(t, 3)
		e.sendImages("first look", imgFile{"a.png", a})
		e.sendImages("second look", imgFile{"b.png", b}, imgFile{"c.png", c})
		e.start(e.config())
		e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
		got := e.seen(0)
		if len(got) != 3 {
			t.Fatalf("want 3 images, got %+v", got)
		}
		want := []struct {
			msg  int
			text string
			name string
			data []byte
		}{{1, "first look", "a.png", a}, {2, "second look", "b.png", b}, {2, "second look", "c.png", c}}
		for i, w := range want {
			g := got[i]
			if g.Message != w.msg || g.Text != w.text || g.Name != w.name || g.SHA256 != sum(w.data) || g.Size != len(w.data) || g.Outside || g.Error != "" {
				t.Errorf("image %d: want %+v, got %+v", i, w, g)
			}
			if strings.Contains(g.Path, w.name) {
				t.Errorf("the file name comes from the human's name: %s", g.Path)
			}
		}
		if !strings.Contains(got[0].Path, filepath.Join(".git", "factory-images", "run-")) {
			t.Errorf("images are not under the clone's .git: %s", got[0].Path)
		}
		call := e.calls()[0]
		if call.has("--add-dir") {
			t.Errorf("the command line grew an --add-dir: %v", call.Args)
		}
		if out, _ := os.ReadFile(filepath.Join(e.home, "sh-0.out")); len(bytes.TrimSpace(out)) != 0 {
			t.Errorf("git status is not clean while the images are there: %q", out)
		}
		e.waitFor("the images to be removed", 5*time.Second, func() bool { return len(e.runFolders()) == 0 })
	})

	t.Run("T110: an unavailable image is named and the run goes on", func(t *testing.T) {
		e := newEnv(t)
		e.imageRun()
		a, b := testPNG(t, 4), testPNG(t, 5)
		e.sendImages("two pictures", imgFile{"a.png", a}, imgFile{"b.png", b})
		if err := os.Remove(e.hubFileOf(b)); err != nil {
			t.Fatal(err)
		}
		e.send("What do you see?")
		e.start(e.config())
		e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
		if r := e.lastRun(); r.Outcome != "success" {
			t.Fatalf("run ended %q", r.Outcome)
		}
		got := e.seen(0)
		if len(got) != 2 || got[0].SHA256 != sum(a) || got[1].Unavailable == "" || got[1].Name != "b.png" || got[1].Path != "" {
			t.Fatalf("got %+v", got)
		}
		if !strings.Contains(e.calls()[0].Stdin, `unavailable (original name "b.png")`) {
			t.Errorf("the prompt does not name the unavailable image:\n%s", e.calls()[0].Stdin)
		}
	})
}

// refused is an answer the hub refuses (R99 does not exist), then a good one.
func (e *env) refusedThenGood(first run) {
	unknown := goodDraft
	unknown.Number = 99
	first.Output = answer("Edited R99.", unknown)
	e.script(first, run{ReadImages: true, Usage: e.okUsage(), Output: answer("Fixed.", goodDraft)})
}

func TestImagesInACorrection(t *testing.T) {
	e := newEnv(t)
	a := testPNG(t, 6)
	// The first run removes its own images, so the correction must fetch them again.
	e.refusedThenGood(run{ReadImages: true, Usage: e.okUsage(), Sh: "rm -f .git/factory-images/run-*/*"})
	e.sendImages("look", imgFile{"a.png", a})
	e.start(e.config())
	e.waitFor("the corrected reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	if first := e.seen(0); len(first) != 1 || first[0].SHA256 != sum(a) {
		t.Fatalf("first run: %+v", first)
	}
	second := e.seen(1)
	if len(second) != 1 || second[0].SHA256 != sum(a) || second[0].Path != e.seen(0)[0].Path {
		t.Fatalf("the correction does not read the same image at the same path: %+v", second)
	}
	e.waitFor("the images to be removed", 5*time.Second, func() bool { return len(e.runFolders()) == 0 })
}

func TestImagesAfterARestart(t *testing.T) {
	e := newEnv(t)
	a := testPNG(t, 7)
	e.refusedThenGood(run{ReadImages: true, WaitFile: e.gate(), Usage: e.okUsage()})
	e.sendImages("look", imgFile{"a.png", a})
	stop := e.start(e.config())
	e.waitFor("Claude to start", 10*time.Second, e.claudeStarted)
	e.down()
	e.release()
	e.waitFor("a failed send", 10*time.Second, func() bool { return strings.Contains(e.log.String(), "sending the report failed") })
	stop()
	folders := e.runFolders()
	if len(folders) != 1 {
		t.Fatalf("the saved report's images must stay: %v", folders)
	}
	// The files are gone while the worker is away; the folder of the report stays at the start.
	os.RemoveAll(folders[0])
	e.up()
	e.start(e.config())
	e.advanceUntil("the corrected reply", time.Second, 2*time.Minute, func() bool { return len(e.replies()) == 1 })
	second := e.seen(1)
	if len(second) != 1 || second[0].SHA256 != sum(a) || second[0].Error != "" {
		t.Fatalf("after the restart the correction cannot read the image: %+v", second)
	}
	if !strings.Contains(e.calls()[1].Stdin, "Open these again") {
		t.Errorf("the correction does not say the image is back:\n%s", e.calls()[1].Stdin)
	}
	e.waitFor("the images to be removed", 5*time.Second, func() bool { return len(e.runFolders()) == 0 })
}

func TestImagesCorrectionNamesAnUnavailableOne(t *testing.T) {
	e := newEnv(t)
	a := testPNG(t, 8)
	e.refusedThenGood(run{ReadImages: true, Usage: e.okUsage(), Sh: "rm -f .git/factory-images/run-*/*"})
	e.sendImages("look", imgFile{"a.png", a})
	// The hub's file goes after the first fetch: the first run reads it, the correction cannot.
	e.start(e.config())
	e.waitFor("Claude to start", 10*time.Second, e.claudeStarted)
	os.Remove(e.hubFileOf(a))
	e.waitFor("the corrected reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	if s := e.seen(1); len(s) != 1 || s[0].Unavailable == "" {
		t.Fatalf("the correction does not name the image as unavailable: %+v", s)
	}
}

func TestImagesRemovedAfterEveryEnding(t *testing.T) {
	a := testPNG(t, 9)
	noTitle := goodDraft
	noTitle.Title = ""
	limited := func(e *env) *usage { u := e.okUsage(); u.Status = "rejected"; return u }
	cases := map[string]func(e *env) run{
		"success": func(e *env) run { return run{ReadImages: true, Usage: e.okUsage(), Output: answer("ok")} },
		"failure": func(e *env) run {
			return run{ReadImages: true, Usage: e.okUsage(), Output: answer("no title", noTitle)}
		},
		"given back": func(e *env) run {
			return run{ReadImages: true, Usage: limited(e), IsError: true, Result: "Claude AI usage limit reached", Subtype: "error_during_execution"}
		},
		"cancelled": func(e *env) run { return run{ReadImages: true, Usage: e.okUsage(), Hang: true} },
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.st.SetLimits(15, 1, 30)
			e.script(mk(e))
			e.sendImages("look", imgFile{"a.png", a})
			stop := e.start(e.config())
			e.waitFor("Claude to start", 10*time.Second, e.claudeStarted)
			if name == "cancelled" {
				e.waitFor("the images", 5*time.Second, func() bool { return len(e.runFolders()) == 1 })
				stop()
			} else {
				e.waitFor("the run to end", 20*time.Second, func() bool { return e.lastRun().Outcome != "" })
			}
			e.waitFor("the images to be removed", 5*time.Second, func() bool { return len(e.runFolders()) == 0 })
		})
	}
}

func TestImageLeftoversOfAKilledWorkerAreRemoved(t *testing.T) {
	e := newEnv(t)
	base := filepath.Join(e.dir, "repos", "77", ".git", "factory-images")
	old := filepath.Join(base, "run-5")
	os.MkdirAll(old, 0o700)
	os.WriteFile(filepath.Join(old, "m1-i1.png"), []byte("x"), 0o600)
	other := filepath.Join(base, "keep.txt")
	os.WriteFile(other, []byte("not ours"), 0o600)
	cfgFile := filepath.Join(e.dir, "repos", "77", ".git", "config")
	os.WriteFile(cfgFile, []byte("[core]\n"), 0o600)
	e.start(e.config())
	e.waitFor("the leftovers to go", 10*time.Second, func() bool { _, err := os.Stat(old); return os.IsNotExist(err) })
	for _, p := range []string{other, cfgFile} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("something else was removed: %v", err)
		}
	}
}
