package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/fakeworker"
	"github.com/aros-utveckling/factory-hub/internal/store"
)

var draftA = fakeworker.Draft{Title: "Boots", Text: "The game boots.", Priority: 4,
	Tests: []fakeworker.Test{{Title: "Start", How: "Run it", Expected: "Menu shows", Kind: "automatic"}}}

func TestB1_WorkerCannotApproveDiscardRetire(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, reply("Drafted R1.", draftA))
	for _, action := range []string{"approve", "discard", "retire"} {
		// No worker API exists for it...
		if r, _ := s.wk.Do(http.MethodPost, "/api/worker/requirements/1/"+action, nil); r.Status != http.StatusNotFound {
			t.Fatalf("worker API %s: %v", action, r)
		}
		// ...and the UI route refuses a worker token.
		req := httptest.NewRequest(http.MethodPost, "/projects/"+itoa(s.pid)+"/requirements/1/"+action, nil)
		req.Header.Set("Authorization", "Bearer "+s.wk.Token)
		w := httptest.NewRecorder()
		s.srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("UI %s with worker token: %d", action, w.Code)
		}
	}
	if r := s.requirement(s.pid, 1); r.Draft == nil || r.Approved != nil || r.Retired {
		t.Fatalf("worker changed the requirement: %+v", r)
	}
}

func TestB16_NeedsYouAndProjectPage(t *testing.T) {
	// Only drafts and failed tasks exist in this slice; the other kinds of
	// item arrive with epics and test runs.
	s := newWriteSetup(t)
	p2 := s.project("second")
	s.mustPost("/projects/"+itoa(p2)+"/requirements", reqForm("Other draft", "text", "2"))
	s.st.SetLimits(15, 1, 30)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, fakeworker.Report{Outcome: "failure", Summary: "crashed"})
	s.choose("all", "home") // Needs you follows the choice; this test reads every project
	page := s.get("/").Body.String()
	for _, want := range []string{"Other draft", "second", "/tasks/" + itoa(c.TaskID)} {
		if !strings.Contains(page, want) {
			t.Fatalf("Needs you lacks %q", want)
		}
	}
	s.choose(itoa(p2), "home")
	proj := s.get("/requirements").Body.String()
	if !strings.Contains(proj, "Requirements") || !strings.Contains(proj, "Other draft") {
		t.Fatal("Requirements page lacks the project requirement")
	}
}

func TestB17_OneOpenSession(t *testing.T) {
	h := newHarness(t)
	p := h.project("p")
	q := h.project("q")
	wid, _ := h.worker("W", p, q)
	vid, _ := h.worker("V", p)
	first := h.openSession(p, wid)
	if w := h.post("/projects/"+itoa(p)+"/sessions", url.Values{"worker": {itoa(vid)}}); w.Code != http.StatusConflict {
		t.Fatalf("second session in P: %d", w.Code)
	}
	if w := h.post("/projects/"+itoa(q)+"/sessions", url.Values{"worker": {itoa(wid)}}); w.Code != http.StatusConflict {
		t.Fatalf("second session for W: %d", w.Code)
	}
	// The database refuses it too, whatever the Go code checks.
	_, err := h.st.DB().Exec(`INSERT INTO writing_sessions(project_id, worker_id, opened_at, last_activity_at) VALUES (?, ?, 'x', 'x')`, p, vid)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("database allowed a second open session: %v", err)
	}
	h.mustPost("/sessions/"+itoa(first)+"/close", nil)
	h.openSession(p, vid)
	h.openSession(q, wid)
}

func TestB18_MessagesWaitForTheRunningTask(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.send(s.sid, "second")
	s.send(s.sid, "third")
	tasks, _ := s.st.Tasks(s.pid)
	if len(tasks) != 1 {
		t.Fatalf("%d tasks while the first runs", len(tasks))
	}
	s.wk.Report(c.RunID, reply("Answer to the first."))
	tasks, _ = s.st.Tasks(s.pid)
	if len(tasks) != 2 || tasks[0].State != store.TaskReady {
		t.Fatalf("after the first ended: %+v", tasks)
	}
	c2 := s.mustClaim(s.wk)
	var texts []string
	for _, m := range c2.Write.Messages {
		texts = append(texts, m.Text)
	}
	if got := strings.Join(texts, "|"); got != "Let us write requirements.|second|third|Answer to the first." {
		t.Fatalf("second task holds %q", got)
	}
}

func TestB20_WriteClaimHoldsEverything(t *testing.T) {
	s := newWriteSetup(t)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Approved one", "text", "3", okTest))
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/approve", nil)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/edit", reqForm("Approved one, changed", "text", "3", [5]string{"1", "Starts", "Run", "Ready", "human"}))
	for i := 0; i < 2; i++ {
		c := s.mustClaim(s.wk)
		s.wk.Report(c.RunID, reply("reply"))
		s.send(s.sid, "more")
	}
	c := s.mustClaim(s.wk)
	w := c.Write
	if w == nil || c.Kind != "write" || len(w.Messages) != 5 {
		t.Fatalf("claim: %+v", c)
	}
	if c.Project.RepoURL == "" || c.Project.BaseBranch != "main" || c.Project.TestApproach == "" || c.LeaseEnd == "" {
		t.Fatalf("project fields: %+v", c.Project)
	}
	r := w.Requirements[0]
	if len(w.Requirements) != 1 || r.Progress != "uncovered" || len(r.Versions) != 2 ||
		r.Versions[0].State != "draft" || r.Versions[1].State != "approved" || r.Versions[0].Tests[0].Kind != "human" {
		t.Fatalf("requirements: %+v", w.Requirements)
	}
}

func TestB21_InvalidDraftRefusesTheWholeReport(t *testing.T) {
	s := newWriteSetup(t)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Approved", "text", "3", okTest))
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/approve", nil)
	c := s.mustClaim(s.wk)
	noTitle := fakeworker.Draft{Text: "Saves", Priority: 3}
	r, _ := s.wk.Report(c.RunID, reply("Two drafts.", draftA, noTitle))
	if r.Status != http.StatusBadRequest || !strings.Contains(strings.Join(r.Err().Problems, ";"), "draft 2: title is required") {
		t.Fatalf("invalid report: %v", r)
	}
	if reqs, _ := s.st.Requirements(s.pid); len(reqs) != 1 {
		t.Fatalf("refused report created %d requirements", len(reqs)-1)
	}
	if task := s.task(c.TaskID); task.State != store.TaskRunning {
		t.Fatalf("task is %s", task.State)
	}
	noTitle.Title = "Saving"
	edit := fakeworker.Draft{Number: 1, Title: "Approved, sharper", Text: "text", Priority: 5,
		Tests: []fakeworker.Test{{Number: 1, Title: "Starts", How: "Run the binary", Expected: "It prints ready", Kind: "automatic"}}}
	if r, _ := s.wk.Report(c.RunID, reply("Three drafts.", draftA, noTitle, edit)); r.Status != http.StatusOK {
		t.Fatalf("valid report: %v", r)
	}
	drafts, _ := s.st.Drafts()
	if len(drafts) != 3 {
		t.Fatalf("%d drafts", len(drafts))
	}
	if r := s.requirement(s.pid, 1); r.Approved == nil || r.Approved.Title != "Approved" {
		t.Fatal("a worker edit approved something")
	}
	if page := s.get("/sessions/" + itoa(s.sid)).Body.String(); !strings.Contains(page, "Three drafts.") {
		t.Fatal("reply not shown")
	}
}

func TestB22_MessageReachesWaitingWorkerWithin5s(t *testing.T) {
	h := newHarness(t)
	pid := h.project("p")
	wid, wk := h.worker("W", pid)
	sid := h.openSession(pid, wid)
	type result struct {
		c   *fakeworker.Claim
		at  time.Time
		err error
	}
	got := make(chan result, 1)
	go func() {
		c, _, err := wk.Claim(20)
		got <- result{c, time.Now(), err}
	}()
	time.Sleep(300 * time.Millisecond) // the worker is now waiting
	sent := time.Now()
	h.send(sid, "hello")
	select {
	case r := <-got:
		if r.err != nil || r.c == nil {
			t.Fatalf("claim: %v", r.err)
		}
		if d := r.at.Sub(sent); d > 5*time.Second {
			t.Fatalf("took %s", d)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("no task within 5 seconds")
	}
}

func TestB23_IdleSessionClosesAndReopenContinues(t *testing.T) {
	s := newWriteSetup(t)
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, reply("Hi."))
	s.clk.Advance(29 * time.Minute)
	s.srv.Sweep()
	if ss, _ := s.st.Session(s.sid); !ss.Open() {
		t.Fatal("closed too early")
	}
	s.clk.Advance(time.Minute)
	s.srv.Sweep()
	if ss, _ := s.st.Session(s.sid); ss.Open() {
		t.Fatal("still open after 30 idle minutes")
	}
	if st, _ := s.st.WorkerStatus(s.wid); st.SessionID != 0 {
		t.Fatal("worker not freed")
	}
	s.noTask(s.wk) // free for other work; there is none of another kind yet

	// Reopening with nothing unanswered creates no task.
	s.mustPost("/sessions/"+itoa(s.sid)+"/reopen", url.Values{"worker": {itoa(s.wid)}})
	s.noTask(s.wk)

	// A ready write task keeps the session open however long it waits.
	s.send(s.sid, "Back again.")
	s.clk.Advance(45 * time.Minute)
	s.srv.Sweep()
	if ss, _ := s.st.Session(s.sid); !ss.Open() {
		t.Fatal("closed while a write task was ready")
	}
	c = s.mustClaim(s.wk)
	if len(c.Write.Messages) != 3 || c.Write.Messages[0].Text != "Let us write requirements." {
		t.Fatalf("conversation: %+v", c.Write.Messages)
	}
	s.wk.Report(c.RunID, reply("Welcome back."))

	// A message the worker never answered gets a task at once on reopen.
	s.send(s.sid, "One more thing.")
	s.mustPost("/sessions/"+itoa(s.sid)+"/close", nil)
	s.mustPost("/sessions/"+itoa(s.sid)+"/reopen", url.Values{"worker": {itoa(s.wid)}})
	c = s.mustClaim(s.wk)
	if last := c.Write.Messages[len(c.Write.Messages)-1]; last.Text != "One more thing." {
		t.Fatalf("last message %q", last.Text)
	}
}

func TestB24_MoveToAnotherWorker(t *testing.T) {
	s := newWriteSetup(t)
	vid, v := s.worker("V", s.pid)
	c := s.mustClaim(s.wk) // then W goes offline
	s.mustPost("/sessions/"+itoa(s.sid)+"/move", url.Values{"worker": {itoa(vid)}})
	s.send(s.sid, "Are you there?")
	cv := s.mustClaim(v)
	if cv.TaskID != c.TaskID || len(cv.Write.Messages) != 2 {
		t.Fatalf("V got %+v", cv)
	}
	if task := s.task(c.TaskID); task.FailedAttempts != 0 {
		t.Fatal("the move counted as a failed attempt")
	}
	if r, _ := s.wk.Report(c.RunID, reply("late")); r.Status != http.StatusConflict || r.Err().Error != "cancelled" {
		t.Fatalf("W's report after the move: %v", r)
	}
}

var stampRE = regexp.MustCompile(`/live\?since=([0-9a-f]+)`)

func TestB25_RepliesAndDraftsAppearWithoutReload(t *testing.T) {
	s := newWriteSetup(t)
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements", reqForm("Boots", "The app boots.", "3", okTest))
	s.mustPost("/projects/"+itoa(s.pid)+"/requirements/1/approve", nil)
	page := s.get("/sessions/" + itoa(s.sid)).Body.String()
	m := stampRE.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("session page does not poll")
	}
	live := "/sessions/" + itoa(s.sid) + "/live?since=" + m[1]
	if w := s.get(live); w.Code != http.StatusNoContent {
		t.Fatalf("unchanged poll: %d", w.Code)
	}
	c := s.mustClaim(s.wk)
	s.wk.Report(c.RunID, reply("Made it faster.", fakeworker.Draft{Number: 1, Title: "Boots fast", Text: "The app boots in 1s.", Priority: 3,
		Tests: []fakeworker.Test{{Number: 1, Title: "Starts", How: "Run the binary", Expected: "Ready in 1s", Kind: "automatic"}}}))
	w := s.get(live)
	body := w.Body.String()
	for _, want := range []string{"Made it faster.", "Boots fast", "changes v1", "The app boots.", "It prints ready", "Ready in 1s", "changed"} {
		if w.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("live update lacks %q (%d)", want, w.Code)
		}
	}
}
