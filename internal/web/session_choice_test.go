package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

// offer has the worker answer the session with three images and a choice
// offering the given places (default all three). It returns the reply.
func (s apiImageSetup) offer(places ...int) store.Message {
	s.t.Helper()
	if len(places) == 0 {
		places = []int{1, 2, 3}
	}
	run := s.claimWrite()
	r, err := s.wk.Report(run, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "Which one?",
		Images: []fakeworker.ReportImage{
			fakeworker.NewReportImage("a.png", "Alpha", pngBytes(s.t, 6, 5, 1)),
			fakeworker.NewReportImage("b.png", "Beta", pngBytes(s.t, 6, 5, 2)),
			fakeworker.NewReportImage("c.png", "Gamma", pngBytes(s.t, 6, 5, 3)),
		},
		Choice: &fakeworker.ReportChoice{Question: "Which look do you want?", Images: places}})
	if err != nil || r.Status != 200 {
		s.t.Fatal(r.Status, string(r.Body), err)
	}
	ms := s.workerMessages()
	return ms[len(ms)-1]
}

func (s apiImageSetup) answerURL(m store.Message) string {
	return "/sessions/" + itoa(s.sid) + "/choices/" + itoa(m.ID)
}

func (s apiImageSetup) writeTasks() int {
	var n int
	s.st.DB().QueryRow(`SELECT COUNT(*) FROM tasks WHERE kind = 'write' AND state NOT IN ('done', 'cancelled')`).Scan(&n)
	return n
}

func (s apiImageSetup) humanMessages() []store.Message {
	var out []store.Message
	for _, m := range s.messages() {
		if m.Author == "human" {
			out = append(out, m)
		}
	}
	return out
}

func pickedIDs(m store.Message) []int64 {
	var out []int64
	for _, im := range m.Images {
		if im.Picked {
			out = append(out, im.ID)
		}
	}
	return out
}

var sinceRe = regexp.MustCompile(`live\?since=([0-9a-f]+)`)

func (s apiImageSetup) stamp() string {
	m := sinceRe.FindStringSubmatch(s.get("/sessions/" + itoa(s.sid)).Body.String())
	if m == nil {
		s.t.Fatal("no stamp on the page")
	}
	return m[1]
}

func (s apiImageSetup) poll(since string, shown ...int64) *httpResult {
	q := url.Values{"since": {since}}
	for _, id := range shown {
		q.Add("shown", itoa(id))
	}
	w := s.get("/sessions/" + itoa(s.sid) + "/live?" + q.Encode())
	return &httpResult{w.Code, w.Body.String()}
}

type httpResult struct {
	code int
	body string
}

func (s apiImageSetup) claimMessage(id int64) *fakeworker.ClaimChoice {
	c := s.mustClaim(s.wk)
	for _, m := range c.Write.Messages {
		if m.ID == id {
			return m.Choice
		}
	}
	s.t.Fatalf("message %d not in claim", id)
	return nil
}

func TestImageChoice(t *testing.T) {
	t.Run("report rules", func(t *testing.T) {
		s := newAPIImageSetup(t)
		run := s.claimWrite()
		three := []fakeworker.ReportImage{
			fakeworker.NewReportImage("a.png", "Alpha", pngBytes(t, 6, 5, 1)),
			fakeworker.NewReportImage("b.png", "Beta", pngBytes(t, 6, 5, 2)),
			fakeworker.NewReportImage("c.png", "Gamma", pngBytes(t, 6, 5, 3)),
		}
		bad := []struct {
			name string
			rep  fakeworker.Report
			want string
		}{
			{"one image", fakeworker.Report{Images: three, Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{1}}}, "at least two"},
			{"repeated", fakeworker.Report{Images: three, Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{1, 1}}}, "offered twice"},
			{"unknown", fakeworker.Report{Images: three, Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{1, 4}}}, "image 4 is not one"},
			{"zero", fakeworker.Report{Images: three, Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{0, 1}}}, "image 0 is not one"},
			{"no question", fakeworker.Report{Images: three, Choice: &fakeworker.ReportChoice{Question: "  ", Images: []int{1, 2}}}, "question is required"},
			{"no images", fakeworker.Report{Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{1, 2}}}, "image 1 is not one"},
		}
		for _, c := range bad {
			c.rep.Outcome, c.rep.Summary, c.rep.Reply = "success", "s", "Which?"
			r, err := s.wk.Report(run, c.rep)
			if err != nil || r.Status != 400 || !strings.Contains(string(r.Body), c.want) {
				t.Fatalf("%s: %d %s", c.name, r.Status, r.Body)
			}
			if len(s.workerMessages()) != 0 || s.imageRows() != 0 || len(s.files()) != 0 {
				t.Fatalf("%s: something was kept", c.name)
			}
		}
		r, _ := s.wk.Report(run, fakeworker.Report{Outcome: "failure", Summary: "s", Images: nil,
			Choice: &fakeworker.ReportChoice{Question: "q", Images: []int{1, 2}}})
		if r.Status != 400 || !strings.Contains(string(r.Body), "only a successful write report") {
			t.Fatalf("failure: %d %s", r.Status, r.Body)
		}
		if tk, _ := s.st.OpenWriteTask(s.sid); tk == nil || tk.State != store.TaskRunning {
			t.Fatalf("task: %+v", tk)
		}
		m := func() store.Message {
			r, _ := s.wk.Report(run, fakeworker.Report{Outcome: "success", Summary: "s", Reply: "Which?", Images: three,
				Choice: &fakeworker.ReportChoice{Question: " Which look? ", Images: []int{3, 1}}})
			if r.Status != 200 {
				t.Fatal(r.Status, string(r.Body))
			}
			ms := s.workerMessages()
			return ms[0]
		}()
		if m.Choice == nil || m.Choice.Question != "Which look?" || len(m.Choice.Offered) != 2 || m.Choice.Answered {
			t.Fatalf("choice: %+v", m.Choice)
		}
		if !m.Images[0].Offered || m.Images[1].Offered || !m.Images[2].Offered {
			t.Fatalf("offered: %+v", m.Images)
		}
	})

	// answer posts a plain form the way a browser does.
	answer := func(s apiImageSetup, m store.Message, picks []int, comment string, none bool) *httpResult {
		f := url.Values{"comment": {comment}}
		for _, p := range picks {
			f.Add("pick", itoa(m.Images[p-1].ID))
		}
		if none {
			f.Set("none", "1")
		}
		w := s.post(s.answerURL(m), f)
		return &httpResult{w.Code, w.Body.String()}
	}

	for _, c := range []struct {
		name   string
		picks  []int
		none   bool
		want   string
		picked []int
	}{
		{"pick one", []int{2}, false, `Picked image 2 of 3 ("Beta") for: Which look do you want?`, []int{2}},
		{"pick two", []int{3, 1}, false, `Picked images 1 and 3 of 3 ("Alpha", "Gamma") for: Which look do you want?`, []int{1, 3}},
		{"none", nil, true, `Picked none of the 3 images for: Which look do you want?`, nil},
		{"none wins over ticks", []int{1}, true, `Picked none of the 3 images for: Which look do you want?`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newAPIImageSetup(t)
			m := s.offer()
			r := answer(s, m, c.picks, "I like it", c.none)
			if r.code != http.StatusSeeOther {
				t.Fatal(r.code, r.body)
			}
			hm := s.humanMessages()
			if len(hm) != 2 || hm[1].Text != c.want+"\n\nI like it" {
				t.Fatalf("messages: %+v", hm)
			}
			after := s.workerMessages()[0]
			var want []int64
			for _, p := range c.picked {
				want = append(want, after.Images[p-1].ID)
			}
			if got := pickedIDs(after); len(got) != len(want) || (len(want) > 0 && !equalIDs(got, want)) {
				t.Fatalf("picked %v, want %v", got, want)
			}
			if !after.Choice.Answered || after.Choice.AnswerMessageID != hm[1].ID {
				t.Fatalf("choice: %+v", after.Choice)
			}
			if n := s.writeTasks(); n != 1 {
				t.Fatalf("write tasks: %d", n)
			}
			page := s.get("/sessions/" + itoa(s.sid)).Body.String()
			if strings.Contains(page, `<form id="choice-`) {
				t.Fatal("an answered choice still has its form")
			}
			if len(want) == 0 && !strings.Contains(page, "None of the images was picked") {
				t.Fatal("no note that none was picked")
			}
			if n := strings.Count(page, ">picked<"); n != len(want) {
				t.Fatalf("%d picked badges, want %d", n, len(want))
			}
			ch := s.claimMessage(m.ID)
			if ch == nil || !ch.Answered || ch.Question != "Which look do you want?" || len(ch.Images) != 3 || ch.AnswerMessageID != hm[1].ID || !equalIDs(ch.Picked, want) {
				t.Fatalf("claim choice: %+v", ch)
			}
		})
	}

	t.Run("the page has the question and a form with the images, outside #live", func(t *testing.T) {
		s := newAPIImageSetup(t)
		m := s.offer()
		page := s.get("/sessions/" + itoa(s.sid)).Body.String()
		form := `<form id="choice-` + itoa(m.ID) + `"`
		for _, want := range []string{"Which look do you want?", form, "Alpha", "Beta", "Gamma", `name="shown" value="` + itoa(m.ID) + `"`,
			"None of these", "Send choice", s.imageURL(m.Images[1]), `hx-include="#choices [name=shown]"`} {
			if !strings.Contains(page, want) {
				t.Fatalf("missing %q", want)
			}
		}
		live, choices, send := strings.Index(page, `id="live"`), strings.Index(page, `id="choices"`), strings.Index(page, `session-send`)
		if !(live < choices && choices < strings.Index(page, form) && strings.Index(page, form) < send) {
			t.Fatal("the form is not in #choices between #live and the message form")
		}
		if got := s.poll("", m.ID); strings.Contains(got.body, "<form") {
			t.Fatal("a form came inside #live")
		}
	})

	t.Run("refusals create no message", func(t *testing.T) {
		s := newAPIImageSetup(t)
		m := s.offer(1, 2)
		before := len(s.messages())
		cases := []struct {
			name  string
			picks []int
			want  string
		}{
			{"nothing ticked", nil, "tick an image, or choose None of these"},
			{"not offered", []int{1, 3}, "not offered"},
		}
		for _, c := range cases {
			r := answer(s, m, c.picks, "my comment", false)
			if r.code != 422 || !strings.Contains(r.body, c.want) {
				t.Fatalf("%s: %d", c.name, r.code)
			}
			// The ticks and the comment are kept.
			if !strings.Contains(r.body, "my comment") {
				t.Fatalf("%s: comment lost", c.name)
			}
			for _, p := range c.picks {
				if !strings.Contains(r.body, `value="`+itoa(m.Images[p-1].ID)+`" checked`) && p != 3 {
					t.Fatalf("%s: tick %d lost", c.name, p)
				}
			}
			if len(s.messages()) != before {
				t.Fatalf("%s: a message was made", c.name)
			}
		}
		// A garbled ID and the htmx way: the problem goes to the form's box.
		req := url.Values{"pick": {"x"}}
		if w := s.post(s.answerURL(m), req); w.Code != 422 {
			t.Fatal(w.Code)
		}
		hreq := newFormRequest(s.answerURL(m), url.Values{"comment": {"c"}})
		hreq.Header.Set("HX-Request", "true")
		w := s.roundTrip(hreq)
		if w.Code != 200 || w.Header().Get("HX-Retarget") != "#choice-problems-"+itoa(m.ID) || !strings.Contains(w.Body.String(), "tick an image") {
			t.Fatalf("htmx refusal: %d %v %s", w.Code, w.Header(), w.Body)
		}
		// First answer works, a second is refused.
		if r := answer(s, m, []int{1}, "", false); r.code != 303 {
			t.Fatal(r.code, r.body)
		}
		n := len(s.messages())
		if r := answer(s, m, []int{2}, "", false); r.code != 422 || !strings.Contains(r.body, "already been answered") {
			t.Fatalf("second answer: %d", r.code)
		}
		if len(s.messages()) != n {
			t.Fatal("a second answer made a message")
		}
	})

	t.Run("a closed session refuses, other sessions and other messages give 404", func(t *testing.T) {
		s := newAPIImageSetup(t)
		m := s.offer()
		hm := s.humanMessages()[0]
		if w := s.post("/sessions/"+itoa(s.sid)+"/choices/"+itoa(hm.ID), url.Values{"none": {"1"}}); w.Code != 404 {
			t.Fatal("a message that offers nothing:", w.Code)
		}
		if w := s.post("/sessions/"+itoa(s.sid)+"/choices/99999", url.Values{"none": {"1"}}); w.Code != 404 {
			t.Fatal("no such message:", w.Code)
		}
		pid2 := s.project("q")
		wid2, _ := s.worker("W2", pid2)
		sid2 := s.openSession(pid2, wid2)
		if w := s.post("/sessions/"+itoa(sid2)+"/choices/"+itoa(m.ID), url.Values{"none": {"1"}}); w.Code != 404 {
			t.Fatal("a choice of another session:", w.Code)
		}
		s.mustPost("/sessions/"+itoa(s.sid)+"/close", nil)
		n := len(s.messages())
		if r := answer(s, m, []int{1}, "", false); r.code != 422 || !strings.Contains(r.body, "closed") {
			t.Fatalf("closed: %d", r.code)
		}
		if len(s.messages()) != n {
			t.Fatal("a message was made")
		}
		if strings.Contains(s.get("/sessions/"+itoa(s.sid)).Body.String(), `<form id="choice-`) {
			t.Fatal("a closed session shows a form")
		}
	})

	t.Run("the live refresh never sends a form the page has", func(t *testing.T) {
		s := newAPIImageSetup(t)
		m := s.offer()
		form := `<form id="choice-` + itoa(m.ID) + `"`
		stamp := s.stamp()
		if r := s.poll(stamp, m.ID); r.code != 204 {
			t.Fatalf("no change: %d", r.code)
		}
		// Another message: the live region comes, the form does not.
		s.postImages(s.sid, "meanwhile", nil, false)
		r := s.poll(stamp, m.ID)
		if r.code != 200 || !strings.Contains(r.body, "meanwhile") || strings.Contains(r.body, form) || strings.Contains(r.body, "swap-oob") {
			t.Fatalf("after a message: %d %s", r.code, r.body)
		}
		stamp = s.stamp()
		// The worker replies with a second choice: only the new form is appended.
		m2 := s.offer()
		r = s.poll(stamp, m.ID)
		if r.code != 200 || strings.Contains(r.body, form) || !strings.Contains(r.body, `hx-swap-oob="beforeend"`) || !strings.Contains(r.body, `<form id="choice-`+itoa(m2.ID)+`"`) {
			t.Fatalf("new choice: %d %s", r.code, r.body)
		}
		// With both shown and the same stamp there is nothing to send.
		stamp = s.stamp()
		if r := s.poll(stamp, m.ID, m2.ID); r.code != 204 {
			t.Fatalf("both shown: %d", r.code)
		}
		// Answering one removes its form, and only that.
		answer(s, m, []int{1}, "", false)
		r = s.poll(stamp, m.ID, m2.ID)
		if r.code != 200 || !strings.Contains(r.body, `id="choice-`+itoa(m.ID)+`" hx-swap-oob="delete"`) || strings.Contains(r.body, form) ||
			strings.Contains(r.body, `<form id="choice-`+itoa(m2.ID)+`"`) || strings.Contains(r.body, `id="choice-`+itoa(m2.ID)+`" hx-swap-oob`) {
			t.Fatalf("answered: %d %s", r.code, r.body)
		}
		// The htmx answer is the live region and the removal of its own form.
		stamp = s.stamp()
		hreq := newFormRequest(s.answerURL(m2), url.Values{"none": {"1"}})
		hreq.Header.Set("HX-Request", "true")
		w := s.roundTrip(hreq)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `id="live"`) || !strings.Contains(w.Body.String(), `id="choice-`+itoa(m2.ID)+`" hx-swap-oob="delete"`) {
			t.Fatalf("htmx answer: %d %s", w.Code, w.Body)
		}
	})

	t.Run("closing the session does not remove a form", func(t *testing.T) {
		s := newAPIImageSetup(t)
		m := s.offer()
		stamp := s.stamp()
		s.mustPost("/sessions/"+itoa(s.sid)+"/close", nil)
		r := s.poll(stamp, m.ID)
		if r.code != 200 || strings.Contains(r.body, "swap-oob") {
			t.Fatalf("closed: %d %s", r.code, r.body)
		}
	})
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func newFormRequest(path string, form url.Values) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}
