package worker_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
)

// Images of send-back feedback reach the split, check and build runs (R39).
// The hub, the worker, the fake Claude and the fake podman are real; the
// human is a signed-in browser.

const feedbackText = "The snake is too slow: see the red marks."

// fbSeen is what the fake Claude recorded about one image of its prompt.
type fbSeen struct {
	Feedback     int    `json:"feedback"`
	FeedbackText string `json:"feedback_text"`
	Path         string `json:"path"`
	Name         string `json:"name"`
	SHA256       string `json:"sha256"`
	Unavailable  string `json:"unavailable"`
	Error        string `json:"error"`
	Outside      bool   `json:"outside"`
	Mode         int    `json:"mode"`
	DirMode      int    `json:"dir_mode"`
}

func seenIn(t *testing.T, home string, n int) []fbSeen {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, fmt.Sprintf("images-%d.json", n)))
	if err != nil {
		t.Fatalf("call %d recorded no images: %v", n, err)
	}
	var out []fbSeen
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// reviewEpic makes an epic in review, as after a build: a done task and an
// epic branch on the remote.
func (b *boxEnv) reviewEpic(branch string) int64 {
	b.t.Helper()
	eid, ids := b.epic(branch, "First")
	gitIn(b.t, b.repo, "branch", branch, "main")
	if _, err := b.st.ExecLocked(`UPDATE tasks SET state = 'done' WHERE id = ?`, ids[0]); err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.st.ExecLocked(`UPDATE epics SET state = 'review' WHERE id = ?`, eid); err != nil {
		b.t.Fatal(err)
	}
	return eid
}

// sendBack posts the send-back form with images, as a browser does, and
// returns the status.
func (b *boxEnv) sendBack(eid int64, text string, files ...imgFile) int {
	b.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("feedback", text)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("images", f.name)
		fw.Write(f.data)
	}
	mw.Close()
	resp, err := b.human().Post(fmt.Sprintf("%s/epics/%d/send-back", b.url(), eid), mw.FormDataContentType(), &buf)
	if err != nil {
		b.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func (b *boxEnv) page(path string) string {
	b.t.Helper()
	resp, err := b.human().Get(b.url() + path)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return string(data)
}

// feedbackEnv is a stand-in env with an epic sent back with two images. The
// host runs (split, check) and the box runs (build) are scripted apart.
func feedbackEnv(t *testing.T, host []run, box []run, files ...imgFile) (*boxEnv, int64) {
	t.Helper()
	if len(box) > 0 {
		needSocket(t)
	}
	b := newStandInEnv(t, box...)
	eid := b.reviewEpic("epic/e1-fb")
	for i := range host {
		if host[i].Usage == nil {
			host[i].Usage = b.okUsage()
		}
	}
	b.script(host...)
	if code := b.sendBack(eid, feedbackText, files...); code != http.StatusOK {
		t.Fatalf("send back: %d", code)
	}
	return b, eid
}

func readAll(t *testing.T) run {
	return run{ReadImages: true, Sh: "git status --porcelain"}
}

func TestFeedbackImagesReachSplitCheckAndBuild(t *testing.T) {
	a, c := testPNG(t, 21), testPNG(t, 22)
	build := run{ReadImages: true, Sh: "printf x > a.txt && git add -A && git commit -qm work; git status --porcelain", Output: doneAnswer("test -f a.txt")}
	split, check := readAll(t), readAll(t)
	split.Output, check.Output = splitOut(), checkOut(nil)
	b, eid := feedbackEnv(t, []run{split, check}, []run{build}, imgFile{"a.png", a}, imgFile{"c.png", c})

	t.Run("T128: images follow the feedback", func(t *testing.T) {
		page := b.page(fmt.Sprintf("/epics/%d", eid))
		if !strings.Contains(page, feedbackText) || strings.Count(page, fmt.Sprintf("/epics/%d/images/", eid)) < 2 {
			t.Errorf("the epic page lacks the feedback or its two images")
		}
		b.start(b.boxConfig())
		b.waitFor("the build tasks", 90*time.Second, func() bool {
			n := 0
			for _, ta := range b.allTasks() {
				if ta.Kind == "build" && ta.State == store.TaskDone && ta.Title != "First" {
					n++
				}
			}
			return n >= 1
		})
		want := []string{sum(a), sum(c)}
		check := func(what string, got []fbSeen) {
			t.Helper()
			if len(got) != 2 {
				t.Fatalf("%s saw %+v, want two images", what, got)
			}
			for i, g := range got {
				if g.SHA256 != want[i] || g.Feedback != 1 || g.FeedbackText != feedbackText || g.Error != "" || g.Outside {
					t.Errorf("%s image %d: %+v", what, i+1, g)
				}
			}
		}
		check("split", seenIn(t, b.home, 0))
		check("check", seenIn(t, b.home, 1))
		check("build", seenIn(t, b.fake, 0))
		calls := b.calls()
		if len(calls) < 2 || strings.Contains(strings.Join(calls[0].Args, " "), "--add-dir") || strings.Contains(strings.Join(calls[1].Args, " "), "--add-dir") {
			t.Errorf("split and check are read in the clone: %d calls", len(calls))
		}
		if !strings.Contains(calls[0].Stdin, feedbackText+"\n- Image 1 of feedback 1: ") {
			t.Errorf("the split prompt has no image right under the feedback:\n%s", calls[0].Stdin)
		}
		bc := b.boxCalls()[0]
		if bc.arg("--add-dir") == "" || !strings.Contains(bc.Stdin, feedbackText) {
			t.Errorf("the build run lacks --add-dir or the feedback: %v", bc.Args)
		}
		for _, g := range seenIn(t, b.fake, 0) {
			if g.Mode != 0o644 || g.DirMode != 0o755 {
				t.Errorf("modes %o in %o, want 644 in 755", g.Mode, g.DirMode)
			}
		}
		// No image is in the epic branch or in a rescue branch.
		for _, br := range []string{"epic/e1-fb"} {
			for n := range b.treeNames(br) {
				if strings.HasSuffix(n, ".png") || strings.Contains(n, "factory-images") || strings.Contains(n, "images/") {
					t.Errorf("%s holds %s", br, n)
				}
			}
		}
		if out, _ := exec.Command("git", "-C", b.repo, "for-each-ref", "refs/heads/factory/").Output(); strings.Contains(string(out), "factory/t") {
			// A rescue branch is kept only until the work is accepted; check it too.
			for _, l := range strings.Fields(string(out)) {
				if strings.HasPrefix(l, "refs/heads/factory/") {
					for n := range b.treeNames(l) {
						if strings.HasSuffix(n, ".png") {
							t.Errorf("%s holds %s", l, n)
						}
					}
				}
			}
		}
		if out := b.shOut(0); strings.Contains(out, "images") || strings.Contains(out, ".png") {
			t.Errorf("git status in the box shows images: %q", out)
		}
		b.waitFor("the run folders to go", 10*time.Second, func() bool {
			rs, _ := filepath.Glob(filepath.Join(b.dir, "b", "*"))
			return len(b.runFolders()) == 0 && len(rs) == 0
		})
	})
}

func TestFeedbackImageUnavailableInSplitAndBuild(t *testing.T) {
	a, c := testPNG(t, 23), testPNG(t, 24)
	split := run{ReadImages: true, Output: splitOut()}
	check := run{Output: checkOut(nil)}
	build := run{ReadImages: true, Sh: "printf x > a.txt && git add -A && git commit -qm work", Output: doneAnswer("test -f a.txt")}
	b, _ := feedbackEnv(t, []run{split, check}, []run{build}, imgFile{"a.png", a}, imgFile{"c.png", c})
	if err := os.Remove(b.hubFileOf(c)); err != nil {
		t.Fatal(err)
	}
	b.start(b.boxConfig())
	b.waitFor("the build run", 90*time.Second, func() bool { return len(b.boxCalls()) > 0 })
	b.waitFor("the images file", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(b.fake, "images-0.json"))
		return err == nil
	})
	for _, w := range []struct {
		what string
		got  []fbSeen
		in   string
	}{{"split", seenIn(t, b.home, 0), b.calls()[0].Stdin}, {"build", seenIn(t, b.fake, 0), b.boxCalls()[0].Stdin}} {
		if len(w.got) != 2 || w.got[0].SHA256 != sum(a) || w.got[1].Unavailable == "" || w.got[1].Name != "c.png" {
			t.Errorf("%s: %+v", w.what, w.got)
		}
		if !strings.Contains(w.in, `Image 2 of feedback 1: unavailable (original name "c.png")`) {
			t.Errorf("%s prompt does not name the unavailable image:\n%s", w.what, w.in)
		}
	}
	if !b.logHas("1 unavailable") {
		t.Errorf("the log does not say an image was unavailable")
	}
}

func TestFeedbackImagesInASplitCorrection(t *testing.T) {
	a := testPNG(t, 25)
	bad := splitOut()
	bad["tasks"] = []any{}
	first := run{ReadImages: true, Sh: "rm -f .git/factory-images/run-*/*", Output: bad}
	second := run{ReadImages: true, Output: splitOut()}
	b, _ := feedbackEnv(t, []run{first, second}, nil, imgFile{"a.png", a})
	b.start(b.boxConfig())
	b.waitFor("the correction", 60*time.Second, func() bool { return len(b.calls()) >= 2 })
	b.waitFor("its images file", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(b.home, "images-1.json"))
		return err == nil
	})
	got := seenIn(t, b.home, 1)
	if len(got) != 1 || got[0].SHA256 != sum(a) || got[0].Error != "" {
		t.Fatalf("the correction cannot read the image: %+v", got)
	}
	if got[0].Path != seenIn(t, b.home, 0)[0].Path {
		t.Errorf("the correction reads another path")
	}
}

// The check run reads the images like the split run does; no box is needed.
func TestFeedbackImagesReachTheCheckRun(t *testing.T) {
	a, c := testPNG(t, 26), testPNG(t, 27)
	split, check := run{ReadImages: true, Output: splitOut()}, run{ReadImages: true, Output: checkOut(nil)}
	b, _ := feedbackEnv(t, []run{split, check}, nil, imgFile{"a.png", a}, imgFile{"c.png", c})
	b.start(b.boxConfig())
	b.waitFor("the check run", 60*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(b.home, "images-1.json"))
		return err == nil
	})
	for n, what := range []string{"split", "check"} {
		got := seenIn(t, b.home, n)
		if len(got) != 2 || got[0].SHA256 != sum(a) || got[1].SHA256 != sum(c) || got[0].FeedbackText != feedbackText || got[0].Error != "" {
			t.Errorf("%s saw %+v", what, got)
		}
		if strings.Contains(strings.Join(b.calls()[n].Args, " "), "--add-dir") {
			t.Errorf("%s has an --add-dir", what)
		}
	}
	b.waitFor("the run folders to go", 10*time.Second, func() bool { return len(b.runFolders()) == 0 })
}
