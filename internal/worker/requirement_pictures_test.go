package worker_test

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// Reference pictures of requirements reach every run (R41). The hub, the
// worker, the fake Claude and the fake podman are real; the human is a
// signed-in browser.

// addRequirement posts the requirement form with pictures, as a browser does,
// and approves it. It returns the requirement's number.
func (e *env) addRequirement(title string, files ...imgFile) int64 {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, kv := range [][2]string{{"title", title}, {"text", "The game can be saved."}, {"priority", "4"}, {"test_title", "Save and load"},
		{"test_how", "save, quit, load"}, {"test_expected", "same state"}, {"test_kind", "automatic"}, {"test_number", ""}, {"pictures", "1"}} {
		mw.WriteField(kv[0], kv[1])
	}
	for i, f := range files {
		mw.WriteField(fmt.Sprintf("upload_caption_%d", i), fmt.Sprintf("caption %d", i+1))
		fw, _ := mw.CreateFormFile(fmt.Sprintf("upload_file_%d", i), f.name)
		fw.Write(f.data)
	}
	mw.Close()
	resp, err := e.human().Post(fmt.Sprintf("%s/projects/%d/requirements", e.url(), e.pid), mw.FormDataContentType(), &buf)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	reqs, err := e.st.Requirements(e.pid)
	if err != nil || len(reqs) == 0 {
		e.t.Fatalf("the form saved no requirement: status %d, %v", resp.StatusCode, err)
	}
	n := reqs[len(reqs)-1].Number
	r, err := e.st.Requirement(e.pid, n)
	if err != nil || len(r.Current().Pictures) != len(files) {
		e.t.Fatalf("the requirement holds %d pictures, want %d (status %d)", len(r.Current().Pictures), len(files), resp.StatusCode)
	}
	resp, err = e.human().PostForm(fmt.Sprintf("%s/projects/%d/requirements/%d/approve", e.url(), e.pid, n), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return n
}

// picturePlan is a stand-in env with an approved requirement that has the
// given pictures and a plan task for it. The host runs and the box runs are
// scripted apart.
func picturePlan(t *testing.T, box []run, files ...imgFile) (*boxEnv, int64) {
	t.Helper()
	if len(box) > 0 {
		needSocket(t)
	}
	b := newStandInEnv(t, box...)
	n := b.addRequirement("Saves", files...)
	if _, err := b.st.StartPlanning(b.pid, []int64{n}, "user:1"); err != nil {
		t.Fatal(err)
	}
	return b, n
}

func hostRun(out map[string]any, sh string, b *boxEnv) run {
	return run{ReadImages: true, Sh: sh, Output: out, Usage: b.okUsage()}
}

// pictureSeen is the fake Claude's record of one picture line.
type pictureSeen struct {
	fbSeen
	Requirement int64 `json:"requirement"`
	Version     int   `json:"version"`
}

func picturesIn(t *testing.T, home string, n int) []pictureSeen {
	t.Helper()
	var out []pictureSeen
	b, err := os.ReadFile(filepath.Join(home, fmt.Sprintf("images-%d.json", n)))
	if err != nil {
		t.Fatalf("call %d recorded no images: %v", n, err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// runToReview plans, approves the epic and waits until the epic is in the
// human's review. Host runs: plan, split, check. Box runs: build, build, review.
func (b *boxEnv) runToReview() int64 {
	b.t.Helper()
	b.start(b.boxConfig())
	b.waitFor("the proposed epic", 30*time.Second, func() bool { return len(b.epics()) == 1 })
	ep := b.epics()[0]
	if err := b.st.ApproveEpic(ep.ID, "user:1"); err != nil {
		b.t.Fatal(err)
	}
	b.waitFor("the epic to reach review", 120*time.Second, func() bool {
		e, _ := b.st.Epic(ep.ID)
		return e.State == store.EpicReview
	})
	return ep.ID
}

func boxRuns() []run {
	return []run{
		{ReadImages: true, Sh: commit("a.txt", "a", "add a") + "; git status --porcelain", Output: doneAnswer("test -f a.txt")},
		{ReadImages: true, Sh: commit("b.txt", "b", "add b") + "; git status --porcelain", Output: doneAnswer("test -f b.txt")},
		{ReadImages: true, Sh: "git status --porcelain", Output: fullReview()},
	}
}

func TestRequirementPicturesReachTheRuns(t *testing.T) {
	pic := testPNG(t, 31)
	b, n := picturePlan(t, boxRuns(), imgFile{"mine.png", pic})
	b.script(hostRun(planOut, "git status --porcelain", b), hostRun(splitOut(), "git status --porcelain", b), hostRun(checkOut(nil), "git status --porcelain", b))

	t.Run("T137: the pictures reach every step", func(t *testing.T) {
		b.runToReview()
		check := func(what string, got []pictureSeen, in string) {
			t.Helper()
			if len(got) != 1 {
				t.Fatalf("%s saw %+v, want one picture", what, got)
			}
			g := got[0]
			if g.SHA256 != sum(pic) || g.Requirement != n || g.Version != 1 || g.Error != "" || g.Outside || g.Unavailable != "" {
				t.Errorf("%s: %+v", what, g)
			}
			if !strings.Contains(in, fmt.Sprintf("- Image 1 of R%d version 1: ", n)) || !strings.Contains(in, "  Caption: caption 1") {
				t.Errorf("%s prompt lacks the picture line with its caption:\n%s", what, in)
			}
			if strings.Contains(in, "mine.png") && strings.Contains(strings.SplitN(in, "(original name", 2)[0], "mine.png") {
				t.Errorf("%s: the human's file name is in the path", what)
			}
		}
		calls := b.calls()
		if len(calls) != 3 {
			t.Fatalf("%d host runs, want plan, split, check\n%s", len(calls), b.log.String())
		}
		for i, what := range []string{"plan", "split", "check"} {
			check(what, picturesIn(t, b.home, i), calls[i].Stdin)
			if strings.Contains(strings.Join(calls[i].Args, " "), "--add-dir") {
				t.Errorf("%s is read in the clone: %v", what, calls[i].Args)
			}
			if !strings.Contains(calls[i].Stdin, "reference pictures") {
				t.Errorf("%s prompt does not say what the pictures are", what)
			}
		}
		bcalls := b.boxCalls()
		if len(bcalls) != 3 {
			t.Fatalf("%d box runs, want two builds and a review\n%s", len(bcalls), b.log.String())
		}
		for i, what := range []string{"build", "build", "review"} {
			check(what, picturesIn(t, b.fake, i), bcalls[i].Stdin)
			if bcalls[i].arg("--add-dir") == "" {
				t.Errorf("%s has no --add-dir: %v", what, bcalls[i].Args)
			}
			for _, g := range picturesIn(t, b.fake, i) {
				if g.Mode != 0o644 || g.DirMode != 0o755 {
					t.Errorf("%s: modes %o in %o, want 644 in 755", what, g.Mode, g.DirMode)
				}
			}
		}
	})

	t.Run("no picture is kept anywhere", func(t *testing.T) {
		out, _ := exec.Command("git", "-C", b.repo, "for-each-ref", "--format=%(refname)", "refs/heads/").Output()
		for _, br := range strings.Fields(string(out)) {
			for name := range b.treeNames(br) {
				if strings.HasSuffix(name, ".png") || strings.Contains(name, "factory-images") {
					t.Errorf("%s holds %s", br, name)
				}
			}
		}
		if out := b.shOut(0); strings.Contains(out, "images") || strings.Contains(out, ".png") {
			t.Errorf("git status in the box shows pictures: %q", out)
		}
		if out := b.shOut(2); strings.Contains(out, "images") || strings.Contains(out, ".png") {
			t.Errorf("git status in the review shows pictures: %q", out)
		}
		b.waitFor("the run folders to go", 10*time.Second, func() bool {
			rs, _ := filepath.Glob(filepath.Join(b.dir, "b", "*"))
			imgs, _ := filepath.Glob(filepath.Join(b.dir, "repos", "*", ".git", "factory-images", "*"))
			return len(b.runFolders()) == 0 && len(rs) == 0 && len(imgs) == 0
		})
	})
}

func TestRequirementPicturesAfterASendBack(t *testing.T) {
	pic, fb := testPNG(t, 32), testPNG(t, 33)
	b, n := picturePlan(t, boxRuns(), imgFile{"mine.png", pic})
	plain := "git status --porcelain"
	b.script(hostRun(planOut, plain, b), hostRun(splitOut(), plain, b), hostRun(checkOut(nil), plain, b),
		hostRun(splitOut(), plain, b), hostRun(checkOut(nil), plain, b))
	eid := b.runToReview()
	if code := b.sendBack(eid, feedbackText, imgFile{"f.png", fb}); code != http.StatusOK {
		t.Fatalf("send back: %d", code)
	}
	b.waitFor("the second split", 60*time.Second, func() bool { return len(b.calls()) >= 4 })
	b.waitFor("its images file", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(b.home, "images-3.json"))
		return err == nil
	})
	var feedback, pics int
	for _, g := range picturesIn(t, b.home, 3) {
		switch {
		case g.Feedback == 1 && g.SHA256 == sum(fb):
			feedback++
		case g.Requirement == n && g.SHA256 == sum(pic):
			pics++
		default:
			t.Errorf("unexpected picture %+v", g)
		}
	}
	if feedback != 1 || pics != 1 {
		t.Fatalf("the split after a send back saw %d feedback images and %d pictures, want 1 and 1", feedback, pics)
	}
}

func TestRequirementPicturesUnavailable(t *testing.T) {
	a, c := testPNG(t, 34), testPNG(t, 35)
	b, n := picturePlan(t, boxRuns(), imgFile{"a.png", a}, imgFile{"c.png", c})
	plain := "git status --porcelain"
	b.script(hostRun(planOut, plain, b), hostRun(splitOut(), plain, b), hostRun(checkOut(nil), plain, b))
	if err := os.Remove(b.hubFileOf(c)); err != nil {
		t.Fatal(err)
	}
	b.runToReview()
	line := fmt.Sprintf(`Image 2 of R%d version 1: unavailable (original name "c.png")`, n)
	for _, w := range []struct {
		what string
		got  []pictureSeen
		in   string
	}{{"plan", picturesIn(t, b.home, 0), b.calls()[0].Stdin}, {"build", picturesIn(t, b.fake, 0), b.boxCalls()[0].Stdin}, {"review", picturesIn(t, b.fake, 2), b.boxCalls()[2].Stdin}} {
		if len(w.got) != 2 || w.got[0].SHA256 != sum(a) || w.got[1].Unavailable == "" {
			t.Errorf("%s: %+v", w.what, w.got)
		}
		if !strings.Contains(w.in, line) {
			t.Errorf("%s prompt does not name the unavailable picture:\n%s", w.what, w.in)
		}
	}
}

func TestRequirementPicturesStopAfterThree(t *testing.T) {
	var files []imgFile
	for i := 0; i < 6; i++ {
		files = append(files, imgFile{fmt.Sprintf("p%d.png", i), testPNG(t, 40+i)})
	}
	b, _ := picturePlan(t, nil, files...)
	b.script(hostRun(planOut, "git status --porcelain", b))
	for _, f := range files {
		if err := os.Remove(b.hubFileOf(f.data)); err != nil {
			t.Fatal(err)
		}
	}
	b.start(b.boxConfig())
	b.waitFor("the proposed epic", 30*time.Second, func() bool { return len(b.epics()) == 1 })
	got := picturesIn(t, b.home, 0)
	if len(got) != 6 {
		t.Fatalf("saw %d pictures, want 6", len(got))
	}
	for i, g := range got {
		if g.Unavailable == "" {
			t.Errorf("picture %d is not unavailable: %+v", i+1, g)
		}
	}
	if asked := strings.Count(b.log.String(), "is unavailable: the hub could not read it from its image folder"); asked != 3 {
		t.Errorf("the worker asked for %d pictures, want 3\n%s", asked, b.log.String())
	}
}

func TestRequirementPicturesFetchedAgainForACorrection(t *testing.T) {
	pic := testPNG(t, 36)
	b, _ := picturePlan(t, nil, imgFile{"a.png", pic})
	bad := map[string]any{"summary": "x", "not_covered": []any{}, "epics": []any{}}
	b.script(
		hostRun(bad, "rm -f .git/factory-images/run-*/*", b),
		hostRun(planOut, "git status --porcelain", b))
	b.start(b.boxConfig())
	b.waitFor("the correction", 60*time.Second, func() bool { return len(b.calls()) >= 2 })
	b.waitFor("its images file", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(b.home, "images-1.json"))
		return err == nil
	})
	first, second := picturesIn(t, b.home, 0), picturesIn(t, b.home, 1)
	if len(second) != 1 || second[0].SHA256 != sum(pic) || second[0].Error != "" || len(first) != 1 || second[0].Path != first[0].Path {
		t.Fatalf("the correction cannot read the picture: %+v then %+v", first, second)
	}
}

func TestRequirementPicturesInAWriteRun(t *testing.T) {
	pic := testPNG(t, 37)
	e := newEnv(t, run{ReadImages: true, Usage: nil, Output: answer("Seen.")})
	e.script(run{ReadImages: true, Usage: e.okUsage(), Output: answer("Seen.")})
	n := e.addRequirement("Saves", imgFile{"mine.png", pic})
	e.send("Look at it.")
	e.start(e.config())
	e.waitFor("the reply", 30*time.Second, func() bool { return len(e.replies()) == 1 })
	got := picturesIn(t, e.home, 0)
	if len(got) != 1 || got[0].Requirement != n || got[0].Version != 1 || got[0].SHA256 != sum(pic) || got[0].Error != "" {
		t.Fatalf("the write run saw %+v", got)
	}
	if in := e.calls()[0].Stdin; !strings.Contains(in, "reference pictures") || !strings.Contains(in, "  Caption: caption 1") {
		t.Errorf("the write prompt lacks the picture advice or caption:\n%s", in)
	}
}
