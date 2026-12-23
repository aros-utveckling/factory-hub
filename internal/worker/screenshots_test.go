package worker_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// A review's pictures leave the box through /out and reach the hub (E16).
// The hub, the worker and the fake Claude are real; the human is a
// signed-in browser.

// sizedPNG is a picture of a given size; the seed makes its bytes differ.
func sizedPNG(t testing.TB, w, h, seed int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{uint8(seed), uint8(seed >> 8), 9, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// shot is a screenshot of the fake Claude's answer.
func shot(caption, size, img, before string, newView bool) map[string]any {
	m := map[string]any{"caption": caption, "size": size, "image": img}
	if before != "" {
		m["before"] = before
	}
	if newView {
		m["new_view"] = true
	}
	return m
}

// reviewAnswerWith is a full review that names screenshots instead of a reason.
func reviewAnswerWith(shots ...map[string]any) map[string]any {
	a := fullReview()
	delete(a, "no_screenshots")
	a["screenshots"] = shots
	return a
}

// putFiles makes the shell command that copies the files into /out.
func putFiles(t *testing.T, files map[string][]byte, more ...string) string {
	t.Helper()
	src := t.TempDir()
	var cmds []string
	for n, d := range files {
		if err := os.WriteFile(filepath.Join(src, n), d, 0o644); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, fmt.Sprintf(`cp '%s' "$FACTORY_TEST_OUT/%s"`, filepath.Join(src, n), n))
	}
	return strings.Join(append(cmds, more...), " && ")
}

// reviewRunWith builds one task, then runs the review with this script.
func (b *boxEnv) reviewRunWith(branch string, rv run) (int64, store.Task) {
	b.t.Helper()
	b.boxScript(run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, rv)
	eid, _, rt := b.buildAndReview(branch)
	return eid, rt
}

func (b *boxEnv) page(path string) string {
	b.t.Helper()
	resp, err := b.human().Get(b.url() + path)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		b.t.Fatalf("GET %s: %s", path, resp.Status)
	}
	return string(body)
}

func (b *boxEnv) fetch(path string) []byte {
	b.t.Helper()
	return []byte(b.page(path))
}

// hubFiles is how many files the hub's image folder holds, besides its marker.
func (b *boxEnv) hubFiles() int {
	es, _ := os.ReadDir(b.imgDir)
	n := 0
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}

func TestReviewScreenshots(t *testing.T) {
	needSocket(t)

	t.Run("T116: two screenshots are on the review page before the task list", func(t *testing.T) {
		b := newStandInEnv(t)
		one, two := sizedPNG(t, 30, 20, 1), sizedPNG(t, 12, 20, 2)
		eid, rt := b.reviewRunWith("epic/e1-t116", run{
			Sh: putFiles(t, map[string][]byte{"list.png": one, "phone.png": two}),
			Output: reviewAnswerWith(shot("Shot one caption", "computer", "list.png", "", true),
				shot("Shot two caption", "phone", "phone.png", "", true)),
		})
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		body := b.page(fmt.Sprintf("/epics/%d", eid))
		i1, i2, it := strings.Index(body, "Shot one caption"), strings.Index(body, "Shot two caption"), strings.Index(body, "Tasks</h2>")
		if i1 < 0 || i2 < 0 || it < 0 || i1 > it || i2 > it {
			t.Fatalf("captions at %d and %d, task list at %d", i1, i2, it)
		}
		links := regexp.MustCompile(fmt.Sprintf(`/epics/%d/images/\d+`, eid)).FindAllString(body, -1)
		if len(links) < 2 {
			t.Fatalf("image links: %v", links)
		}
		got := map[string]bool{}
		for _, l := range links {
			got[string(b.fetch(l))] = true
		}
		if !got[string(one)] || !got[string(two)] {
			t.Errorf("the links did not give the exact bytes the fake Claude wrote")
		}
	})

	t.Run("T130: a changed view is paired and a new view is shown as new", func(t *testing.T) {
		b := newStandInEnv(t)
		after, before, fresh := sizedPNG(t, 30, 20, 3), sizedPNG(t, 30, 15, 4), sizedPNG(t, 30, 10, 5)
		eid, rt := b.reviewRunWith("epic/e1-t130", run{
			Sh: putFiles(t, map[string][]byte{"after.png": after, "before.png": before, "new.png": fresh}),
			Output: reviewAnswerWith(shot("Changed list", "computer", "after.png", "before.png", false),
				shot("Brand new page", "computer", "new.png", "", true)),
		})
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		body := b.page(fmt.Sprintf("/epics/%d", eid))
		figs := regexp.MustCompile(`(?s)<figure.*?</figure>`).FindAllString(body, -1)
		if len(figs) != 2 {
			t.Fatalf("%d figures, want 2", len(figs))
		}
		if !strings.Contains(figs[0], "Before") || !strings.Contains(figs[0], "After") || !strings.Contains(figs[0], "Changed list") {
			t.Errorf("the changed view is not paired and labelled: %s", figs[0])
		}
		if strings.Contains(figs[1], "Before") || !strings.Contains(figs[1], "New") {
			t.Errorf("the new view is not shown as new: %s", figs[1])
		}
		imgs := uniq(regexp.MustCompile(fmt.Sprintf(`/epics/%d/images/\d+`, eid)).FindAllString(figs[0], -1))
		if len(imgs) != 2 || !bytes.Equal(b.fetch(imgs[0]), before) || !bytes.Equal(b.fetch(imgs[1]), after) {
			t.Errorf("the pair does not hold before, then after: %v", imgs)
		}
	})

	t.Run("a file the answer does not name never reaches the hub", func(t *testing.T) {
		b := newStandInEnv(t)
		named, other := sizedPNG(t, 8, 8, 6), sizedPNG(t, 8, 8, 7)
		_, rt := b.reviewRunWith("epic/e1-unnamed", run{
			Sh:     putFiles(t, map[string][]byte{"named.png": named, "other.png": other}),
			Output: reviewAnswerWith(shot("One", "phone", "named.png", "", true)),
		})
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		if n := b.hubFiles(); n != 1 {
			t.Errorf("the hub holds %d pictures, want 1", n)
		}
		b.hubFileOf(named)
	})

	t.Run("the same file named twice is sent once", func(t *testing.T) {
		b := newStandInEnv(t)
		d := sizedPNG(t, 8, 8, 8)
		_, rt := b.reviewRunWith("epic/e1-twice", run{
			Sh:     putFiles(t, map[string][]byte{"x.png": d}),
			Output: reviewAnswerWith(shot("A", "phone", "x.png", "", true), shot("B", "computer", "x.png", "", true)),
		})
		if rt.State != store.TaskDone {
			t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
		}
		if got := strings.Count(b.log.String(), "uploaded x.png"); got != 1 {
			t.Errorf("x.png was uploaded %d times", got)
		}
	})
}

// A bad file is a problem that goes back to Claude, naming the file. The
// next answer has no screenshots and is accepted.
func TestReviewBadPictureFiles(t *testing.T) {
	needSocket(t)
	good := sizedPNG(t, 8, 8, 9)
	cases := []struct {
		name, file, sh, reason string
	}{
		{"a link", "link.png", `ln -s /etc/passwd "$FACTORY_TEST_OUT/link.png"`, "link"},
		{"a named pipe", "pipe.png", `mkfifo "$FACTORY_TEST_OUT/pipe.png"`, "not a plain file"},
		{"a folder", "dir.png", `mkdir "$FACTORY_TEST_OUT/dir.png"`, "not a plain file"},
		{"an empty file", "empty.png", `: > "$FACTORY_TEST_OUT/empty.png"`, "empty"},
		{"a file over 10 MB", "big.png", `head -c 11000000 /dev/zero > "$FACTORY_TEST_OUT/big.png"`, "over the limit"},
		{"a missing file", "missing.png", `true`, "not in /out"},
		{"a name with a path part", "../x.png", `true`, "not an allowed file name"},
		{"a name with a sub folder", "sub/x.png", `mkdir "$FACTORY_TEST_OUT/sub"`, "not an allowed file name"},
		{"a wrong ending", "x.gif", `true`, "not an allowed file name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newStandInEnv(t)
			b.boxScript(run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
				run{Sh: putFiles(t, map[string][]byte{"good.png": good}, c.sh),
					Output: reviewAnswerWith(shot("Good", "phone", "good.png", "", true), shot("Bad", "phone", c.file, "", true))},
				run{Output: fullReview()})
			_, _, rt := b.buildAndReview("epic/e1-bad")
			if rt.State != store.TaskDone {
				t.Fatalf("review task is %s\n%s", rt.State, b.log.String())
			}
			calls := b.boxCalls()
			if len(calls) != 3 {
				t.Fatalf("%d Claude calls, want 3\n%s", len(calls), b.log.String())
			}
			p := calls[2].Stdin
			if !strings.Contains(p, fmt.Sprintf("%q", c.file)) || !strings.Contains(p, c.reason) {
				t.Errorf("the correction does not name %q with %q:\n%s", c.file, c.reason, p)
			}
			if n := b.hubFiles(); n != 0 {
				t.Errorf("the hub holds %d pictures, want none: nothing is uploaded for a refused answer", n)
			}
		})
	}
}

// hubVia puts a proxy between the worker and the hub; call decides on a
// picture upload, and returns true when it has answered itself.
func (b *boxEnv) hubVia(call func(w http.ResponseWriter, r *http.Request) bool) string {
	b.t.Helper()
	target, _ := url.Parse(b.url())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/images") && r.Method == http.MethodPost && call(w, r) {
			return
		}
		r.Host = target.Host
		r.RequestURI = ""
		r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	b.t.Cleanup(srv.Close)
	return srv.URL
}

func TestReviewUploadAnswers(t *testing.T) {
	needSocket(t)
	d := sizedPNG(t, 8, 8, 10)
	script := func(t *testing.T, b *boxEnv, last run) {
		b.boxScript(run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")},
			run{Sh: putFiles(t, map[string][]byte{"x.png": d}), Output: reviewAnswerWith(shot("X", "phone", "x.png", "", true))}, last)
	}
	refuse := func(status int, code string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"error":%q,"reason":"stand-in says %s"}`, code, code)
			return true
		}
	}

	t.Run("a 503 is tried again and then succeeds", func(t *testing.T) {
		b := newStandInEnv(t)
		var n atomic.Int32
		hub := b.hubVia(func(w http.ResponseWriter, r *http.Request) bool {
			if n.Add(1) <= 2 {
				return refuse(503, "image_unavailable")(w, r)
			}
			return false
		})
		script(t, b, run{})
		eid, ids := b.epic("epic/e1-503", "First")
		b.start(b.boxConfig(worker.EnvHubURL, hub))
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the first upload try", 60*time.Second, func() bool { return b.logHas("uploading x.png failed") })
		b.advanceUntil("the review", 2*time.Second, 5*time.Minute, func() bool { return b.reviewTaskDone(eid) })
		if n.Load() < 3 {
			t.Errorf("%d upload calls, want at least 3", n.Load())
		}
		if rr, err := b.st.EpicReview(eid); err != nil || len(rr.Screenshots) != 1 {
			t.Errorf("review: %v, %v", rr.Screenshots, err)
		}
	})

	t.Run("a 503 that lasts gives the task back, not failed", func(t *testing.T) {
		b := newStandInEnv(t)
		hub := b.hubVia(refuse(503, "image_unavailable"))
		script(t, b, run{})
		eid, ids := b.epic("epic/e1-503b", "First")
		b.start(b.boxConfig(worker.EnvHubURL, hub))
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the first upload try", 60*time.Second, func() bool { return b.logHas("uploading x.png failed") })
		b.advanceUntil("the task being given back", 30*time.Second, 30*time.Minute, func() bool { return b.logHas("gave back") })
		b.waitFor("the task to be ready again", 10*time.Second, func() bool { return b.reviewTask(eid).State == store.TaskReady })
		if !b.logHas("could not take the review's pictures") {
			t.Errorf("no reason in the log\n%s", b.log.String())
		}
	})

	t.Run("a 404 means an older hub: given back with the reason", func(t *testing.T) {
		b := newStandInEnv(t)
		hub := b.hubVia(refuse(404, "not_found"))
		script(t, b, run{})
		eid, ids := b.epic("epic/e1-404", "First")
		b.start(b.boxConfig(worker.EnvHubURL, hub))
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the give back", 60*time.Second, func() bool { return b.logHas("update the hub") })
		if rt := b.reviewTask(eid); rt.State == store.TaskFailed {
			t.Errorf("the review task failed")
		}
	})

	t.Run("a 400 names the file and goes back to Claude", func(t *testing.T) {
		b := newStandInEnv(t)
		var n atomic.Int32
		hub := b.hubVia(func(w http.ResponseWriter, r *http.Request) bool {
			if n.Add(1) == 1 {
				return refuse(400, "invalid")(w, r)
			}
			return false
		})
		script(t, b, run{Output: fullReview()})
		eid, ids := b.epic("epic/e1-400", "First")
		b.start(b.boxConfig(worker.EnvHubURL, hub))
		b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
		b.waitFor("the review", 60*time.Second, func() bool { return b.reviewTaskDone(eid) })
		calls := b.boxCalls()
		if len(calls) != 3 || !strings.Contains(calls[2].Stdin, `"x.png"`) || !strings.Contains(calls[2].Stdin, "stand-in says invalid") {
			t.Fatalf("the correction does not name the file and reason: %d calls\n%s", len(calls), b.log.String())
		}
	})
}

// reviewTaskDone says whether the epic's review task is done.
func (b *boxEnv) reviewTaskDone(eid int64) bool {
	ts, _ := b.st.Tasks(b.pid)
	for _, t := range ts {
		if t.Kind == store.KindReview && t.EpicID == eid {
			return t.State == store.TaskDone
		}
	}
	return false
}

// uniq drops repeats and keeps the order.
func uniq(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// gatedReview runs the build, then a review whose first answer is bad and
// whose second waits at the gate. It returns once the correction call is
// made, with the review task still running.
func (b *boxEnv) gatedReview(branch string, first run, second map[string]any) (int64, int64, []call) {
	b.t.Helper()
	b.boxScript(run{Sh: commit("a.txt", "a", "add a"), Output: doneAnswer("test -f a.txt")}, first,
		run{WaitFile: filepath.Join(b.fake, "go"), Output: second})
	eid, ids := b.epic(branch, "First")
	b.start(b.boxConfig())
	b.waitState(ids[0], 60*time.Second, store.TaskDone, store.TaskFailed)
	rid := b.waitReviewTask(eid)
	b.waitFor("the correction call", 60*time.Second, func() bool { return len(b.boxCalls()) >= 3 })
	calls := b.boxCalls()
	if st := b.task(rid).State; st != store.TaskRunning {
		b.t.Errorf("the review task is %s, want running", st)
	}
	if rr, _ := b.st.EpicReview(eid); rr.Tried != nil {
		b.t.Errorf("a refused report was stored: %+v", rr)
	}
	return eid, rid, calls
}

func TestReviewRefusedWithoutPictures(t *testing.T) {
	needSocket(t)

	t.Run("T117: neither screenshots nor a reason is refused, then the reason is accepted", func(t *testing.T) {
		b := newStandInEnv(t)
		bad := fullReview()
		delete(bad, "no_screenshots")
		eid, rid, calls := b.gatedReview("epic/e1-t117", run{Output: bad}, fullReview())
		for _, w := range []string{"no_screenshots", "update the worker"} {
			if !strings.Contains(calls[2].Stdin, w) {
				t.Errorf("the correction does not hold %q:\n%s", w, calls[2].Stdin)
			}
		}
		b.openGate()
		if rt := b.waitState(rid, 60*time.Second, store.TaskDone, store.TaskFailed); rt.State != store.TaskDone {
			t.Fatalf("the corrected review ended %s\n%s", rt.State, b.log.String())
		}
		if body := b.page(fmt.Sprintf("/epics/%d", eid)); !strings.Contains(body, "nothing visible changed") {
			t.Errorf("the page does not show the reason")
		}
	})

	t.Run("T131: a missing before picture is refused and the screenshot is named", func(t *testing.T) {
		b := newStandInEnv(t)
		d := sizedPNG(t, 8, 8, 11)
		bad := reviewAnswerWith(shot("Lonely list", "phone", "x.png", "", false))
		_, rid, calls := b.gatedReview("epic/e1-t131", run{Sh: putFiles(t, map[string][]byte{"x.png": d}), Output: bad}, fullReview())
		if !strings.Contains(calls[2].Stdin, "Lonely list") || !strings.Contains(calls[2].Stdin, "before") {
			t.Errorf("the correction does not name the screenshot:\n%s", calls[2].Stdin)
		}
		b.openGate()
		b.waitState(rid, 60*time.Second, store.TaskDone, store.TaskFailed)
	})
}
