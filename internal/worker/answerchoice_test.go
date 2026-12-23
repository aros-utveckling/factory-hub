package worker_test

import (
	"io"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A reply offers pictures as a choice (R35).

var (
	pickValue  = regexp.MustCompile(`name="pick" value="(\d+)"`)
	choiceForm = regexp.MustCompile(`action="(/sessions/\d+/choices/\d+)"`)
)

func choiceAnswer(question string, offered ...int) map[string]any {
	a := answerWithImages("Which one?",
		map[string]string{"caption": "Alpha", "path": "a.png"},
		map[string]string{"caption": "Beta", "path": "b.png"},
		map[string]string{"caption": "Gamma", "path": "c.png"})
	a["choice"] = map[string]any{"question": question, "images": offered}
	return a
}

func (e *env) pngs(t *testing.T) string {
	return picsShell(map[string][]byte{"a.png": testPNG(t, 1), "b.png": testPNG(t, 2), "c.png": testPNG(t, 3)})
}

func (e *env) sessionPage() string {
	e.t.Helper()
	resp, err := e.human().Get(e.url() + "/sessions/" + itoa64(e.sid))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// answerChoice posts the open choice's form as the human.
func (e *env) answerChoice(form url.Values) (ids []string) {
	e.t.Helper()
	page := e.sessionPage()
	m := choiceForm.FindStringSubmatch(page)
	if m == nil {
		e.t.Fatalf("no choice form on the page:\n%s", page)
	}
	for _, p := range pickValue.FindAllStringSubmatch(page, -1) {
		ids = append(ids, p[1])
	}
	form = cloneWithPicks(form, ids)
	resp, err := e.human().PostForm(e.url()+m[1], form)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		e.t.Fatalf("the choice was refused: %d", resp.StatusCode)
	}
	return ids
}

// cloneWithPicks turns "pick" places (1-based) into the page's image IDs.
func cloneWithPicks(f url.Values, ids []string) url.Values {
	out := url.Values{}
	for k, v := range f {
		if k != "pick" {
			out[k] = v
			continue
		}
		for _, n := range v {
			i := int(n[0] - '1')
			out.Add("pick", ids[i])
		}
	}
	return out
}

func (e *env) offerThree(t *testing.T, second run) {
	e.script(
		run{Usage: e.okUsage(), Sh: e.pngs(t), Output: choiceAnswer("Which mockup?", 1, 2, 3)},
		second)
	e.send("Show me options.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
}

func TestChoiceOfPictures(t *testing.T) {
	t.Run("T113: picking one of three", func(t *testing.T) {
		e := newEnv(t)
		e.offerThree(t, run{Usage: e.okUsage(), Output: answer("Beta it is.")})
		e.answerChoice(url.Values{"pick": {"2"}, "comment": {"Beta, but bluer"}})
		e.waitFor("the next reply", 10*time.Second, func() bool { return len(e.replies()) == 2 })
		page := e.sessionPage()
		if n := strings.Count(page, "msg__figure--picked"); n != 1 {
			t.Fatalf("want 1 picked image, got %d", n)
		}
		i := strings.Index(page, "msg__figure--picked")
		if f := page[i:]; !strings.Contains(f[:strings.Index(f, "</figure>")], "Beta") {
			t.Error("the picked image is not Beta")
		}
		if !strings.Contains(page, "Beta, but bluer") {
			t.Error("the page lacks the comment")
		}
		calls := e.calls()
		if len(calls) != 2 {
			t.Fatalf("calls: %d", len(calls))
		}
		in := calls[1].Stdin
		for _, want := range []string{"Choice: Which mockup?", "Offered images: 1, 2, 3", "the human picked image 2 (Beta)", "Beta, but bluer"} {
			if !strings.Contains(in, want) {
				t.Errorf("the prompt lacks %q:\n%s", want, in)
			}
		}
	})

	t.Run("T114: picking none", func(t *testing.T) {
		e := newEnv(t)
		e.offerThree(t, run{Usage: e.okUsage(), Output: answer("Then I will try again.")})
		e.answerChoice(url.Values{"none": {"1"}, "comment": {"All too busy"}})
		e.waitFor("the next reply", 10*time.Second, func() bool { return len(e.replies()) == 2 })
		page := e.sessionPage()
		if strings.Contains(page, "msg__figure--picked") {
			t.Error("an image is marked as picked")
		}
		in := e.calls()[1].Stdin
		for _, want := range []string{"the human picked none of them", "All too busy"} {
			if !strings.Contains(in, want) {
				t.Errorf("the prompt lacks %q:\n%s", want, in)
			}
		}
	})
}

func TestChoiceNotAnsweredYet(t *testing.T) {
	e := newEnv(t)
	e.offerThree(t, run{Usage: e.okUsage(), Output: answer("Ok.")})
	e.send("Just a message instead.")
	e.waitFor("the next reply", 10*time.Second, func() bool { return len(e.replies()) == 2 })
	in := e.calls()[1].Stdin
	for _, want := range []string{"Choice: Which mockup?", "not answered yet"} {
		if !strings.Contains(in, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, in)
		}
	}
}

func TestChoiceFormIsChecked(t *testing.T) {
	e := newEnv(t)
	e.script(
		run{Usage: e.okUsage(), Sh: e.pngs(t), Output: choiceAnswer("One only?", 2)},
		run{Usage: e.okUsage(), Output: choiceAnswer("Unknown?", 1, 9)},
		run{Usage: e.okUsage(), Output: choiceAnswer("Which?", 1, 3)})
	e.send("Show.")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	calls := e.calls()
	if len(calls) != 3 {
		t.Fatalf("calls: %d", len(calls))
	}
	if !strings.Contains(calls[1].Stdin, "at least two different images") {
		t.Errorf("no correction for one image:\n%s", calls[1].Stdin)
	}
	if !strings.Contains(calls[2].Stdin, "image 9 does not exist") {
		t.Errorf("no correction for an unknown number:\n%s", calls[2].Stdin)
	}
}

func TestPromptWithoutChoicesIsUnchanged(t *testing.T) {
	e := newEnv(t)
	e.script(run{Usage: e.okUsage(), Output: answer("Plain.")})
	e.send("Hello")
	e.start(e.config())
	e.waitFor("the reply", 10*time.Second, func() bool { return len(e.replies()) == 1 })
	in := e.calls()[0].Stdin
	for _, bad := range []string{"Choice: ", "Offered images", "Outcome: "} {
		if strings.Contains(in, bad) {
			t.Errorf("the prompt holds %q:\n%s", bad, in)
		}
	}
}
