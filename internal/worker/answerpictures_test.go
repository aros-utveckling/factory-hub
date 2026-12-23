package worker_test

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/store"
	"github.com/aros-utveckling/factory-hub/internal/worker"
)

// Claude puts session images on a draft (R41).

func pics(ps ...worker.DraftPicture) *[]worker.DraftPicture { return &ps }

func (e *env) fetch(path string) (int, []byte) {
	e.t.Helper()
	resp, err := e.human().Get(e.url() + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (e *env) reqImagePath(n, id int64) string {
	return fmt.Sprintf("/projects/%d/requirements/%d/images/%d", e.pid, n, id)
}

func (e *env) draftOf(n int64) store.Version {
	e.t.Helper()
	r, err := e.st.Requirement(e.pid, n)
	if err != nil || r.Draft == nil {
		e.t.Fatalf("no draft of R%d: %v", n, err)
	}
	return *r.Draft
}

func TestWorkerPicturesOnDrafts(t *testing.T) {
	t.Run("T135: a worker puts a session image on a draft", func(t *testing.T) {
		e := newEnv(t)
		e.offerThree(t, run{Usage: e.okUsage(), Output: answer("Beta it is.")})
		ids := e.answerChoice(url.Values{"pick": {"2"}})
		picked, _ := strconv.ParseInt(ids[1], 10, 64)
		d := goodDraft
		d.Pictures = pics(worker.DraftPicture{Image: picked, Caption: "The mockup"})
		e.script(
			run{Usage: e.okUsage(), Sh: e.pngs(t), Output: choiceAnswer("Which mockup?", 1, 2, 3)},
			run{Usage: e.okUsage(), Output: answer("Drafted.", d)})
		e.waitFor("the next reply", 10*time.Second, func() bool { return len(e.replies()) == 2 })
		in := e.calls()[1].Stdin
		for _, id := range ids {
			if !strings.Contains(in, "Image ID "+id+": ") {
				t.Errorf("the prompt lacks image %s:\n%s", id, in)
			}
		}
		if n := strings.Count(in, "picked by the human"); n != 1 || !strings.Contains(in, "Image ID "+ids[1]+": ") {
			t.Errorf("want exactly one picked mark:\n%s", in)
		}
		for _, line := range strings.Split(in, "\n") {
			if strings.HasPrefix(line, "- Image ") && strings.Contains(line, "Image ID") {
				t.Errorf("a line the fake Claude reads as a file: %q", line)
			}
		}
		reqs, _ := e.st.Requirements(e.pid)
		if len(reqs) != 1 {
			t.Fatalf("want one requirement, got %d", len(reqs))
		}
		v := e.draftOf(reqs[0].Number)
		if len(v.Pictures) != 1 || v.Pictures[0].ID != picked || v.Pictures[0].Caption != "The mockup" {
			t.Fatalf("draft pictures: %+v", v.Pictures)
		}
		code, got := e.fetch(e.reqImagePath(reqs[0].Number, picked))
		if code != 200 || !bytes.Equal(got, testPNG(t, 2)) {
			t.Errorf("the draft's image: status %d, %d bytes", code, len(got))
		}
	})
}

func TestNoPicturesNoSection(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("Plain.")})
	e.send("Hello")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	if in := e.calls()[0].Stdin; strings.Contains(in, "Images you can use") {
		t.Errorf("the prompt has the section:\n%s", in)
	}
}

func TestTextEditKeepsPicturesAndEmptyListRemoves(t *testing.T) {
	e := newEnv(t)
	n := e.addRequirement("Saves", imgFile{"a.png", testPNG(t, 1)})
	keep := goodDraft
	keep.Number = n
	keep.Text = "Edited text."
	drop := keep
	drop.Text = "Edited again."
	drop.Pictures = &[]worker.DraftPicture{}
	e.script(
		run{Usage: e.okUsage(), Output: answer("Edited.", keep)},
		run{Usage: e.okUsage(), Output: answer("Dropped.", drop)})
	e.send("Edit it.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	if v := e.draftOf(n); len(v.Pictures) != 1 {
		t.Fatalf("a text-only edit left %d pictures", len(v.Pictures))
	}
	e.send("Remove the picture.")
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 2 })
	if v := e.draftOf(n); len(v.Pictures) != 0 {
		t.Fatalf("an empty list left %d pictures", len(v.Pictures))
	}
	r, _ := e.st.Requirement(e.pid, n)
	if r.Approved == nil || len(r.Approved.Pictures) != 1 {
		t.Error("the approved version lost its picture")
	}
}

func TestForeignImageIsRefusedAndCorrected(t *testing.T) {
	e := newEnv(t)
	bad := goodDraft
	bad.Pictures = pics(worker.DraftPicture{Image: 987654})
	e.script(
		run{Usage: e.okUsage(), Output: answer("Bad.", bad)},
		run{Usage: e.okUsage(), Output: answer("Good.", goodDraft)})
	e.send("Draft one.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	calls := e.calls()
	if len(calls) != 2 || !strings.Contains(calls[1].Stdin, "987654") {
		t.Fatalf("no correction naming the image: %d calls", len(calls))
	}
	if reqs, _ := e.st.Requirements(e.pid); len(reqs) != 1 {
		t.Errorf("want the corrected draft only, got %d requirements", len(reqs))
	}
}

func TestPictureFormIsChecked(t *testing.T) {
	e := newEnv(t)
	bad := goodDraft
	var many []worker.DraftPicture
	for i := 1; i <= 11; i++ {
		many = append(many, worker.DraftPicture{Image: int64(i)})
	}
	bad.Pictures = &many
	twice := goodDraft
	twice.Pictures = pics(worker.DraftPicture{Image: 1}, worker.DraftPicture{Image: 1, Caption: strings.Repeat("x", 201)})
	multi := goodDraft
	multi.Pictures = pics(worker.DraftPicture{Image: 1, Caption: "a\nb"})
	e.script(
		run{Usage: e.okUsage(), Output: answer("Bad.", bad, twice, multi)},
		run{Usage: e.okUsage(), Output: answer("Good.", goodDraft)})
	e.send("Draft.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	calls := e.calls()
	if len(calls) != 2 {
		t.Fatalf("calls: %d", len(calls))
	}
	for _, want := range []string{"at most 10", "image 1 is given twice", "over 200 characters", "one line"} {
		if !strings.Contains(calls[1].Stdin, want) {
			t.Errorf("the correction lacks %q:\n%s", want, calls[1].Stdin)
		}
	}
}

func TestSessionPageShowsDraftPictures(t *testing.T) {
	e := newEnv(t)
	n := e.addRequirement("Saves", imgFile{"a.png", testPNG(t, 1)})
	r, _ := e.st.Requirement(e.pid, n)
	id := r.Current().Pictures[0].ID
	d := goodDraft
	d.Number = n
	d.Pictures = pics(worker.DraftPicture{Image: id, Caption: "Only the caption changed"})
	e.script(run{Usage: e.okUsage(), Output: answer("Done.", d)})
	e.send("Change the caption.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	link := e.reqImagePath(n, id)
	for name, page := range map[string]string{"page": e.sessionPage(), "poll": func() string { _, b := e.fetch(fmt.Sprintf("/sessions/%d/live", e.sid)); return string(b) }()} {
		if !strings.Contains(page, link) || !strings.Contains(page, "Only the caption changed") {
			t.Errorf("the %s lacks the draft's picture or caption", name)
		}
		if !strings.Contains(page, "draft-pictures old") || !strings.Contains(page, "draft-pictures new") {
			t.Errorf("the %s does not mark the caption change", name)
		}
	}
}
